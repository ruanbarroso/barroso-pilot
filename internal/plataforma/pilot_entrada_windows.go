//go:build windows

package plataforma

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// Observação do usuário: WH_KEYBOARD_LL e WH_MOUSE_LL numa thread própria.
//
// O que o Pilot injeta leva phMarca em dwExtraInfo e é descartado. Entrada
// injetada por OUTRO programa (outra automação, controle remoto, ditado) não
// leva a marca e conta como "usuário": o agente pausa, que é o lado seguro.
//
// O Windows remove em silêncio um hook de baixo nível cujo callback demora
// demais. Para não agir às cegas, uma goroutine compara o instante da última
// entrada do sistema (GetLastInputInfo, que inclui a injetada) com o instante
// do último evento que o hook viu. Se o sistema registrou entrada que o hook
// não viu, o observador é dado como morto: o host recusa agir, avisa o agente
// com um evento de botão (que pausa a ação em curso) e reinstala o hook.

// phMarca vai em dwExtraInfo de cada evento injetado. O hook de mouse do
// Windows entrega só os 32 bits baixos desse campo (medido no Windows 11
// build 26300), então a marca e a comparação usam 32 bits: pid xor constante.
var phMarca = uintptr(windows.GetCurrentProcessId() ^ 0x42504C54)

const (
	phWhMouseLL = 14

	phWmMouseMove   = 0x0200
	phWmLButtonDown = 0x0201
	phWmRButtonDown = 0x0204
	phWmMButtonDown = 0x0207
	phWmMouseWheel  = 0x020A
	phWmXButtonDown = 0x020B
	phWmMouseHWheel = 0x020E

	phLlmhfInjected = 0x01

	phVkEscape = 0x1B
	phVkReturn = 0x0D

	phToleranciaHook = 500 * time.Millisecond
)

type phMouseLL struct {
	Pt          point
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

var (
	procGetLastInputInfo = user32.NewProc("GetLastInputInfo")

	phCb struct {
		once   sync.Once
		kb, ms uintptr
	}
	phEntradaAtual atomic.Pointer[phEntrada]
)

type phLastInputInfo struct {
	Size uint32
	Time uint32
}

// phUltimaEntrada devolve o tick (ms) da última entrada registrada na sessão.
func phUltimaEntrada() (uint32, error) {
	li := phLastInputInfo{Size: uint32(unsafe.Sizeof(phLastInputInfo{}))}
	if r, _, err := procGetLastInputInfo.Call(uintptr(unsafe.Pointer(&li))); r == 0 {
		return 0, fmt.Errorf("GetLastInputInfo: %w", win32Error(err))
	}
	return li.Time, nil
}

// phAtrasado diz se o sistema viu entrada bem depois do último evento do hook.
// Aritmética em int32 para sobreviver à volta do contador de 32 bits.
func phAtrasado(sistema, hook uint32) bool {
	return time.Duration(int32(sistema-hook))*time.Millisecond > phToleranciaHook
}

// phNosso diz se o evento foi injetado por este processo.
func phNosso(injetado bool, extra uintptr) bool {
	return injetado && uint32(extra) == uint32(phMarca)
}

func phNomeTecla(vk uint32) string {
	switch vk {
	case phVkEscape:
		return "escape"
	case phVkReturn:
		return "enter"
	}
	return "outra"
}

func phHookTeclado(nCode int, wParam uintptr, k *kbdllhookstruct) uintptr {
	if nCode >= 0 && k != nil {
		if e := phEntradaAtual.Load(); e != nil {
			e.tecla(wParam, k)
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(k)))
	return r
}

func phHookMouse(nCode int, wParam uintptr, m *phMouseLL) uintptr {
	if nCode >= 0 && m != nil {
		if e := phEntradaAtual.Load(); e != nil {
			if e.mouse(wParam, m) {
				// Clique no X dos desenhos do Pilot: não chega ao aplicativo.
				return 1
			}
		}
	}
	r, _, _ := procCallNextHookEx.Call(0, uintptr(nCode), wParam, uintptr(unsafe.Pointer(m)))
	return r
}

type phEntrada struct {
	ch chan host.Evento

	ultimo   atomic.Uint32 // tick do último evento que o hook viu
	usuario  atomic.Uint64 // eventos de tecla, botão e roda que não são nossos
	px, py   atomic.Int32
	vivo     atomic.Bool
	perdidos atomic.Uint64

	// digitando é verdadeiro enquanto o campo de texto do painel está aberto:
	// as teclas são do campo e não contam como o usuário assumindo o controle.
	digitando atomic.Bool

	mu  sync.Mutex // instalar/soltar
	tid atomic.Uint32
	fim chan struct{}

	parar chan struct{}
	wg    sync.WaitGroup
	uma   sync.Once
}

func phNovaEntrada() (*phEntrada, error) {
	phCb.once.Do(func() {
		phCb.kb = windows.NewCallback(phHookTeclado)
		phCb.ms = windows.NewCallback(phHookMouse)
	})
	e := &phEntrada{ch: make(chan host.Evento, 256), parar: make(chan struct{})}
	if !phEntradaAtual.CompareAndSwap(nil, e) {
		return nil, errors.New("já existe um host do Pilot aberto neste processo")
	}
	if err := e.instalar(); err != nil {
		phEntradaAtual.CompareAndSwap(e, nil)
		return nil, err
	}
	e.wg.Add(1)
	go e.vigiar()
	return e, nil
}

func (e *phEntrada) emitir(ev host.Evento) {
	select {
	case e.ch <- ev:
	default:
		// Fila cheia (o agente parou de ler): perder movimento é inofensivo,
		// perder tecla não, então só conto. O agente lê em laço apertado.
		e.perdidos.Add(1)
	}
}

func (e *phEntrada) tecla(w uintptr, k *kbdllhookstruct) {
	e.ultimo.Store(k.Time)
	if phNosso(k.Flags&llkhfInjected != 0, k.DwExtraInfo) {
		return
	}
	if w != wmKeyDown && w != wmSysKeyDown {
		return
	}
	e.usuario.Add(1)
	if e.digitando.Load() {
		return
	}
	e.emitir(host.Evento{Tipo: host.TeclaDesceu, Tecla: phNomeTecla(k.VkCode), X: int(e.px.Load()), Y: int(e.py.Load())})
}

// mouse trata um evento do hook. Devolve true quando o evento deve ser
// engolido: é o clique no X que dispensa os desenhos do Pilot.
func (e *phEntrada) mouse(w uintptr, m *phMouseLL) bool {
	e.ultimo.Store(m.Time)
	e.px.Store(m.Pt.X)
	e.py.Store(m.Pt.Y)
	if phNosso(m.Flags&phLlmhfInjected != 0, m.DwExtraInfo) {
		return false
	}
	if o := phOverlayAtual.Load(); o != nil && (w == phWmMouseMove || w == phWmLButtonDown || w == phWmLButtonUp) {
		if o.mouse(int(m.Pt.X), int(m.Pt.Y), w == phWmLButtonDown, w == phWmLButtonUp) {
			return true
		}
	}
	ev := host.Evento{X: int(m.Pt.X), Y: int(m.Pt.Y)}
	noPainel := false
	if p := phPainelAtual.Load(); p != nil {
		noPainel = p.contem(m.Pt.X, m.Pt.Y)
	}
	switch w {
	case phWmMouseMove:
		ev.Tipo = host.Moveu
	case phWmLButtonDown, phWmRButtonDown, phWmMButtonDown, phWmXButtonDown:
		e.usuario.Add(1)
		if noPainel {
			// Clique nos controles do próprio Pilot (Stop, mudo, arrastar):
			// não é o usuário assumindo o mouse do aplicativo.
			return false
		}
		ev.Tipo = host.BotaoDesceu
	case phWmMouseWheel, phWmMouseHWheel:
		ev.Tipo = host.Rolou
		e.usuario.Add(1)
	default:
		return false
	}
	e.emitir(ev)
	return false
}

// thread roda o laço de mensagens que mantém os hooks.
func (e *phEntrada) thread(pronto chan<- error, fim chan<- struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(fim)
	var m msg
	procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, pmNoRemove) // cria a fila antes de publicar o tid
	tid, _, _ := procGetCurrentThreadId.Call()
	e.tid.Store(uint32(tid))
	defer e.tid.Store(0)
	kb, _, err := procSetWindowsHookExW.Call(whKeyboardLL, phCb.kb, 0, 0)
	if kb == 0 {
		pronto <- fmt.Errorf("hook de teclado: %w", win32Error(err))
		return
	}
	ms, _, err := procSetWindowsHookExW.Call(phWhMouseLL, phCb.ms, 0, 0)
	if ms == 0 {
		procUnhookWindowsHookEx.Call(kb)
		pronto <- fmt.Errorf("hook de mouse: %w", win32Error(err))
		return
	}
	pronto <- nil
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
	}
	procUnhookWindowsHookEx.Call(ms)
	procUnhookWindowsHookEx.Call(kb)
}

func (e *phEntrada) instalar() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	pronto, fim := make(chan error, 1), make(chan struct{})
	go e.thread(pronto, fim)
	if err := <-pronto; err != nil {
		<-fim
		return err
	}
	e.fim = fim
	base, err := phUltimaEntrada()
	if err != nil {
		e.soltarLocked()
		return err
	}
	e.ultimo.Store(base)
	e.vivo.Store(true)
	return nil
}

func (e *phEntrada) soltarLocked() {
	e.vivo.Store(false)
	if e.fim == nil {
		return
	}
	if tid := e.tid.Load(); tid != 0 {
		procPostThreadMessageW.Call(uintptr(tid), wmQuit, 0, 0)
	}
	select {
	case <-e.fim:
	case <-time.After(2 * time.Second):
	}
	e.fim = nil
}

// checar é chamado antes de cada ação: só age com o observador comprovadamente
// recebendo a entrada do sistema.
func (e *phEntrada) checar() error {
	if !e.vivo.Load() {
		return errors.New("o observador de teclado e mouse não está ativo; o Pilot não age sem ele")
	}
	sis, err := phUltimaEntrada()
	if err != nil {
		return err
	}
	if phAtrasado(sis, e.ultimo.Load()) {
		e.morreu()
		return errors.New("o Windows parou de entregar a entrada ao observador (hook removido); o Pilot não age sem ele")
	}
	return nil
}

// morreu registra a perda do observador e avisa o agente como se o usuário
// tivesse mexido: a ação em curso é pausada.
func (e *phEntrada) morreu() {
	if e.vivo.CompareAndSwap(true, false) {
		e.usuario.Add(1)
		e.emitir(host.Evento{Tipo: host.BotaoDesceu, X: int(e.px.Load()), Y: int(e.py.Load())})
	}
}

func (e *phEntrada) vigiar() {
	defer e.wg.Done()
	t := time.NewTicker(150 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-e.parar:
			return
		case <-t.C:
		}
		if e.vivo.Load() {
			e.checar()
			continue
		}
		e.mu.Lock()
		e.soltarLocked()
		e.mu.Unlock()
		e.instalar()
	}
}

func (e *phEntrada) Fechar() {
	e.uma.Do(func() {
		close(e.parar)
		e.wg.Wait()
		e.mu.Lock()
		e.soltarLocked()
		e.mu.Unlock()
		phEntradaAtual.CompareAndSwap(e, nil)
	})
}
