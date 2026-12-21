//go:build windows

package plataforma

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/traco"
)

// phOverlay desenha o cursor do Pilot, as marcas e a barra de controle numa
// janela de tela cheia, em primeiro plano, que não pega foco nem mouse
// (WS_EX_LAYERED|TRANSPARENT|NOACTIVATE|TOOLWINDOW). A transparência vem de
// uma cor-chave: tudo que não foi desenhado deixa passar a tela e o mouse.
// Uma thread própria cria a janela e roda o laço de mensagens; os métodos
// públicos só guardam o estado e acordam essa thread.

const (
	phClasseOverlay = "BarrosoPilotOverlayWindow"

	phWmAcordar = 0x8010 // WM_APP+16
	phWmFechar  = 0x8011

	phWmTimer   = 0x0113
	phWmDestroy = 0x0002
	phTimerID   = 77

	phLwaColorKey = 0x1

	phTransparente = 1
	phRopSrcCopy   = 0x00CC0020

	// COLORREF (0x00BBGGRR) que nenhuma cor do Pilot usa.
	phCorChave = 0x00030201
)

var (
	procPostMessageW               = user32.NewProc("PostMessageW")
	procSetWindowDisplayAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	procPostQuitMessage            = user32.NewProc("PostQuitMessage")
	procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	procFillRect                   = user32.NewProc("FillRect")
	procCreateSolidBrush           = gdi32.NewProc("CreateSolidBrush")
	procCreatePen                  = gdi32.NewProc("CreatePen")
	procMoveToEx                   = gdi32.NewProc("MoveToEx")
	procLineTo                     = gdi32.NewProc("LineTo")
	procEllipse                    = gdi32.NewProc("Ellipse")
	procRectangle                  = gdi32.NewProc("Rectangle")
	procPolygon                    = gdi32.NewProc("Polygon")
	procPolyline                   = gdi32.NewProc("Polyline")
	procGetStockObject             = gdi32.NewProc("GetStockObject")
	procSetBkMode                  = gdi32.NewProc("SetBkMode")
	procSetTextColor               = gdi32.NewProc("SetTextColor")
	procTextOutW                   = gdi32.NewProc("TextOutW")
	procGetTextExtentPoint32W      = gdi32.NewProc("GetTextExtentPoint32W")
	procCreateFontW                = gdi32.NewProc("CreateFontW")
	procGdiBitBlt                  = gdi32.NewProc("BitBlt")
)

type phRect struct{ L, T, R, B int32 }

var phOverlayAtual atomic.Pointer[phOverlay]

type phOverlay struct {
	w, h int

	mu     sync.Mutex
	cursor struct {
		x, y int
		vis  bool
	}
	marcas []host.Marca
	estado host.Estado
	texto  string
	baloes []phBalao
	// X que dispensa os desenhos: aparece quando o mouse chega perto deles.
	// xX,xY é o centro (recalculado quando as marcas mudam); xVis diz se está
	// à mostra; xSolta manda engolir a soltura do clique que o apertou.
	xX, xY  int
	xTem    bool
	xVis    bool
	xSolta  bool
	xLimite traco.Ret

	painel atomic.Pointer[phPainel] // criado na thread; nil se não deu

	tid    atomic.Uint32
	hwnd   atomic.Uintptr
	acorda atomic.Bool
	fim    chan struct{} // fecha quando a thread termina
	uma    sync.Once

	// só a thread do overlay toca nestes
	mdc, bmp, bmpAntigo, fonte uintptr
	visivel                    bool
}

func phNovoOverlay(w, h int) (*phOverlay, error) {
	o := &phOverlay{w: w, h: h, fim: make(chan struct{})}
	if !phOverlayAtual.CompareAndSwap(nil, o) {
		return nil, errors.New("já existe um overlay do Pilot neste processo")
	}
	pronto := make(chan error, 1)
	go o.thread(pronto)
	if err := <-pronto; err != nil {
		<-o.fim
		phOverlayAtual.CompareAndSwap(o, nil)
		return nil, fmt.Errorf("overlay: %w", err)
	}
	return o, nil
}

func (o *phOverlay) acordar() {
	if h := o.hwnd.Load(); h != 0 {
		procPostMessageW.Call(h, phWmAcordar, 0, 0)
	}
}

func (o *phOverlay) Cursor(x, y int, vis bool) {
	if p := o.painel.Load(); p != nil && vis {
		p.desviar(x, y)
	}
	o.mu.Lock()
	o.cursor.x, o.cursor.y, o.cursor.vis = x, y, vis
	o.mu.Unlock()
	o.acordar()
}

func (o *phOverlay) Marcar(m host.Marca) {
	o.mu.Lock()
	o.marcas = append(o.marcas, m)
	o.medirX()
	o.mu.Unlock()
	o.acordar()
}

func (o *phOverlay) Limpar() {
	o.mu.Lock()
	o.marcas = nil
	o.medirX()
	o.mu.Unlock()
	o.acordar()
}

// medirX recalcula onde fica o X dos desenhos. Chamar com o.mu preso.
func (o *phOverlay) medirX() {
	o.xLimite = traco.Limites(o.marcas)
	o.xX, o.xY, o.xTem = traco.Dispensar(o.marcas, o.w, o.h)
	if !o.xTem {
		o.xVis = false
	}
}

// mouse recebe do hook cada movimento e clique esquerdo do usuário. Mostra o
// X quando o mouse chega perto dos desenhos e, no clique em cima dele, apaga
// os desenhos. Devolve true quando o evento é do X e não deve chegar ao
// aplicativo que está por baixo (a janela do overlay é transparente ao mouse).
func (o *phOverlay) mouse(x, y int, desceu, subiu bool) bool {
	o.mu.Lock()
	if subiu {
		engole := o.xSolta
		o.xSolta = false
		o.mu.Unlock()
		return engole
	}
	if !o.xTem {
		o.mu.Unlock()
		return false
	}
	dx, dy := x-o.xX, y-o.xY
	noX := dx*dx+dy*dy <= (traco.RaioX+3)*(traco.RaioX+3)
	if desceu {
		if !noX || !o.xVis {
			o.mu.Unlock()
			return false
		}
		o.marcas = nil
		o.medirX()
		o.xSolta = true
		o.mu.Unlock()
		o.acordar()
		if p := o.painel.Load(); p != nil {
			p.enviar(host.Controle{Tipo: host.LimparDesenhos})
		}
		return true
	}
	vis := noX || o.xLimite.Contem(x, y, traco.FolgaX)
	mudou := vis != o.xVis
	o.xVis = vis
	o.mu.Unlock()
	if mudou {
		o.acordar()
	}
	return false
}

func (o *phOverlay) Barra(e host.Estado, t string) {
	o.mu.Lock()
	o.estado, o.texto = e, t
	o.mu.Unlock()
	if p := o.painel.Load(); p != nil {
		p.Definir(e, t)
	}
	o.acordar()
}

func (o *phOverlay) Fechar() {
	o.uma.Do(func() {
		if h := o.hwnd.Load(); h != 0 {
			procPostMessageW.Call(h, phWmFechar, 0, 0)
		} else if tid := o.tid.Load(); tid != 0 {
			procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
		}
		<-o.fim
		phOverlayAtual.CompareAndSwap(o, nil)
	})
}

var phWndProcOverlay = windows.NewCallback(func(hwnd, m, wp, lp uintptr) uintptr {
	o := phOverlayAtual.Load()
	if o != nil {
		switch uint32(m) {
		case wmNcHitTest:
			return htTransparent
		case wmMouseActivate:
			return maNoActivate
		case phWmAcordar:
			o.desenhar(hwnd)
			return 0
		case phWmTimer:
			// Outras janelas "sempre no topo" podem ter passado na frente.
			if o.visivel {
				procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoActivate|swpNoMove|swpNoSize)
			}
			o.desenhar(hwnd) // expira balões
			return 0
		case phWmFechar:
			procDestroyWindow.Call(hwnd)
			return 0
		case phWmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
})

const (
	swpNoMove = 0x0002
	swpNoSize = 0x0001
)

func (o *phOverlay) thread(pronto chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(o.fim)
	var m msg
	procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmNoRemove)
	tid, _, _ := procGetCurrentThreadId.Call()
	o.tid.Store(uint32(tid))

	nome, _ := windows.UTF16PtrFromString(phClasseOverlay)
	inst := moduleHandle()
	wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: phWndProcOverlay, Instance: inst, ClassName: nome}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		pronto <- fmt.Errorf("RegisterClassExW: %w", win32Error(err))
		return
	}
	ex := uintptr(wsExTopmost | wsExToolwindow | wsExTransparent | wsExLayered | wsExNoactivate)
	hwnd, _, err := procCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(nome)), 0, wsPopup,
		0, 0, uintptr(o.w), uintptr(o.h), 0, 0, inst, 0)
	runtime.KeepAlive(nome)
	if hwnd == 0 {
		pronto <- fmt.Errorf("CreateWindowExW: %w", win32Error(err))
		return
	}
	if r, _, err := procSetLayeredWindowAttributes.Call(hwnd, phCorChave, 0, phLwaColorKey); r == 0 {
		procDestroyWindow.Call(hwnd)
		pronto <- fmt.Errorf("SetLayeredWindowAttributes: %w", win32Error(err))
		return
	}
	if err := o.criarSuperficie(hwnd); err != nil {
		procDestroyWindow.Call(hwnd)
		o.liberar()
		pronto <- err
		return
	}
	phExcluirDaCaptura(hwnd)
	procSetTimer.Call(hwnd, phTimerID, 1000, 0)
	if p, err := phNovoPainel(o.w, o.h); err == nil {
		o.painel.Store(p)
	}
	o.hwnd.Store(hwnd)
	pronto <- nil
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	o.hwnd.Store(0)
	if p := o.painel.Swap(nil); p != nil {
		p.destruir()
	}
	o.liberar()
}

func (o *phOverlay) criarSuperficie(hwnd uintptr) error {
	sdc, _, err := procGetDC.Call(hwnd)
	if sdc == 0 {
		return fmt.Errorf("GetDC: %w", win32Error(err))
	}
	defer procReleaseDC.Call(hwnd, sdc)
	o.mdc, _, err = procCreateCompatibleDC.Call(sdc)
	if o.mdc == 0 {
		return fmt.Errorf("CreateCompatibleDC: %w", win32Error(err))
	}
	bi := bitmapInfo{Header: bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(o.w), Height: -int32(o.h),
		Planes: 1, BitCount: 32, Compression: biRgb}}
	var bits unsafe.Pointer
	o.bmp, _, err = procCreateDIBSection.Call(sdc, uintptr(unsafe.Pointer(&bi)), dibRgbColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	runtime.KeepAlive(&bi)
	if o.bmp == 0 {
		return fmt.Errorf("CreateDIBSection: %w", win32Error(err))
	}
	o.bmpAntigo, _, _ = procSelectObject.Call(o.mdc, o.bmp)
	nome, _ := windows.UTF16PtrFromString("Segoe UI")
	neg := ^uintptr(0) - 15 + 1 // -16 como uintptr: altura em px
	o.fonte, _, _ = procCreateFontW.Call(neg, 0, 0, 0, 700, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(nome)))
	runtime.KeepAlive(nome)
	if o.fonte != 0 {
		procSelectObject.Call(o.mdc, o.fonte)
	}
	return nil
}

func (o *phOverlay) liberar() {
	if o.mdc != 0 {
		if o.bmpAntigo != 0 {
			procSelectObject.Call(o.mdc, o.bmpAntigo)
		}
		if o.bmp != 0 {
			procDeleteObject.Call(o.bmp)
		}
		if o.fonte != 0 {
			procDeleteObject.Call(o.fonte)
		}
		procDeleteDC.Call(o.mdc)
	}
	o.mdc, o.bmp, o.bmpAntigo, o.fonte = 0, 0, 0, 0
}

// ---------------------------------------------------------------- desenho

var phCorEstado = map[host.Estado]uint32{
	host.Ouvindo: 0x34C759, host.Pensando: 0x2F80ED, host.Verificando: 0xFFB020, host.Agindo: 0x7C5CFF,
	host.Pausado: 0xFF9500, host.Confirmar: 0xFFD60A, host.Erro: 0xFF3B30,
}

const (
	phCorMarca  = 0x32D7FF // ciano dos desenhos
	phCorTique  = 0x30D158 // verde do tique de checklist
	phCorCursor = 0x9EFF00
	phCorBranco = 0xFFFFFF
	phCorPreto  = 0x141414
)

// phRef converte 0xRRGGBB em COLORREF.
func phRef(c uint32) uintptr { return uintptr((c&0xFF)<<16 | c&0xFF00 | c>>16&0xFF) }

func (o *phOverlay) desenhar(hwnd uintptr) {
	if o.mdc == 0 {
		return
	}
	o.mu.Lock()
	cur := o.cursor
	marcas := append([]host.Marca(nil), o.marcas...)
	estado, texto := o.estado, o.texto
	xX, xY, xVis := o.xX, o.xY, o.xVis && o.xTem
	agora := time.Now()
	vivos := o.baloes[:0]
	for _, b := range o.baloes {
		if agora.Before(b.ate) {
			vivos = append(vivos, b)
		}
	}
	o.baloes = vivos
	baloes := append([]phBalao(nil), vivos...)
	o.mu.Unlock()
	if !cur.vis && len(marcas) == 0 && estado == host.Ocioso && len(baloes) == 0 {
		if o.visivel {
			procShowWindow.Call(hwnd, swHide)
			o.visivel = false
		}
		return
	}
	rc := phRect{0, 0, int32(o.w), int32(o.h)}
	br, _, _ := procCreateSolidBrush.Call(phCorChave)
	procFillRect.Call(o.mdc, uintptr(unsafe.Pointer(&rc)), br)
	procDeleteObject.Call(br)
	procSetBkMode.Call(o.mdc, phTransparente)

	d := phDesenho{dc: o.mdc, w: o.w, h: o.h}
	for _, m := range marcas {
		d.marca(m)
	}
	if xVis {
		d.dispensar(xX, xY)
	}
	if p := o.painel.Load(); p != nil {
		if len(baloes) > 0 {
			rc, anc, vis := p.Posicao()
			if vis {
				d.baloes(baloes, rc, anc)
			}
		}
	} else if estado != host.Ocioso {
		d.barra(estado, texto)
	}
	if cur.vis {
		d.cursor(cur.x, cur.y)
	}
	if !o.visivel {
		procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, uintptr(o.w), uintptr(o.h), swpNoActivate|swpShowWindow)
		o.visivel = true
	}
	sdc, _, _ := procGetDC.Call(hwnd)
	if sdc != 0 {
		procGdiBitBlt.Call(sdc, 0, 0, uintptr(o.w), uintptr(o.h), o.mdc, 0, 0, phRopSrcCopy)
		procReleaseDC.Call(hwnd, sdc)
	}
}

type phDesenho struct {
	dc   uintptr
	w, h int
}

// com seleciona caneta e pincel, roda f e devolve os objetos antigos.
func (d *phDesenho) com(traco uint32, esp int, fundo int64, f func()) {
	pen, _, _ := procCreatePen.Call(0, uintptr(esp), phRef(traco)) // PS_SOLID
	var br uintptr
	if fundo < 0 {
		br, _, _ = procGetStockObject.Call(5) // NULL_BRUSH
	} else {
		br, _, _ = procCreateSolidBrush.Call(phRef(uint32(fundo)))
	}
	op, _, _ := procSelectObject.Call(d.dc, pen)
	ob, _, _ := procSelectObject.Call(d.dc, br)
	f()
	procSelectObject.Call(d.dc, op)
	procSelectObject.Call(d.dc, ob)
	procDeleteObject.Call(pen)
	if fundo >= 0 {
		procDeleteObject.Call(br)
	}
}

func (d *phDesenho) linha(x1, y1, x2, y2 int) {
	procMoveToEx.Call(d.dc, uintptr(x1), uintptr(y1), 0)
	procLineTo.Call(d.dc, uintptr(x2), uintptr(y2))
}

func (d *phDesenho) retangulo(x, y, w, h int, c uint32) {
	d.com(c, 1, int64(c), func() {
		procRectangle.Call(d.dc, uintptr(x), uintptr(y), uintptr(x+w), uintptr(y+h))
	})
}

func (d *phDesenho) larguraTexto(s []uint16) int {
	if len(s) == 0 {
		return 0
	}
	var sz size
	procGetTextExtentPoint32W.Call(d.dc, uintptr(unsafe.Pointer(&s[0])), uintptr(len(s)), uintptr(unsafe.Pointer(&sz)))
	return int(sz.CX)
}

func (d *phDesenho) texto(x, y int, s []uint16, c uint32) {
	if len(s) == 0 {
		return
	}
	procSetTextColor.Call(d.dc, phRef(c))
	procTextOutW.Call(d.dc, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&s[0])), uintptr(len(s)))
}

// cabe corta o texto com reticências até caber em max px.
func (d *phDesenho) cabe(texto string, max int) []uint16 {
	r := []rune(texto)
	for {
		s := utf16.Encode(r)
		if len(r) <= 1 || d.larguraTexto(s) <= max {
			return s
		}
		r = r[:len(r)-1]
		if len(r) > 3 {
			r[len(r)-1], r[len(r)-2], r[len(r)-3] = '.', '.', '.'
		}
	}
}

func (d *phDesenho) etiqueta(x, y int, texto string, fundo, letra uint32) {
	s := d.cabe(texto, d.w/2)
	tw := d.larguraTexto(s)
	x = min(max(x, 4), d.w-tw-16)
	y = min(max(y, 4), d.h-30)
	d.retangulo(x, y, tw+12, 24, fundo)
	d.texto(x+6, y+3, s, letra)
}

// tracos liga os pontos de cada linha com a caneta redonda: contorno escuro
// por baixo, para o traço aparecer em fundo claro, e a cor por cima.
func (d *phDesenho) tracos(ls [][]traco.P, cor uint32, esp int) {
	for _, c := range [][2]uint32{{phCorPreto, uint32(esp + 4)}, {cor, uint32(esp)}} {
		d.com(c[0], int(c[1]), -1, func() {
			for _, l := range ls {
				if len(l) < 2 {
					continue
				}
				pts := make([]point, len(l))
				for i, p := range l {
					pts[i] = point{int32(p.X), int32(p.Y)}
				}
				procPolyline.Call(d.dc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
			}
		})
	}
}

// marca desenha uma anotação com traço de mão (pacote traco): ciano, e verde
// para o tique de checklist.
func (d *phDesenho) marca(m host.Marca) {
	cor := uint32(phCorMarca)
	if m.Tipo == host.Tique {
		cor = phCorTique
	}
	d.tracos(traco.Linhas(m), cor, 4)
	if x, y, ok := traco.Legenda(m); ok {
		d.etiqueta(x, y, m.Texto, phCorPreto, phCorMarca)
	}
}

// dispensar desenha o X redondo que apaga os desenhos, com o centro em (x,y).
func (d *phDesenho) dispensar(x, y int) {
	r := traco.RaioX
	d.com(phCorBranco, 2, int64(phCorPreto), func() {
		procEllipse.Call(d.dc, uintptr(x-r), uintptr(y-r), uintptr(x+r+1), uintptr(y+r+1))
	})
	d.com(phCorBranco, 2, -1, func() {
		d.linha(x-4, y-4, x+5, y+5)
		d.linha(x+4, y-4, x-5, y+5)
	})
}

func (d *phDesenho) barra(e host.Estado, texto string) {
	if texto == "" {
		texto = "Barroso Pilot"
	}
	s := d.cabe(texto, d.w-190)
	tw := d.larguraTexto(s)
	w, h := tw+70, 38
	x, y := (d.w-w)/2, 12
	c := phCorEstado[e]
	d.retangulo(x-3, y-3, w+6, h+6, c)
	d.retangulo(x, y, w, h, phCorPreto)
	d.retangulo(x+14, y+h/2-6, 12, 12, c)
	d.texto(x+38, y+h/2-10, s, phCorBranco)
}

// cursor desenha a seta do Pilot: preta com contorno branco, maior que a do
// sistema, com a ponta em (x,y).
func (d *phDesenho) cursor(x, y int) {
	pts := [][2]int32{{0, 0}, {0, 31}, {8, 24}, {14, 38}, {21, 35}, {15, 22}, {25, 22}}
	var buf [7]point
	for i, p := range pts {
		buf[i] = point{int32(x) + p[0], int32(y) + p[1]}
	}
	d.com(phCorBranco, 5, int64(phCorPreto), func() { procPolygon.Call(d.dc, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) })
	d.com(phCorPreto, 1, int64(phCorPreto), func() { procPolygon.Call(d.dc, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) })
}

// ---------------------------------------------------------------- balões

const (
	phMaxBaloes = 3
	phVidaBalao = 14 * time.Second
)

type phBalao struct {
	chave, texto string
	ate          time.Time
}

// Balao mostra uma cápsula escura com texto branco ao lado do painel. Com a
// mesma chave, troca o texto (fala em andamento); no máximo 3 de cada vez.
func (o *phOverlay) Balao(chave, texto string) {
	texto = strings.TrimSpace(texto)
	o.mu.Lock()
	for i, b := range o.baloes {
		if b.chave == chave {
			if texto == "" {
				o.baloes = append(o.baloes[:i], o.baloes[i+1:]...)
			} else {
				o.baloes[i].texto, o.baloes[i].ate = texto, time.Now().Add(phVidaBalao)
			}
			o.mu.Unlock()
			o.acordar()
			return
		}
	}
	if texto != "" {
		o.baloes = append(o.baloes, phBalao{chave, texto, time.Now().Add(phVidaBalao)})
		if len(o.baloes) > phMaxBaloes {
			o.baloes = o.baloes[len(o.baloes)-phMaxBaloes:]
		}
	}
	o.mu.Unlock()
	o.acordar()
}

// quebrar divide o texto em linhas de no máximo max px (no máximo n linhas).
func (d *phDesenho) quebrar(texto string, max, n int) []string {
	var linhas []string
	atual := ""
	for _, p := range strings.Fields(texto) {
		t := p
		if atual != "" {
			t = atual + " " + p
		}
		if atual != "" && d.larguraTexto(utf16.Encode([]rune(t))) > max {
			linhas = append(linhas, atual)
			atual = p
		} else {
			atual = t
		}
	}
	if atual != "" {
		linhas = append(linhas, atual)
	}
	if len(linhas) > n {
		linhas = linhas[len(linhas)-n:]
		linhas[0] = "…" + linhas[0]
	}
	return linhas
}

// baloes empilha as cápsulas do lado do painel que tem espaço: abaixo dele
// quando ele está no topo, acima quando está embaixo.
func (d *phDesenho) baloes(bs []phBalao, rc phRect, anc int) {
	const larg, pad, entre = 440, 14, 8
	alt := 22
	baixo := anc >= phAncoraBaixoEsq
	y := int(rc.B) + entre
	if baixo {
		y = int(rc.T) - entre
	}
	for _, b := range bs {
		ls := d.quebrar(b.texto, larg-2*pad, 4)
		if len(ls) == 0 {
			continue
		}
		w := 0
		for _, l := range ls {
			w = max(w, d.larguraTexto(utf16.Encode([]rune(l))))
		}
		w += 2 * pad
		h := len(ls)*alt + 2*8
		var x int
		switch anc {
		case phAncoraTopoEsq, phAncoraBaixoEsq:
			x = int(rc.L)
		case phAncoraTopoDir, phAncoraBaixoDir:
			x = int(rc.R) - w
		default:
			x = (int(rc.L)+int(rc.R))/2 - w/2
		}
		x = min(max(x, 8), d.w-w-8)
		yy := y
		if baixo {
			yy = y - h
		}
		d.com(0x3A3A3C, 1, 0x101012, func() {
			procRoundRect.Call(d.dc, uintptr(x), uintptr(yy), uintptr(x+w), uintptr(yy+h), 28, 28)
		})
		for i, l := range ls {
			d.texto(x+pad, yy+8+i*alt, utf16.Encode([]rune(l)), phCorBranco)
		}
		if baixo {
			y = yy - entre
		} else {
			y = yy + h + entre
		}
	}
}

// phExcluirDaCaptura tira a janela de qualquer captura de tela (WDA_EXCLUDEFROMCAPTURE,
// Windows 10 2004+): o modelo vê a tela do usuário sem o overlay e o painel do
// Pilot, e o "tela_mudou" do agente não dispara por causa dos próprios desenhos.
// Em Windows mais antigo a chamada falha e fica o comportamento anterior.
func phExcluirDaCaptura(hwnd uintptr) bool {
	r, _, _ := procSetWindowDisplayAffinity.Call(hwnd, 0x11)
	return r != 0
}
