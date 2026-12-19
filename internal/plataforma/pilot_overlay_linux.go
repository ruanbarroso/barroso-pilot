//go:build linux

package plataforma

import (
	"math"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// overlayX11 desenha o cursor do Pilot, círculos, caixas, setas, legendas e a
// barra de controle numa janela override-redirect de tela cheia. Sem
// compositor não há transparência: a janela recebe uma máscara de formato
// (XShape bounding) com só os traços desenhados, e a região de entrada é
// vazia, então o mouse e o foco atravessam.
type overlayX11 struct {
	mu     sync.Mutex
	cursor struct {
		x, y int
		vis  bool
	}
	marcas []host.Marca
	estado host.Estado
	texto  string

	sujo chan struct{}
	fim  chan struct{}
	ok   chan error
	wg   sync.WaitGroup
}

func novoOverlayX11() (*overlayX11, error) {
	o := &overlayX11{sujo: make(chan struct{}, 1), fim: make(chan struct{}), ok: make(chan error, 1)}
	o.wg.Add(1)
	go o.laco()
	if err := <-o.ok; err != nil {
		return nil, err
	}
	return o, nil
}

func (o *overlayX11) marcar() {
	select {
	case o.sujo <- struct{}{}:
	default:
	}
}

func (o *overlayX11) Cursor(x, y int, vis bool) {
	o.mu.Lock()
	o.cursor.x, o.cursor.y, o.cursor.vis = x, y, vis
	o.mu.Unlock()
	o.marcar()
}

func (o *overlayX11) Marcar(m host.Marca) {
	o.mu.Lock()
	o.marcas = append(o.marcas, m)
	o.mu.Unlock()
	o.marcar()
}

func (o *overlayX11) Limpar() {
	o.mu.Lock()
	o.marcas = nil
	o.mu.Unlock()
	o.marcar()
}

func (o *overlayX11) Barra(e host.Estado, t string) {
	o.mu.Lock()
	o.estado, o.texto = e, t
	o.mu.Unlock()
	o.marcar()
}

func (o *overlayX11) Fechar() {
	select {
	case <-o.fim:
		return
	default:
	}
	close(o.fim)
	o.wg.Wait()
}

var corEstado = map[host.Estado]uint{
	host.Ouvindo: 0x34C759, host.Pensando: 0x2F80ED, host.Verificando: 0xFFB020, host.Agindo: 0x7C5CFF,
	host.Pausado: 0xFF9500, host.Confirmar: 0xFFD60A, host.Erro: 0xFF3B30,
}

const (
	corMarca  = 0xFF2D55
	corCursor = 0x9EFF00
	corBranco = 0xFFFFFF
	corPreto  = 0x141414
)

// latin1 converte para os bytes que o XDrawString (fonte iso8859-1) entende.
func latin1(s string) []byte {
	var out []byte
	for _, r := range s {
		switch {
		case r < 256:
			out = append(out, byte(r))
		case r == '“' || r == '”':
			out = append(out, '"')
		case r == '‘' || r == '’':
			out = append(out, '\'')
		case r == '…':
			out = append(out, '.', '.', '.')
		case r == '—' || r == '–':
			out = append(out, '-')
		default:
			out = append(out, '?')
		}
	}
	return out
}

func (o *overlayX11) laco() {
	defer o.wg.Done()
	dpy, err := abrirX11Pilot()
	if err != nil {
		o.ok <- err
		return
	}
	defer x11.closeDisplay(dpy)
	tela := x11.defaultScreen(dpy)
	w, h := x11.displayWidth(dpy, tela), x11.displayHeight(dpy, tela)
	root := x11.defaultRootWindow(dpy)
	win := x11.createSimpleWindow(dpy, root, 0, 0, uint(w), uint(h), 0, 0, 0)
	var attrs [tamSetWinAttrs / 8]uint64
	attrs[offOverrideRedir/8] = 1
	x11.changeWindowAttrs(dpy, win, cwOverrideRedirect, uintptr(unsafe.Pointer(&attrs[0])))
	x11.shapeCombine(dpy, win, shapeInput, 0, 0, nil, 0, shapeSet, 0)
	fonte := uintptr(0)
	for _, nome := range []string{"-*-helvetica-bold-r-normal--14-*-*-*-*-*-iso8859-1", "-misc-fixed-bold-r-normal--15-*-*-*-*-*-iso8859-1", "9x15bold", "fixed"} {
		if fonte = x11p.loadFont(dpy, x11CString(nome)); fonte != 0 {
			break
		}
	}
	o.ok <- nil
	visivel := false
	desenhar := func() {
		o.mu.Lock()
		cur := o.cursor
		marcas := append([]host.Marca(nil), o.marcas...)
		estado, texto := o.estado, o.texto
		o.mu.Unlock()
		if !cur.vis && len(marcas) == 0 && (estado == host.Ocioso) {
			if visivel {
				x11.unmapWindow(dpy, win)
				x11.flush(dpy)
				visivel = false
			}
			return
		}
		d := &desenhoX11{dpy: dpy, w: w, h: h, fonte: fonte}
		d.iniciar(root)
		for _, m := range marcas {
			d.marca(m)
		}
		if estado != host.Ocioso {
			d.barra(estado, texto)
		}
		if cur.vis {
			d.cursor(cur.x, cur.y)
		}
		d.aplicar(win)
		x11.mapRaised(dpy, win)
		x11.flush(dpy)
		visivel = true
	}
	tick := time.NewTicker(800 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-o.fim:
			x11.destroyWindow(dpy, win)
			x11.flush(dpy)
			return
		case <-o.sujo:
			desenhar()
		case <-tick.C:
			if visivel {
				x11p.raiseWindow(dpy, win)
				x11.flush(dpy)
			}
		}
	}
}

// desenhoX11 compõe um quadro: cor e máscara em dois pixmaps.
type desenhoX11 struct {
	dpy       uintptr
	w, h      int
	fonte     uintptr
	cor, mask uintptr // pixmaps
	gcC, gcM  uintptr
	fonteID   uintptr
}

func (d *desenhoX11) iniciar(root uintptr) {
	d.cor = x11p.createPixmap(d.dpy, root, uint(d.w), uint(d.h), 24)
	d.mask = x11p.createPixmap(d.dpy, root, uint(d.w), uint(d.h), 1)
	d.gcC = x11p.createGC(d.dpy, d.cor, 0, nil)
	d.gcM = x11p.createGC(d.dpy, d.mask, 0, nil)
	x11p.setForeground(d.dpy, d.gcM, 0)
	x11p.fillRect(d.dpy, d.mask, d.gcM, 0, 0, uint(d.w), uint(d.h))
	x11p.setForeground(d.dpy, d.gcM, 1)
	x11p.setForeground(d.dpy, d.gcC, 0)
	x11p.fillRect(d.dpy, d.cor, d.gcC, 0, 0, uint(d.w), uint(d.h))
	if d.fonte != 0 {
		d.fonteID = *(*uintptr)(unsafe.Add(cPtr(d.fonte), 8))
		x11p.setFont(d.dpy, d.gcC, d.fonteID)
		x11p.setFont(d.dpy, d.gcM, d.fonteID)
	}
}

func (d *desenhoX11) aplicar(win uintptr) {
	x11p.shapeMask(d.dpy, win, 0, 0, 0, d.mask, 0)
	x11p.setBgPixmap(d.dpy, win, d.cor)
	x11.clearWindow(d.dpy, win)
	x11p.freeGC(d.dpy, d.gcC)
	x11p.freeGC(d.dpy, d.gcM)
	x11p.freePixmap(d.dpy, d.cor)
	x11p.freePixmap(d.dpy, d.mask)
}

func (d *desenhoX11) cor_(c uint) { x11p.setForeground(d.dpy, d.gcC, c) }

func (d *desenhoX11) linha(largura uint, c uint, f func(gc uintptr, dr uintptr)) {
	for _, par := range [][2]uintptr{{d.gcC, d.cor}, {d.gcM, d.mask}} {
		x11p.setLineAttrs(d.dpy, par[0], largura, 0, 1, 1) // sólida, ponta redonda
		if par[1] == d.cor {
			x11p.setForeground(d.dpy, par[0], uint(c))
		}
		f(par[0], par[1])
	}
}

// traco desenha com contorno branco e cor por cima.
func (d *desenhoX11) traco(c uint, esp uint, f func(gc uintptr, dr uintptr)) {
	d.linha(esp+4, corBranco, f)
	d.linha(esp, c, f)
}

func (d *desenhoX11) marca(m host.Marca) {
	switch m.Tipo {
	case host.Circulo:
		r := m.X2
		d.traco(corMarca, 4, func(gc, dr uintptr) {
			x11p.drawArc(d.dpy, dr, gc, m.X1-r, m.Y1-r, uint(2*r), uint(2*r), 0, 360*64)
		})
	case host.Caixa:
		x, y := min(m.X1, m.X2), min(m.Y1, m.Y2)
		w, h := abs(m.X2-m.X1), abs(m.Y2-m.Y1)
		d.traco(corMarca, 4, func(gc, dr uintptr) { x11p.drawRect(d.dpy, dr, gc, x, y, uint(w), uint(h)) })
	case host.Seta:
		ang := math.Atan2(float64(m.Y2-m.Y1), float64(m.X2-m.X1))
		p := func(a float64) (int, int) {
			return m.X2 - int(26*math.Cos(ang+a)), m.Y2 - int(26*math.Sin(ang+a))
		}
		ax, ay := p(0.45)
		bx, by := p(-0.45)
		d.traco(corMarca, 5, func(gc, dr uintptr) {
			x11p.drawLine(d.dpy, dr, gc, m.X1, m.Y1, m.X2, m.Y2)
			x11p.drawLine(d.dpy, dr, gc, m.X2, m.Y2, ax, ay)
			x11p.drawLine(d.dpy, dr, gc, m.X2, m.Y2, bx, by)
		})
	case host.Texto:
		d.etiqueta(m.X1, m.Y1, m.Texto, corMarca, corBranco)
	}
}

// etiqueta é um retângulo de cor com texto.
func (d *desenhoX11) etiqueta(x, y int, texto string, fundo, letra uint) {
	b := latin1(texto)
	if len(b) == 0 {
		return
	}
	tw := 8 * len(b)
	if d.fonte != 0 {
		tw = x11p.textWidth(d.fonte, &b[0], len(b))
	}
	w, h := tw+20, 28
	if x+w > d.w {
		x = d.w - w
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	d.retangulo(x, y, w, h, fundo)
	d.texto(x+10, y+19, b, letra)
}

func (d *desenhoX11) retangulo(x, y, w, h int, c uint) {
	x11p.setForeground(d.dpy, d.gcC, c)
	x11p.fillRect(d.dpy, d.cor, d.gcC, x, y, uint(w), uint(h))
	x11p.fillRect(d.dpy, d.mask, d.gcM, x, y, uint(w), uint(h))
}

func (d *desenhoX11) texto(x, y int, b []byte, c uint) {
	x11p.setForeground(d.dpy, d.gcC, c)
	x11p.drawString(d.dpy, d.cor, d.gcC, x, y, &b[0], len(b))
}

func (d *desenhoX11) barra(e host.Estado, texto string) {
	if texto == "" {
		texto = "Barroso Pilot"
	}
	b := latin1(texto)
	max := d.w - 120
	for len(b) > 3 {
		tw := 8 * len(b)
		if d.fonte != 0 {
			tw = x11p.textWidth(d.fonte, &b[0], len(b))
		}
		if tw+70 <= max {
			break
		}
		b = b[:len(b)-1]
		if len(b) > 3 {
			b[len(b)-1], b[len(b)-2], b[len(b)-3] = '.', '.', '.'
		}
	}
	tw := 8 * len(b)
	if d.fonte != 0 && len(b) > 0 {
		tw = x11p.textWidth(d.fonte, &b[0], len(b))
	}
	w, h := tw+70, 38
	x, y := (d.w-w)/2, 12
	c := corEstado[e]
	d.retangulo(x-3, y-3, w+6, h+6, c)
	d.retangulo(x, y, w, h, corPreto)
	d.retangulo(x+14, y+h/2-6, 12, 12, c)
	if len(b) > 0 {
		d.texto(x+38, y+h/2+5, b, corBranco)
	}
}

func (d *desenhoX11) cursor(x, y int) {
	// Seta clássica, ponta em (x,y), em verde-limão com contorno preto.
	pts := [][2]int{{0, 0}, {0, 24}, {6, 19}, {11, 30}, {16, 28}, {11, 17}, {19, 17}}
	var buf [7][2]int16
	for i, p := range pts {
		buf[i] = [2]int16{int16(x + p[0]), int16(y + p[1])}
	}
	x11p.setLineAttrs(d.dpy, d.gcC, 3, 0, 1, 1)
	x11p.setLineAttrs(d.dpy, d.gcM, 5, 0, 1, 1)
	x11p.setForeground(d.dpy, d.gcC, corPreto)
	for i := range pts {
		a, b := buf[i], buf[(i+1)%len(pts)]
		x11p.drawLine(d.dpy, d.cor, d.gcC, int(a[0]), int(a[1]), int(b[0]), int(b[1]))
		x11p.drawLine(d.dpy, d.mask, d.gcM, int(a[0]), int(a[1]), int(b[0]), int(b[1]))
	}
	x11p.setForeground(d.dpy, d.gcC, corCursor)
	x11p.fillPolygon(d.dpy, d.cor, d.gcC, unsafe.Pointer(&buf[0]), len(pts), 0, 0)
	x11p.fillPolygon(d.dpy, d.mask, d.gcM, unsafe.Pointer(&buf[0]), len(pts), 0, 0)
	// anel ao redor do ponto de ação
	d.traco(corCursor, 3, func(gc, dr uintptr) {
		x11p.drawArc(d.dpy, dr, gc, x-18, y-18, 36, 36, 0, 360*64)
	})
}

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

var _ = utf8.RuneLen
