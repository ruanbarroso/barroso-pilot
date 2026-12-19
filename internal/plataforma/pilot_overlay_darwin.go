//go:build darwin

package plataforma

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// overlayMac desenha o cursor do Pilot, marcas e a barra de controle numa
// NSWindow transparente, sem borda, que ignora o mouse e nunca vira janela
// principal (nada de foco roubado). O desenho usa CALayers; toda chamada ao
// AppKit roda na thread principal (ver noPrincipal), e as chamadas do
// contrato host.Overlay só guardam o estado e agendam um redesenho.
type overlayMac struct {
	escala float64 // pixels por ponto
	wPt    float64 // largura da tela em pontos
	hPt    float64 // altura da tela em pontos
	retina float64 // fator de escala do backing da tela

	mu      sync.Mutex
	fechado bool
	cursor  struct {
		x, y int
		vis  bool
	}
	marcas []host.Marca
	estado host.Estado
	texto  string
	pend   atomic.Bool

	janela objc.ID // só na thread principal
}

const macMaxMarcas = 64

var (
	overlayInitOnce sync.Once
	overlayInitErr  error

	hoPathCreate func() uintptr
	hoPathMove   func(uintptr, uintptr, float64, float64)
	hoPathLine   func(uintptr, uintptr, float64, float64)
)

func initOverlayMac() error {
	overlayInitOnce.Do(func() {
		if overlayInitErr = loadDarwinFrameworks(appKitPath, quartzCorePath); overlayInitErr != nil {
			return
		}
		for _, e := range []struct {
			name string
			fn   any
		}{
			{"CGPathCreateMutable", &hoPathCreate},
			{"CGPathMoveToPoint", &hoPathMove},
			{"CGPathAddLineToPoint", &hoPathLine},
		} {
			if overlayInitErr = registerDarwinSymbol(coreGraphicsPath, e.name, e.fn); overlayInitErr != nil {
				return
			}
		}
	})
	return overlayInitErr
}

func novoOverlayMac(escala float64) (*overlayMac, error) {
	if err := initOverlayMac(); err != nil {
		return nil, err
	}
	o := &overlayMac{escala: escala}
	var err error
	if e := noPrincipal(func() { err = o.criarJanela() }, 4*time.Second); e != nil {
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	return o, nil
}

// criarJanela roda na thread principal.
func (o *overlayMac) criarJanela() error {
	screens := objc.ID(objc.GetClass("NSScreen")).Send(objc.RegisterName("screens"))
	if objc.Send[uint64](screens, objc.RegisterName("count")) == 0 {
		return errors.New("o macOS não informou nenhuma tela ativa")
	}
	// Accessory: sem ícone no Dock e sem roubar o foco do app em uso.
	objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication")).Send(objc.RegisterName("setActivationPolicy:"), int64(macPolicyAccessory))
	// A tela principal é a primeira (origem 0,0), a mesma do CGMainDisplayID.
	screen := screens.Send(objc.RegisterName("objectAtIndex:"), uint64(0))
	frame := objc.Send[macRect](screen, objc.RegisterName("frame"))
	if frame.Size.Width <= 0 || frame.Size.Height <= 0 {
		return errors.New("a tela principal não tem dimensões utilizáveis")
	}
	o.wPt, o.hPt = frame.Size.Width, frame.Size.Height
	o.retina = objc.Send[float64](screen, objc.RegisterName("backingScaleFactor"))
	if o.retina < 1 {
		o.retina = 1
	}
	w := objc.ID(objc.GetClass("NSWindow")).Send(objc.RegisterName("alloc"))
	w = w.Send(objc.RegisterName("initWithContentRect:styleMask:backing:defer:"), frame, uint64(0), uint64(macBackingBuffered), false)
	if w == 0 {
		return errors.New("NSWindow initWithContentRect falhou")
	}
	w.Send(objc.RegisterName("setReleasedWhenClosed:"), false)
	w.Send(objc.RegisterName("setOpaque:"), false)
	w.Send(objc.RegisterName("setBackgroundColor:"), objc.ID(objc.GetClass("NSColor")).Send(objc.RegisterName("clearColor")))
	w.Send(objc.RegisterName("setHasShadow:"), false)
	w.Send(objc.RegisterName("setIgnoresMouseEvents:"), true)
	w.Send(objc.RegisterName("setLevel:"), int64(macWindowLevelStatus))
	w.Send(objc.RegisterName("setCollectionBehavior:"), uint64(macWindowBehavior))
	cv := w.Send(objc.RegisterName("contentView"))
	cv.Send(objc.RegisterName("setWantsLayer:"), true)
	o.janela = w
	w.Send(objc.RegisterName("orderFrontRegardless"))
	return nil
}

func (o *overlayMac) Fechar() {
	o.mu.Lock()
	if o.fechado {
		o.mu.Unlock()
		return
	}
	o.fechado = true
	o.mu.Unlock()
	_ = noPrincipal(func() {
		if o.janela != 0 {
			o.janela.Send(objc.RegisterName("orderOut:"), objc.ID(0))
			o.janela.Send(objc.RegisterName("close"))
			o.janela.Send(objc.RegisterName("release"))
			o.janela = 0
		}
	}, 2*time.Second)
}

func (o *overlayMac) agendar() {
	if !o.pend.CompareAndSwap(false, true) {
		return
	}
	if _, err := agendarPrincipal(func() {
		o.pend.Store(false)
		o.desenhar()
	}); err != nil {
		o.pend.Store(false)
	}
}

func (o *overlayMac) Cursor(x, y int, vis bool) {
	o.mu.Lock()
	o.cursor.x, o.cursor.y, o.cursor.vis = x, y, vis
	o.mu.Unlock()
	o.agendar()
}

func (o *overlayMac) Marcar(m host.Marca) {
	o.mu.Lock()
	if len(o.marcas) >= macMaxMarcas {
		o.marcas = o.marcas[1:]
	}
	o.marcas = append(o.marcas, m)
	o.mu.Unlock()
	o.agendar()
}

func (o *overlayMac) Limpar() {
	o.mu.Lock()
	o.marcas = nil
	o.mu.Unlock()
	o.agendar()
}

func (o *overlayMac) Barra(e host.Estado, t string) {
	o.mu.Lock()
	o.estado, o.texto = e, t
	o.mu.Unlock()
	o.agendar()
}

// ------------------------------------------------------------------ desenho
// Tudo abaixo roda na thread principal.

func (o *overlayMac) cor(r, g, b, a float64) objc.ID {
	c := objc.ID(objc.GetClass("NSColor")).Send(objc.RegisterName("colorWithSRGBRed:green:blue:alpha:"), r/255, g/255, b/255, a)
	return c.Send(objc.RegisterName("CGColor"))
}

// ponto converte pixels (origem no topo) em pontos Cocoa (origem embaixo).
func (o *overlayMac) ponto(x, y int) (float64, float64) {
	return float64(x) / o.escala, o.hPt - float64(y)/o.escala
}

func (o *overlayMac) camada(classe string, f macRect) objc.ID {
	l := objc.ID(objc.GetClass(classe)).Send(objc.RegisterName("layer"))
	l.Send(objc.RegisterName("setFrame:"), f)
	return l
}

func (o *overlayMac) desenhar() {
	o.mu.Lock()
	fechado := o.fechado
	cursor, marcas, estado, texto := o.cursor, append([]host.Marca(nil), o.marcas...), o.estado, o.texto
	o.mu.Unlock()
	if fechado || o.janela == 0 {
		return
	}
	raiz := o.janela.Send(objc.RegisterName("contentView")).Send(objc.RegisterName("layer"))
	if raiz == 0 {
		return
	}
	raiz.Send(objc.RegisterName("setSublayers:"), objc.ID(0))
	add := func(l objc.ID) {
		if l != 0 {
			raiz.Send(objc.RegisterName("addSublayer:"), l)
		}
	}
	vermelho := o.cor(255, 59, 48, 0.95)
	for _, m := range marcas {
		switch m.Tipo {
		case host.Circulo:
			cx, cy := o.ponto(m.X1, m.Y1)
			r := math.Max(float64(m.X2)/o.escala, 4)
			l := o.camada("CALayer", macRect{macPoint{cx - r, cy - r}, macSize{2 * r, 2 * r}})
			l.Send(objc.RegisterName("setCornerRadius:"), r)
			l.Send(objc.RegisterName("setBorderWidth:"), 3.0)
			l.Send(objc.RegisterName("setBorderColor:"), vermelho)
			add(l)
		case host.Caixa:
			x1, y1 := o.ponto(m.X1, m.Y1)
			x2, y2 := o.ponto(m.X2, m.Y2)
			l := o.camada("CALayer", macRect{macPoint{math.Min(x1, x2), math.Min(y1, y2)}, macSize{math.Abs(x2 - x1), math.Abs(y2 - y1)}})
			l.Send(objc.RegisterName("setBorderWidth:"), 3.0)
			l.Send(objc.RegisterName("setBorderColor:"), vermelho)
			add(l)
		case host.Seta:
			add(o.seta(m, vermelho))
		case host.Texto:
			x, y := o.ponto(m.X1, m.Y1)
			add(o.legenda(macTruncar(m.Texto, 80), x, y, o.cor(255, 255, 255, 1), o.cor(0, 0, 0, 0.78), 14))
		}
	}
	if cursor.vis {
		cx, cy := o.ponto(cursor.x, cursor.y)
		const r = 11.0
		l := o.camada("CALayer", macRect{macPoint{cx - r, cy - r}, macSize{2 * r, 2 * r}})
		l.Send(objc.RegisterName("setCornerRadius:"), r)
		l.Send(objc.RegisterName("setBorderWidth:"), 3.0)
		l.Send(objc.RegisterName("setBorderColor:"), o.cor(255, 149, 0, 1))
		l.Send(objc.RegisterName("setBackgroundColor:"), o.cor(255, 149, 0, 0.30))
		add(l)
	}
	if estado != host.Ocioso || texto != "" {
		add(o.barra(estado, texto))
	}
}

func (o *overlayMac) seta(m host.Marca, cor objc.ID) objc.ID {
	x1, y1 := o.ponto(m.X1, m.Y1)
	x2, y2 := o.ponto(m.X2, m.Y2)
	path := hoPathCreate()
	if path == 0 {
		return 0
	}
	defer cfReleaseRef(path)
	hoPathMove(path, 0, x1, y1)
	hoPathLine(path, 0, x2, y2)
	for _, p := range macPontasSeta(x1, y1, x2, y2, 16) {
		hoPathMove(path, 0, x2, y2)
		hoPathLine(path, 0, p[0], p[1])
	}
	l := o.camada("CAShapeLayer", macRect{macPoint{0, 0}, macSize{o.wPt, o.hPt}})
	l.Send(objc.RegisterName("setPath:"), objc.ID(path))
	l.Send(objc.RegisterName("setStrokeColor:"), cor)
	l.Send(objc.RegisterName("setFillColor:"), objc.ID(0))
	l.Send(objc.RegisterName("setLineWidth:"), 3.0)
	return l
}

// legenda desenha texto num retângulo com fundo, canto superior esquerdo em (x,y).
func (o *overlayMac) legenda(t string, x, y float64, fg, bg objc.ID, corpo float64) objc.ID {
	if t == "" {
		return 0
	}
	larg := macLarguraTexto(t, corpo) + 16
	alt := corpo + 12
	l := o.camada("CATextLayer", macRect{macPoint{x, y - alt}, macSize{larg, alt}})
	l.Send(objc.RegisterName("setString:"), nsString(t))
	l.Send(objc.RegisterName("setFontSize:"), corpo)
	l.Send(objc.RegisterName("setForegroundColor:"), fg)
	l.Send(objc.RegisterName("setBackgroundColor:"), bg)
	l.Send(objc.RegisterName("setCornerRadius:"), 6.0)
	l.Send(objc.RegisterName("setContentsScale:"), o.retina)
	l.Send(objc.RegisterName("setAlignmentMode:"), nsString("center"))
	return l
}

func (o *overlayMac) barra(e host.Estado, t string) objc.ID {
	r, g, b := macCorEstado(int(e))
	fg := o.cor(255, 255, 255, 1)
	if macTextoEscuro(r, g, b) {
		fg = o.cor(0, 0, 0, 1)
	}
	maxCh := int(math.Max((o.wPt-60)/(14*0.58), 10))
	t = macTruncar(t, maxCh)
	if t == "" {
		t = "Barroso Pilot"
	}
	l := o.legenda(t, o.wPt/2-(macLarguraTexto(t, 14)+16)/2, o.hPt-34, fg, o.cor(r, g, b, 0.92), 14)
	return l
}
