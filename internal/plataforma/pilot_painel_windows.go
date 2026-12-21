//go:build windows

package plataforma

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// phPainel é a janela de controle do Pilot: uma pílula pequena, em primeiro
// plano, que o usuário CLICA (o overlay de tela cheia deixa tudo passar).
// Mostra o estado (Ouvindo, Trabalhando…), o botão de mudo do microfone, o
// campo para escrever, o Stop (só quando há tarefa) e o minimizar. Dá para
// arrastá-la; ao soltar ela gruda no canto ou no centro do topo mais perto.
//
// Roda na thread do overlay (a mesma que bombeia as mensagens). Clicar nela
// não rouba o foco do aplicativo do usuário, exceto no botão do teclado: aí
// ela ativa para receber o texto digitado, que ela mesma desenha.

const (
	phClassePainel = "BarrosoPilotPainelWindow"

	phWmPainelAtualizar = 0x8012

	phWmEraseBkgnd   = 0x0014
	phWmPaint        = 0x000F
	phWmMouseActiv   = 0x0021
	phWmKillFocus    = 0x0008
	phWmChar         = 0x0102
	phWmLButtonUp    = 0x0202
	phWmMouseMovePn  = 0x0200
	phWmLButtonDownP = 0x0201

	phAncoraTopoCentro = 0
	phAncoraTopoEsq    = 1
	phAncoraTopoDir    = 2
	phAncoraBaixoEsq   = 3
	phAncoraBaixoDir   = 4

	phBtNenhum  = 0
	phBtMic     = 1
	phBtTeclado = 2
	phBtParar   = 3
	phBtMin     = 4
	phBtOrbe    = 5
	phBtGravar  = 6
	phBtOnda    = 7 // onda sonora: encerra a sessão de voz
	phBtRitmo   = 8 // velocidade: Deliberado, Equilibrado, Rápido
	phBtTotal   = 9

	phMaxTexto = 400 // runas no campo de texto
)

var (
	procBeginPaint            = user32.NewProc("BeginPaint")
	procEndPaint              = user32.NewProc("EndPaint")
	procInvalidateRect        = user32.NewProc("InvalidateRect")
	procSetWindowRgn          = user32.NewProc("SetWindowRgn")
	procSetCapture            = user32.NewProc("SetCapture")
	procReleaseCapture        = user32.NewProc("ReleaseCapture")
	procPnSetForeground       = user32.NewProc("SetForegroundWindow")
	procPnSetFocus            = user32.NewProc("SetFocus")
	procPnLoadCursor          = user32.NewProc("LoadCursorW")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	procGetDpiForSystem       = user32.NewProc("GetDpiForSystem")
	procCreateCompatBitmap    = gdi32.NewProc("CreateCompatibleBitmap")
	procRoundRect             = gdi32.NewProc("RoundRect")
	procCreateRoundRectRgn    = gdi32.NewProc("CreateRoundRectRgn")
)

type phPaintStruct struct {
	Hdc uintptr
	_   [64]byte
}

// phEscalaDPI é a escala da tela principal (1.0 = 96 dpi).
func phEscalaDPI() float64 {
	if procGetDpiForSystem.Find() == nil {
		if d, _, _ := procGetDpiForSystem.Call(); d >= 96 {
			return float64(d) / 96
		}
	}
	return 1
}

// phAreaTrabalho é a tela sem a barra de tarefas.
func phAreaTrabalho(w, h int) phRect {
	var rc phRect
	if r, _, _ := procSystemParametersInfoW.Call(0x0030, 0, uintptr(unsafe.Pointer(&rc)), 0); r == 0 || rc.R <= rc.L || rc.B <= rc.T {
		return phRect{0, 0, int32(w), int32(h)}
	}
	return rc
}

var phPainelAtual atomic.Pointer[phPainel]

type phLayoutPainel struct {
	w, h  int
	orbe  phRect
	texto phRect
	btn   [phBtTotal]phRect
	tem   [phBtTotal]bool
	campo phRect
}

type phPainel struct {
	ctl chan host.Controle

	hwnd atomic.Uintptr

	mu      sync.Mutex
	estado  host.Estado
	texto   string
	mudo    bool
	grava   bool   // a sessão está sendo gravada (ponto vermelho aceso)
	gravTem bool   // há gravador: o botão de gravação aparece
	titulo  string // título da tarefa em curso ("" = sem título)
	ritmo   int    // barras da velocidade: 1 a 3; 0 = o botão não aparece
	mini    bool
	entrada bool
	buf     []rune
	ancora  int
	rc      phRect // retângulo atual na tela
	visivel bool

	// só a thread do painel
	k                  float64
	sw, sh             int
	dc, bmp, bmpAntigo uintptr
	fonte, fonteMenor  uintptr
	maxW, maxH         int
	lay                phLayoutPainel
	baixo              int
	arrastando, moveu  bool
	ax, ay             int32 // ponteiro (tela) ao apertar
	wx, wy             int32 // janela ao apertar
	alto               uint16
	tamAnterior        [2]int
	digitando          atomic.Bool

	// retângulo e visibilidade lidos pelo hook do mouse sem travar
	rcA  [4]atomic.Int32
	visA atomic.Bool
}

// guardar publica o retângulo atual (chamar com p.mu travado ou sozinho).
func (p *phPainel) guardar(rc phRect, vis bool) {
	p.rc = rc
	p.rcA[0].Store(rc.L)
	p.rcA[1].Store(rc.T)
	p.rcA[2].Store(rc.R)
	p.rcA[3].Store(rc.B)
	p.visA.Store(vis)
}

// contem diz se o ponto (tela) está sobre o painel visível. Leve: roda dentro
// do hook de mouse.
func (p *phPainel) contem(x, y int32) bool {
	return p.visA.Load() && x >= p.rcA[0].Load() && x < p.rcA[2].Load() && y >= p.rcA[1].Load() && y < p.rcA[3].Load()
}

// desviar move o painel para outro canto se (x,y) cair em cima dele, para
// que o clique do agente nunca acerte os controles do Pilot. Pode ser
// chamada de qualquer thread.
func (p *phPainel) desviar(x, y int) {
	p.mu.Lock()
	rc, vis, anc := p.rc, p.visivel, p.ancora
	p.mu.Unlock()
	m := int32(p.px(24))
	if !vis || int32(x) < rc.L-m || int32(x) >= rc.R+m || int32(y) < rc.T-m || int32(y) >= rc.B+m {
		return
	}
	w, h := int(rc.R-rc.L), int(rc.B-rc.T)
	for i := 1; i <= phAncoraBaixoDir; i++ {
		a := (anc + i) % (phAncoraBaixoDir + 1)
		ax, ay := p.posicaoAncora(a, w, h)
		if int32(x) >= int32(ax)-m && int32(x) < int32(ax+w)+m && int32(y) >= int32(ay)-m && int32(y) < int32(ay+h)+m {
			continue
		}
		p.mu.Lock()
		p.ancora = a
		p.guardar(phRect{int32(ax), int32(ay), int32(ax + w), int32(ay + h)}, true)
		p.mu.Unlock()
		if hw := p.hwnd.Load(); hw != 0 {
			procSetWindowPos.Call(hw, hwndTopmost, uintptr(ax), uintptr(ay), 0, 0, swpNoActivate|swpNoSize)
		}
		p.acordar()
		return
	}
}

func (p *phPainel) px(v int) int { return int(float64(v)*p.k + 0.5) }

func phNovoPainel(sw, sh int) (*phPainel, error) {
	// Nasce no canto inferior direito: o topo cobre as abas do navegador.
	p := &phPainel{ctl: make(chan host.Controle, 16), k: phEscalaDPI(), sw: sw, sh: sh, ancora: phAncoraBaixoDir}
	if !phPainelAtual.CompareAndSwap(nil, p) {
		return nil, errors.New("já existe um painel do Pilot neste processo")
	}
	fail := func(err error) (*phPainel, error) {
		p.liberar()
		phPainelAtual.CompareAndSwap(p, nil)
		return nil, err
	}
	nome, _ := windows.UTF16PtrFromString(phClassePainel)
	inst := moduleHandle()
	seta, _, _ := procPnLoadCursor.Call(0, 32512) // IDC_ARROW
	wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: phWndProcPainel, Instance: inst, Cursor: seta, ClassName: nome}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 && !errors.Is(err, windows.ERROR_CLASS_ALREADY_EXISTS) {
		return fail(fmt.Errorf("RegisterClassExW painel: %w", win32Error(err)))
	}
	// Em camadas (alfa 255): o BitBlt da captura não inclui janelas em
	// camadas, então o painel não aparece nos quadros enviados ao modelo.
	ex := uintptr(wsExTopmost | wsExToolwindow | wsExLayered)
	hwnd, _, err := procCreateWindowExW.Call(ex, uintptr(unsafe.Pointer(nome)), 0, wsPopup, 0, 0, 10, 10, 0, 0, inst, 0)
	if hwnd == 0 {
		return fail(fmt.Errorf("CreateWindowExW painel: %w", win32Error(err)))
	}
	procSetLayeredWindowAttributes.Call(hwnd, 0, 255, 0x2)
	phExcluirDaCaptura(hwnd)
	p.hwnd.Store(hwnd)
	p.maxW, p.maxH = p.px(760), p.px(96)
	sdc, _, _ := procGetDC.Call(0)
	if sdc == 0 {
		procDestroyWindow.Call(hwnd)
		return fail(errors.New("GetDC painel"))
	}
	p.dc, _, _ = procCreateCompatibleDC.Call(sdc)
	p.bmp, _, _ = procCreateCompatBitmap.Call(sdc, uintptr(p.maxW), uintptr(p.maxH))
	procReleaseDC.Call(0, sdc)
	if p.dc == 0 || p.bmp == 0 {
		procDestroyWindow.Call(hwnd)
		return fail(errors.New("superfície do painel"))
	}
	p.bmpAntigo, _, _ = procSelectObject.Call(p.dc, p.bmp)
	fn, _ := windows.UTF16PtrFromString("Segoe UI")
	neg := func(v int) uintptr { return uintptr(^uint64(v) + 1) }
	p.fonte, _, _ = procCreateFontW.Call(neg(p.px(15)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(fn)))
	p.fonteMenor, _, _ = procCreateFontW.Call(neg(p.px(12)), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 4, 0, uintptr(unsafe.Pointer(fn)))
	procSetBkMode.Call(p.dc, phTransparente)
	procSetTimer.Call(hwnd, 5, 1000, 0)
	return p, nil
}

func (p *phPainel) liberar() {
	if p.dc != 0 {
		if p.bmpAntigo != 0 {
			procSelectObject.Call(p.dc, p.bmpAntigo)
		}
		if p.bmp != 0 {
			procDeleteObject.Call(p.bmp)
		}
		procDeleteDC.Call(p.dc)
	}
	for _, f := range []uintptr{p.fonte, p.fonteMenor} {
		if f != 0 {
			procDeleteObject.Call(f)
		}
	}
	p.dc, p.bmp, p.bmpAntigo, p.fonte, p.fonteMenor = 0, 0, 0, 0, 0
}

func (p *phPainel) destruir() {
	if h := p.hwnd.Swap(0); h != 0 {
		procDestroyWindow.Call(h)
	}
	p.liberar()
	phPainelAtual.CompareAndSwap(p, nil)
}

func (p *phPainel) acordar() {
	if h := p.hwnd.Load(); h != 0 {
		procPostMessageW.Call(h, phWmPainelAtualizar, 0, 0)
	}
}

// ------------------------------------------------------------- API (qualquer thread)

func (p *phPainel) Definir(e host.Estado, t string) {
	p.mu.Lock()
	p.estado, p.texto = e, t
	if e == host.Ocioso {
		p.entrada = false
		p.digitando.Store(false)
		if en := phEntradaAtual.Load(); en != nil {
			en.digitando.Store(false)
		}
	}
	p.mu.Unlock()
	p.acordar()
}

func (p *phPainel) Silenciado(mudo bool) {
	p.mu.Lock()
	p.mudo = mudo
	p.mu.Unlock()
	p.acordar()
}

// Gravando acende ou apaga o ponto vermelho de gravação. A primeira chamada
// faz o botão aparecer: sem gravador o painel não mostra nada sobre gravação.
func (p *phPainel) Gravando(ligado bool) {
	p.mu.Lock()
	p.grava, p.gravTem = ligado, true
	p.mu.Unlock()
	p.acordar()
}

// Titulo põe (ou tira, com "") o título da tarefa ao lado do estado.
func (p *phPainel) Titulo(t string) {
	p.mu.Lock()
	p.titulo = strings.TrimSpace(t)
	p.mu.Unlock()
	p.acordar()
}

// Ritmo mostra a velocidade em uso: 1 (Deliberado), 2 (Equilibrado) ou 3
// (Rápido) barras. A primeira chamada faz o botão aparecer.
func (p *phPainel) Ritmo(barras int) {
	p.mu.Lock()
	p.ritmo = min(max(barras, 1), 3)
	p.mu.Unlock()
	p.acordar()
}

func (p *phPainel) enviar(c host.Controle) {
	select {
	case p.ctl <- c:
	default:
	}
}

// Posicao devolve onde o painel está e a âncora, para os balões escolherem
// o lugar que não o cobre.
func (p *phPainel) Posicao() (phRect, int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rc, p.ancora, p.visivel
}

// ------------------------------------------------------------- layout

var phCorOrbe = map[host.Estado]uint32{
	host.Ouvindo: 0x32D4F5, host.Pensando: 0x32D4F5, host.Verificando: 0x32D4F5, host.Agindo: 0x32D4F5,
	host.Pausado: 0xFF9F0A, host.Confirmar: 0xFFD60A, host.Erro: 0xFF453A,
}

const (
	phPnFundo    = 0x1F2023
	phPnBotao    = 0x34363A
	phPnBotaoOn  = 0x4A4D52
	phPnTexto    = 0xF5F5F7
	phPnApagado  = 0x9A9AA0
	phPnVermelho = 0xFF453A
)

// calcular mede o conteúdo e monta os retângulos (em coordenadas do cliente).
func (p *phPainel) calcular(estado host.Estado, texto string, mini, entrada bool, buf []rune) phLayoutPainel {
	var l phLayoutPainel
	k := p.px
	alt := k(40)
	pad := k(9)
	d := phDesenho{dc: p.dc, w: p.maxW, h: p.maxH}
	if mini {
		l.w, l.h = alt, alt
		l.orbe = phRect{int32(k(8)), int32(k(8)), int32(alt - k(8)), int32(alt - k(8))}
		l.btn[phBtOrbe], l.tem[phBtOrbe] = phRect{0, 0, int32(alt), int32(alt)}, true
		return l
	}
	procSelectObject.Call(p.dc, p.fonte)
	p.mu.Lock()
	gravTem, ritmo, titulo := p.gravTem, p.ritmo, p.titulo
	p.mu.Unlock()
	larg := k(300)
	if titulo != "" {
		larg = k(360)
	}
	s := d.cabe(phRotulo(estado, texto, titulo), larg)
	tw := d.larguraTexto(s)
	x := pad
	l.orbe = phRect{int32(x), int32((alt - k(22)) / 2), int32(x + k(22)), int32((alt-k(22))/2 + k(22))}
	x += k(22) + k(10)
	l.texto = phRect{int32(x), 0, int32(x + tw), int32(alt)}
	x += tw + k(12)
	bw := k(28)
	add := func(i int) {
		l.btn[i], l.tem[i] = phRect{int32(x), int32((alt - bw) / 2), int32(x + bw), int32((alt-bw)/2 + bw)}, true
		x += bw + k(6)
	}
	if gravTem {
		add(phBtGravar)
	}
	if ritmo > 0 {
		add(phBtRitmo)
	}
	add(phBtMic)
	add(phBtTeclado)
	if phTrabalhando(estado) {
		add(phBtParar)
	}
	add(phBtOnda)
	add(phBtMin)
	l.w = x - k(6) + pad
	l.h = alt
	if entrada {
		l.w = max(l.w, k(380))
		l.h = alt + k(44)
		l.campo = phRect{int32(pad), int32(alt), int32(l.w - pad), int32(alt + k(34))}
	}
	return l
}

func (p *phPainel) posicaoAncora(a, w, h int) (int, int) {
	tr := phAreaTrabalho(p.sw, p.sh)
	m := p.px(10)
	switch a {
	case phAncoraTopoEsq:
		return int(tr.L) + m, int(tr.T) + m
	case phAncoraTopoDir:
		return int(tr.R) - w - m, int(tr.T) + m
	case phAncoraBaixoEsq:
		return int(tr.L) + m, int(tr.B) - h - m
	case phAncoraBaixoDir:
		return int(tr.R) - w - m, int(tr.B) - h - m
	}
	return (int(tr.L)+int(tr.R)-w)/2 + 0, int(tr.T) + m
}

// atualizar roda na thread do painel: relê o estado, mede, posiciona e repinta.
func (p *phPainel) atualizar(hwnd uintptr) {
	p.mu.Lock()
	estado, texto, mini, entrada := p.estado, p.texto, p.mini, p.entrada
	buf := append([]rune(nil), p.buf...)
	anc := p.ancora
	p.mu.Unlock()
	if estado == host.Ocioso {
		p.mu.Lock()
		vis := p.visivel
		p.visivel = false
		p.guardar(p.rc, false)
		p.mu.Unlock()
		if vis {
			procShowWindow.Call(hwnd, swHide)
		}
		return
	}
	lay := p.calcular(estado, texto, mini, entrada, buf)
	p.lay = lay
	x, y := p.posicaoAncora(anc, lay.w, lay.h)
	if p.arrastando && p.moveu {
		x, y = int(p.wx), int(p.wy)
	}
	flags := uintptr(swpNoActivate)
	p.mu.Lock()
	jaVisivel := p.visivel
	p.visivel = true
	p.guardar(phRect{int32(x), int32(y), int32(x + lay.w), int32(y + lay.h)}, true)
	p.mu.Unlock()
	if !jaVisivel {
		flags |= swpShowWindow
	}
	procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(x), uintptr(y), uintptr(lay.w), uintptr(lay.h), flags)
	if p.tamAnterior != [2]int{lay.w, lay.h} || !jaVisivel {
		p.tamAnterior = [2]int{lay.w, lay.h}
		raio := lay.h
		if entrada && !mini {
			raio = p.px(40)
		}
		rg, _, _ := procCreateRoundRectRgn.Call(0, 0, uintptr(lay.w+1), uintptr(lay.h+1), uintptr(raio), uintptr(raio))
		procSetWindowRgn.Call(hwnd, rg, 1) // o sistema passa a ser dono da região
	}
	procInvalidateRect.Call(hwnd, 0, 0)
}

// ------------------------------------------------------------- desenho

func (d *phDesenho) circulo(cx, cy, r int, c uint32) {
	d.com(c, 1, int64(c), func() { procEllipse.Call(d.dc, uintptr(cx-r), uintptr(cy-r), uintptr(cx+r), uintptr(cy+r)) })
}

func (d *phDesenho) redondo(x, y, w, h, r int, fundo uint32) {
	d.com(fundo, 1, int64(fundo), func() {
		procRoundRect.Call(d.dc, uintptr(x), uintptr(y), uintptr(x+w), uintptr(y+h), uintptr(r), uintptr(r))
	})
}

func (p *phPainel) pintar(hwnd uintptr) {
	var ps phPaintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 || p.dc == 0 {
		return
	}
	p.mu.Lock()
	estado, texto, mudo, mini, entrada := p.estado, p.texto, p.mudo, p.mini, p.entrada
	grava, ritmo, titulo := p.grava, p.ritmo, p.titulo
	buf := append([]rune(nil), p.buf...)
	p.mu.Unlock()
	l := p.lay
	if l.w <= 0 || l.w > p.maxW || l.h > p.maxH {
		return
	}
	k := p.px
	d := phDesenho{dc: p.dc, w: p.maxW, h: p.maxH}
	d.retangulo(0, 0, p.maxW, p.maxH, phPnFundo)
	cor := phCorOrbe[estado]
	if cor == 0 {
		cor = 0x32D4F5
	}
	cx, cy := int(l.orbe.L+l.orbe.R)/2, int(l.orbe.T+l.orbe.B)/2
	r := int(l.orbe.R-l.orbe.L) / 2
	d.circulo(cx, cy, r, cor)
	d.circulo(cx-k(3), cy-k(3), r*45/100, 0xC9F6FF)
	if mini {
		if grava {
			// minimizado, o ponto vermelho fica no canto do orbe
			d.circulo(int(l.orbe.R)-k(2), int(l.orbe.T)+k(2), k(4), phPnVermelho)
		}
		blit(hdc, p.dc, l.w, l.h)
		return
	}
	procSelectObject.Call(p.dc, p.fonte)
	s := d.cabe(phRotulo(estado, texto, titulo), int(l.texto.R-l.texto.L)+k(2))
	d.texto(int(l.texto.L), k(10), s, phPnTexto)
	if entrada {
		_ = s
	}
	bt := func(i int, ativo bool) (int, int, int) {
		rc := l.btn[i]
		bx, by := int(rc.L+rc.R)/2, int(rc.T+rc.B)/2
		fundo := uint32(phPnBotao)
		if ativo {
			fundo = phPnBotaoOn
		}
		d.circulo(bx, by, int(rc.R-rc.L)/2, fundo)
		return bx, by, int(rc.R-rc.L) / 2
	}
	pena := func(cor uint32, esp int, f func()) { d.com(cor, esp, -1, f) }
	// gravação: ponto vermelho cheio gravando; anel apagado com a gravação desligada
	if l.tem[phBtGravar] {
		bx, by, _ := bt(phBtGravar, false)
		if grava {
			d.circulo(bx, by, k(6), phPnVermelho)
		} else {
			pena(phPnApagado, max(2, k(2)), func() {
				procEllipse.Call(d.dc, uintptr(bx-k(6)), uintptr(by-k(6)), uintptr(bx+k(6)), uintptr(by+k(6)))
			})
		}
	}
	// velocidade: três barras crescentes; acesas até a velocidade em uso
	if l.tem[phBtRitmo] {
		bx, by, _ := bt(phBtRitmo, false)
		for i := 0; i < 3; i++ {
			c := uint32(phPnApagado)
			if i < ritmo {
				c = phPnTexto
			}
			alt := k(4 + 4*i)
			d.retangulo(bx-k(7)+i*k(5), by+k(6)-alt, k(3), alt, c)
		}
	}
	// onda sonora: encerra a sessão de voz
	if l.tem[phBtOnda] {
		bx, by, _ := bt(phBtOnda, false)
		for i, alt := range []int{4, 9, 14, 9, 4} {
			d.redondo(bx-k(8)+i*k(4)-k(1), by-k(alt)/2, k(2)+1, k(alt), k(2), 0x32D4F5)
		}
	}
	// mic
	{
		fundo := mudo
		bx, by, rr := bt(phBtMic, false)
		if fundo {
			d.circulo(bx, by, rr, 0x5A2A27)
		}
		c := uint32(phPnTexto)
		if fundo {
			c = phPnVermelho
		}
		d.redondo(bx-k(3), by-k(8), k(7), k(11), k(6), c)
		pena(c, max(1, k(1)), func() {
			d.linha(bx, by+k(5), bx, by+k(9))
			d.linha(bx-k(4), by+k(9), bx+k(5), by+k(9))
		})
		if fundo {
			pena(phPnVermelho, max(2, k(2)), func() { d.linha(bx-k(8), by-k(8), bx+k(8), by+k(8)) })
		}
	}
	// teclado
	{
		bx, by, _ := bt(phBtTeclado, entrada)
		pena(phPnTexto, max(1, k(1)), func() {
			procRoundRect.Call(d.dc, uintptr(bx-k(8)), uintptr(by-k(5)), uintptr(bx+k(8)), uintptr(by+k(6)), uintptr(k(3)), uintptr(k(3)))
		})
		for i := -1; i <= 1; i++ {
			d.retangulo(bx+i*k(4)-k(1), by-k(2), k(2), k(2), phPnTexto)
		}
		d.retangulo(bx-k(4), by+k(2), k(8), k(1)+1, phPnTexto)
	}
	if l.tem[phBtParar] {
		bx, by, rr := bt(phBtParar, false)
		d.circulo(bx, by, rr, phPnVermelho)
		d.redondo(bx-k(4), by-k(4), k(8), k(8), k(2), 0xFFFFFF)
	}
	if l.tem[phBtMin] {
		bx, by, _ := bt(phBtMin, false)
		pena(phPnTexto, max(1, k(1)), func() {
			d.linha(bx-k(4), by-k(4), bx+k(4), by+k(4))
			d.linha(bx-k(4), by+k(4), bx+k(4), by-k(4))
		})
	}
	if entrada {
		c := l.campo
		d.redondo(int(c.L), int(c.T), int(c.R-c.L), int(c.B-c.T), k(24), phPnBotao)
		procSelectObject.Call(p.dc, p.fonte)
		w := int(c.R-c.L) - k(24)
		if len(buf) == 0 {
			procSelectObject.Call(p.dc, p.fonteMenor)
			d.texto(int(c.L)+k(12), int(c.T)+k(8), utf16.Encode([]rune("Escreva para o Pilot e aperte Enter (Esc fecha)")), phPnApagado)
		} else {
			// mostra o fim do texto, que é onde o cursor está
			rs := buf
			for len(rs) > 1 && d.larguraTexto(utf16.Encode(append(append([]rune(nil), rs...), '|'))) > w {
				rs = rs[1:]
			}
			d.texto(int(c.L)+k(12), int(c.T)+k(7), utf16.Encode(append(append([]rune(nil), rs...), '|')), phPnTexto)
		}
	}
	blit(hdc, p.dc, l.w, l.h)
}

func blit(dst, src uintptr, w, h int) {
	procGdiBitBlt.Call(dst, 0, 0, uintptr(w), uintptr(h), src, 0, 0, phRopSrcCopy)
}

// ------------------------------------------------------------- mouse e teclado

func phXY(lp uintptr) (int, int) { return int(int16(lp & 0xFFFF)), int(int16(lp >> 16 & 0xFFFF)) }

func (p *phPainel) acertar(x, y int) int {
	p.mu.Lock()
	mini := p.mini
	p.mu.Unlock()
	for i := phBtMic; i < phBtTotal; i++ {
		if !p.lay.tem[i] || (i == phBtOrbe) != mini {
			continue
		}
		r := p.lay.btn[i]
		if int32(x) >= r.L && int32(x) < r.R && int32(y) >= r.T && int32(y) < r.B {
			return i
		}
	}
	return phBtNenhum
}

func phPonteiroTela() (int32, int32) {
	var pt point
	procGetCurPos.Call(uintptr(unsafe.Pointer(&pt)))
	return pt.X, pt.Y
}

// querAtivar diz se um clique ATIVA a janela: só no botão do teclado ou
// dentro do campo de texto; nos demais o foco continua com o aplicativo do usuário.
func (p *phPainel) querAtivar() bool {
	p.mu.Lock()
	rc, entrada := p.rc, p.entrada
	p.mu.Unlock()
	x, y := phPonteiroTela()
	cx, cy := int(x-rc.L), int(y-rc.T)
	if entrada && cy >= p.px(40) {
		return true
	}
	return p.acertar(cx, cy) == phBtTeclado
}

func (p *phPainel) apertou(hwnd uintptr, lp uintptr) {
	x, y := phXY(lp)
	p.baixo = p.acertar(x, y)
	p.arrastando, p.moveu = true, false
	p.ax, p.ay = phPonteiroTela()
	p.mu.Lock()
	p.wx, p.wy = p.rc.L, p.rc.T
	p.mu.Unlock()
	procSetCapture.Call(hwnd)
}

func (p *phPainel) moveuMouse(hwnd uintptr) {
	if !p.arrastando || p.baixo != phBtNenhum {
		return
	}
	mx, my := phPonteiroTela()
	dx, dy := mx-p.ax, my-p.ay
	if !p.moveu && (dx*dx+dy*dy) < int32(p.px(5)*p.px(5)) {
		return
	}
	p.moveu = true
	p.mu.Lock()
	rc := p.rc
	p.mu.Unlock()
	nx, ny := p.wx+dx, p.wy+dy
	procSetWindowPos.Call(hwnd, hwndTopmost, uintptr(nx), uintptr(ny), 0, 0, swpNoActivate|swpNoSize)
	p.mu.Lock()
	p.guardar(phRect{nx, ny, nx + (rc.R - rc.L), ny + (rc.B - rc.T)}, true)
	p.mu.Unlock()
}

func (p *phPainel) soltou(hwnd uintptr, lp uintptr) {
	if !p.arrastando {
		return
	}
	procReleaseCapture.Call()
	p.arrastando = false
	if p.moveu {
		p.moveu = false
		p.mu.Lock()
		rc := p.rc
		p.mu.Unlock()
		w, h := int(rc.R-rc.L), int(rc.B-rc.T)
		melhor, dist := 0, int64(1<<62)
		for a := phAncoraTopoCentro; a <= phAncoraBaixoDir; a++ {
			ax, ay := p.posicaoAncora(a, w, h)
			dx, dy := int64(ax-int(rc.L)), int64(ay-int(rc.T))
			if d := dx*dx + dy*dy; d < dist {
				melhor, dist = a, d
			}
		}
		p.mu.Lock()
		p.ancora = melhor
		p.mu.Unlock()
		p.atualizar(hwnd)
		return
	}
	x, y := phXY(lp)
	if p.baixo != phBtNenhum && p.acertar(x, y) == p.baixo {
		p.clicou(hwnd, p.baixo)
	}
}

func (p *phPainel) clicou(hwnd uintptr, b int) {
	p.mu.Lock()
	switch b {
	case phBtMic:
		p.mudo = !p.mudo
		m := p.mudo
		p.mu.Unlock()
		p.enviar(host.Controle{Tipo: host.Silenciar, Ligado: m})
		p.atualizar(hwnd)
		return
	case phBtTeclado:
		p.entrada = !p.entrada
		on := p.entrada
		p.mu.Unlock()
		p.marcarDigitando(on)
		p.atualizar(hwnd)
		if on {
			procPnSetForeground.Call(hwnd)
			procPnSetFocus.Call(hwnd)
		}
		return
	case phBtParar:
		p.mu.Unlock()
		p.enviar(host.Controle{Tipo: host.Parar})
		return
	case phBtOnda:
		p.mu.Unlock()
		p.enviar(host.Controle{Tipo: host.Encerrar})
		return
	case phBtRitmo:
		// as barras só mudam quando o agente confirmar (Ritmo)
		p.mu.Unlock()
		p.enviar(host.Controle{Tipo: host.Velocidade})
		return
	case phBtGravar:
		// o ponto só muda quando o gravador confirmar (Gravando)
		quer := !p.grava
		p.mu.Unlock()
		p.enviar(host.Controle{Tipo: host.Gravar, Ligado: quer})
		return
	case phBtMin:
		p.mini, p.entrada = true, false
		p.mu.Unlock()
		p.marcarDigitando(false)
		p.atualizar(hwnd)
		return
	case phBtOrbe:
		p.mini = false
		p.mu.Unlock()
		p.atualizar(hwnd)
		return
	}
	p.mu.Unlock()
}

// marcarDigitando avisa o observador de teclado: enquanto o campo do painel
// está aberto, Enter e Esc são do campo e não confirmam nem pausam nada.
func (p *phPainel) marcarDigitando(on bool) {
	p.digitando.Store(on)
	if en := phEntradaAtual.Load(); en != nil {
		en.digitando.Store(on)
	}
}

func (p *phPainel) caractere(hwnd uintptr, wp uintptr) {
	p.mu.Lock()
	if !p.entrada {
		p.mu.Unlock()
		return
	}
	c := uint16(wp)
	var fechar bool
	var enviar string
	switch {
	case c == 27:
		p.entrada = false
		fechar = true
	case c == 13:
		enviar = strings.TrimSpace(string(p.buf))
		p.buf = nil
		p.entrada = false
		fechar = true
	case c == 8:
		if n := len(p.buf); n > 0 {
			p.buf = p.buf[:n-1]
		}
	case c == 22: // Ctrl+V
		p.mu.Unlock()
		t, _ := lerTexto()
		t = strings.Join(strings.Fields(t), " ")
		p.mu.Lock()
		p.buf = append(p.buf, []rune(t)...)
	case c >= 0xD800 && c < 0xDC00:
		p.alto = c
	case c >= 0xDC00 && c < 0xE000:
		if p.alto != 0 {
			p.buf = append(p.buf, utf16.Decode([]uint16{p.alto, c})...)
			p.alto = 0
		}
	case c >= 32:
		p.buf = append(p.buf, rune(c))
	}
	if len(p.buf) > phMaxTexto {
		p.buf = p.buf[:phMaxTexto]
	}
	p.mu.Unlock()
	if fechar {
		p.marcarDigitando(false)
	}
	if enviar != "" {
		p.enviar(host.Controle{Tipo: host.Digitado, Texto: enviar})
	}
	p.atualizar(hwnd)
}

func (p *phPainel) perdeuFoco(hwnd uintptr) {
	p.mu.Lock()
	era := p.entrada
	p.entrada = false
	p.mu.Unlock()
	if era {
		p.marcarDigitando(false)
		p.atualizar(hwnd)
	}
}

var phWndProcPainel = windows.NewCallback(func(hwnd, m, wp, lp uintptr) uintptr {
	if p := phPainelAtual.Load(); p != nil && p.hwnd.Load() == hwnd {
		switch uint32(m) {
		case phWmEraseBkgnd:
			return 1
		case phWmPaint:
			p.pintar(hwnd)
			return 0
		case phWmPainelAtualizar:
			p.atualizar(hwnd)
			return 0
		case phWmMouseActiv:
			if p.querAtivar() {
				return 1 // MA_ACTIVATE
			}
			return maNoActivate
		case phWmLButtonDownP:
			p.apertou(hwnd, lp)
			return 0
		case phWmMouseMovePn:
			p.moveuMouse(hwnd)
			return 0
		case phWmLButtonUp:
			p.soltou(hwnd, lp)
			return 0
		case phWmChar:
			p.caractere(hwnd, wp)
			return 0
		case phWmKillFocus:
			p.perdeuFoco(hwnd)
			return 0
		case phWmTimer:
			p.mu.Lock()
			vis := p.visivel
			p.mu.Unlock()
			if vis {
				procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoActivate|swpNoMove|swpNoSize)
			}
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
})
