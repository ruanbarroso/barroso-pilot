//go:build windows

package plataforma

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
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

	// WDA_EXCLUDEFROMCAPTURE: a janela aparece para o usuário, mas não nas
	// capturas de tela (Windows 10 2004+).
	phWdaExcluirCaptura = 0x11

	phTransparente = 1
	phRopSrcCopy   = 0x00CC0020

	// COLORREF (0x00BBGGRR) que nenhuma cor do Pilot usa.
	phCorChave = 0x00030201
)

var (
	procPostMessageW               = user32.NewProc("PostMessageW")
	procPostQuitMessage            = user32.NewProc("PostQuitMessage")
	procSetLayeredWindowAttributes = user32.NewProc("SetLayeredWindowAttributes")
	procSetWindowDisplayAffinity   = user32.NewProc("SetWindowDisplayAffinity")
	procFillRect                   = user32.NewProc("FillRect")
	procCreateSolidBrush           = gdi32.NewProc("CreateSolidBrush")
	procCreatePen                  = gdi32.NewProc("CreatePen")
	procMoveToEx                   = gdi32.NewProc("MoveToEx")
	procLineTo                     = gdi32.NewProc("LineTo")
	procEllipse                    = gdi32.NewProc("Ellipse")
	procRectangle                  = gdi32.NewProc("Rectangle")
	procPolygon                    = gdi32.NewProc("Polygon")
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
	o.mu.Lock()
	o.cursor.x, o.cursor.y, o.cursor.vis = x, y, vis
	o.mu.Unlock()
	o.acordar()
}

func (o *phOverlay) Marcar(m host.Marca) {
	o.mu.Lock()
	o.marcas = append(o.marcas, m)
	o.mu.Unlock()
	o.acordar()
}

func (o *phOverlay) Limpar() {
	o.mu.Lock()
	o.marcas = nil
	o.mu.Unlock()
	o.acordar()
}

func (o *phOverlay) Barra(e host.Estado, t string) {
	o.mu.Lock()
	o.estado, o.texto = e, t
	o.mu.Unlock()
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
	// Sem isso o cursor e a barra do Pilot entram na captura e fazem a tela
	// parecer "mudada" mesmo quando o clique não teve efeito. Em Windows
	// antigo falha e segue como antes.
	procSetWindowDisplayAffinity.Call(hwnd, phWdaExcluirCaptura)
	if err := o.criarSuperficie(hwnd); err != nil {
		procDestroyWindow.Call(hwnd)
		o.liberar()
		pronto <- err
		return
	}
	procSetTimer.Call(hwnd, phTimerID, 1000, 0)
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
	phCorMarca  = 0xFF2D55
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
	o.mu.Unlock()
	if !cur.vis && len(marcas) == 0 && estado == host.Ocioso {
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
	if estado != host.Ocioso {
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

func (d *phDesenho) marca(m host.Marca) {
	switch m.Tipo {
	case host.Circulo:
		r := max(m.X2, 6)
		d.com(phCorPreto, 8, -1, func() { procEllipse.Call(d.dc, uintptr(m.X1-r), uintptr(m.Y1-r), uintptr(m.X1+r), uintptr(m.Y1+r)) })
		d.com(phCorMarca, 4, -1, func() { procEllipse.Call(d.dc, uintptr(m.X1-r), uintptr(m.Y1-r), uintptr(m.X1+r), uintptr(m.Y1+r)) })
	case host.Caixa:
		x1, y1, x2, y2 := min(m.X1, m.X2), min(m.Y1, m.Y2), max(m.X1, m.X2), max(m.Y1, m.Y2)
		d.com(phCorPreto, 8, -1, func() { procRectangle.Call(d.dc, uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2)) })
		d.com(phCorMarca, 4, -1, func() { procRectangle.Call(d.dc, uintptr(x1), uintptr(y1), uintptr(x2), uintptr(y2)) })
	case host.Seta:
		ang := math.Atan2(float64(m.Y2-m.Y1), float64(m.X2-m.X1))
		corpo := func() {
			d.linha(m.X1, m.Y1, m.X2, m.Y2)
			for _, da := range []float64{2.6, -2.6} {
				d.linha(m.X2, m.Y2, m.X2+int(18*math.Cos(ang+da)), m.Y2+int(18*math.Sin(ang+da)))
			}
		}
		d.com(phCorPreto, 8, -1, corpo)
		d.com(phCorMarca, 4, -1, corpo)
	case host.Texto:
		d.etiqueta(m.X1, m.Y1, m.Texto, phCorMarca, phCorBranco)
	}
	if m.Texto != "" && m.Tipo != host.Texto {
		d.etiqueta(min(m.X1, m.X2)+4, min(m.Y1, m.Y2)-30, m.Texto, phCorMarca, phCorBranco)
	}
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

func (d *phDesenho) cursor(x, y int) {
	pts := [][2]int32{{0, 0}, {0, 24}, {6, 19}, {11, 30}, {16, 28}, {11, 17}, {19, 17}}
	var buf [7]point
	for i, p := range pts {
		buf[i] = point{int32(x) + p[0], int32(y) + p[1]}
	}
	d.com(phCorPreto, 3, int64(phCorCursor), func() { procPolygon.Call(d.dc, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))) })
	d.com(phCorCursor, 3, -1, func() { procEllipse.Call(d.dc, uintptr(x-18), uintptr(y-18), uintptr(x+18), uintptr(y+18)) })
}
