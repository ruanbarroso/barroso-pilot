//go:build darwin

package plataforma

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// entradaMac observa o usuário (teclado, cliques, roda e movimento do mouse)
// com um CGEventTap listen-only, numa goroutine presa a uma thread própria com
// o seu CFRunLoop. Eventos marcados com macEventTag foram injetados pelo
// próprio Pilot e são descartados.
//
// O tap é o que permite ao usuário interromper o agente. Por isso a saúde dele
// faz parte da segurança: se o sistema o desliga (timeout, entrada do usuário)
// um evento sintético "outra tecla" pausa o agente, e enquanto o tap estiver
// desligado ou a fila de eventos tiver transbordado, saudavel() devolve erro e
// o host recusa toda ação.
type entradaMac struct {
	escala float64
	ch     chan host.Evento

	id    uintptr
	tap   uintptr // só a thread do tap escreve; leitura via mu
	mu    sync.Mutex
	falha error // definitiva: transbordo de fila

	parar  atomic.Bool
	pronto chan error
	fim    chan struct{}
	ultMov atomic.Int64 // unix nano do último Moveu enviado
}

const (
	macEvLeftDown   = 1
	macEvRightDown  = 3
	macEvMoved      = 5
	macEvLeftDrag   = 6
	macEvRightDrag  = 7
	macEvKeyDown    = 10
	macEvScroll     = 22
	macEvOtherDown  = 25
	macEvOtherDrag  = 27
	macTapIntervalo = 250 * time.Millisecond
)

var (
	entradaIDs     atomic.Uintptr
	entradas       sync.Map // id -> *entradaMac
	entradaCBOnce  sync.Once
	entradaCB      uintptr
	hmTapEnabled   func(uintptr) bool
	modoPadraoOnce sync.Once
	modoPadrao     uintptr
)

func entradaCallback() uintptr {
	entradaCBOnce.Do(func() {
		entradaCB = purego.NewCallback(func(_ uintptr, tipo uintptr, ev uintptr, info uintptr) uintptr {
			v, ok := entradas.Load(info)
			if !ok {
				return ev
			}
			v.(*entradaMac).tratar(uint32(tipo), ev)
			return ev
		})
	})
	return entradaCB
}

func novaEntradaMac(escala float64) (*entradaMac, error) {
	if hmTapEnabled == nil {
		return nil, errors.New("CGEventTapIsEnabled indisponível: não dá para provar que a observação do usuário está ativa")
	}
	e := &entradaMac{escala: escala, ch: make(chan host.Evento, 256), pronto: make(chan error, 1), fim: make(chan struct{})}
	e.id = entradaIDs.Add(1)
	entradas.Store(e.id, e)
	go e.laco()
	select {
	case err := <-e.pronto:
		if err != nil {
			entradas.Delete(e.id)
			return nil, err
		}
	case <-time.After(5 * time.Second):
		e.parar.Store(true)
		entradas.Delete(e.id)
		return nil, errors.New("a observação do usuário não iniciou a tempo")
	}
	return e, nil
}

func (e *entradaMac) laco() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(e.fim)
	defer entradas.Delete(e.id)

	modoPadraoOnce.Do(func() { modoPadrao, _ = darwinGlobalPointer(coreFoundationPath, "kCFRunLoopDefaultMode") })
	// kCFAllocatorDefault vale NULL no macOS recente (NULL já significa o alocador
	// padrão no CoreFoundation), então só os modos do run loop precisam existir.
	if modoPadrao == 0 || cfRunLoopCommonModesForTeclado() == 0 {
		e.pronto <- errors.New("constantes do CoreFoundation indisponíveis")
		return
	}
	var mask uint64
	for _, t := range []uint{macEvLeftDown, macEvRightDown, macEvMoved, macEvLeftDrag, macEvRightDrag, macEvKeyDown, macEvScroll, macEvOtherDown, macEvOtherDrag} {
		mask |= 1 << t
	}
	tap := cgEventTapCreate(macTapSession, macTapHeadInsert, macTapListenOnly, mask, entradaCallback(), e.id)
	if tap == 0 {
		e.pronto <- errors.New("o macOS não deixou instalar o monitor de teclado e mouse (Monitoramento de Entrada); sem ele o usuário não consegue interromper o agente")
		return
	}
	loop := cfRunLoopGetCurrentKey()
	src := cfMachPortCreateRunSource(cfAllocatorDefaultForTeclado(), tap, 0)
	if loop == 0 || src == 0 {
		cfMachPortInvalidate(tap)
		cfReleaseRef(tap)
		e.pronto <- errors.New("não consegui ligar o monitor de entrada ao run loop")
		return
	}
	cfRunLoopAddSourceKey(loop, src, cfRunLoopCommonModesForTeclado())
	cgEventTapEnable(tap, true)
	e.mu.Lock()
	e.tap = tap
	e.mu.Unlock()
	if !hmTapEnabled(tap) {
		e.pronto <- errors.New("o monitor de entrada foi criado mas o macOS não o ativou")
		e.limpar(loop, src, tap)
		return
	}
	e.pronto <- nil
	for !e.parar.Load() {
		hmRunLoopRunInMode(modoPadrao, macTapIntervalo.Seconds(), false)
	}
	e.limpar(loop, src, tap)
}

func (e *entradaMac) limpar(loop, src, tap uintptr) {
	e.mu.Lock()
	e.tap = 0
	e.mu.Unlock()
	cfRunLoopRemoveSourceKey(loop, src, cfRunLoopCommonModesForTeclado())
	cfReleaseRef(src)
	cfMachPortInvalidate(tap)
	cfReleaseRef(tap)
}

// saudavel prova, a cada ação, que o tap existe, está ligado e não perdeu
// eventos do usuário. Tenta religar um tap que o sistema desligou, mas só
// aceita se voltar ligado.
func (e *entradaMac) saudavel() error {
	e.mu.Lock()
	falha, tap := e.falha, e.tap
	e.mu.Unlock()
	if falha != nil {
		return falha
	}
	if tap == 0 || e.parar.Load() {
		return errors.New("a observação do usuário está encerrada")
	}
	if !hmTapEnabled(tap) {
		cgEventTapEnable(tap, true)
		if !hmTapEnabled(tap) {
			return errors.New("o macOS desligou o monitor de entrada do usuário; o Pilot não age sem ele")
		}
	}
	return nil
}

func (e *entradaMac) enviar(ev host.Evento) {
	select {
	case e.ch <- ev:
	default:
		if ev.Tipo == host.Moveu {
			return // movimento perdido é inofensivo; o agente também vigia o ponteiro
		}
		e.mu.Lock()
		if e.falha == nil {
			e.falha = fmt.Errorf("a fila de eventos do usuário transbordou; o Pilot parou de agir por segurança")
		}
		e.mu.Unlock()
	}
}

// tratar roda no callback do tap: precisa ser rápido e não pode bloquear.
func (e *entradaMac) tratar(tipo uint32, ev uintptr) {
	if tipo == macTapDisabledTime || tipo == macTapDisabledUser {
		// Pode ter passado entrada do usuário sem ser vista: pausa o agente.
		e.enviar(host.Evento{Tipo: host.TeclaDesceu, Tecla: "outra"})
		e.mu.Lock()
		tap := e.tap
		e.mu.Unlock()
		if tap != 0 {
			cgEventTapEnable(tap, true)
		}
		return
	}
	if ev == 0 || cgEventGetInt(ev, macUserDataField) == macEventTag {
		return
	}
	p := hmEventLocation(ev)
	x, y := macParaPixels(p.X, e.escala), macParaPixels(p.Y, e.escala)
	switch tipo {
	case macEvKeyDown:
		e.enviar(host.Evento{Tipo: host.TeclaDesceu, Tecla: macNomeTecla(cgEventGetInt(ev, macKeyCodeField)), X: x, Y: y})
	case macEvLeftDown, macEvRightDown, macEvOtherDown:
		e.enviar(host.Evento{Tipo: host.BotaoDesceu, X: x, Y: y})
	case macEvScroll:
		e.enviar(host.Evento{Tipo: host.Rolou, X: x, Y: y})
	case macEvMoved, macEvLeftDrag, macEvRightDrag, macEvOtherDrag:
		agora := time.Now().UnixNano()
		if agora-e.ultMov.Load() < int64(40*time.Millisecond) {
			return
		}
		e.ultMov.Store(agora)
		e.enviar(host.Evento{Tipo: host.Moveu, X: x, Y: y})
	}
}

func (e *entradaMac) Fechar() {
	e.parar.Store(true)
	select {
	case <-e.fim:
	case <-time.After(2 * time.Second):
	}
}
