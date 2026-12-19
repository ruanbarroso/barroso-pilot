//go:build darwin

package plataforma

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// O AppKit só aceita janelas e desenho na thread principal, e essa thread só
// atende a fila principal enquanto o NSApplication roda. Este arquivo tem o
// que o Pilot precisa para isso:
//   - noPrincipal executa uma função na thread principal e espera (com
//     tempo-limite), ou desiste sem executá-la se o loop principal não rodar;
//   - RodarPrincipal mantém o NSApplication rodando na thread principal
//     enquanto o resto do Pilot executa em outra goroutine (modo --pilot).
//     No modo de atalho quem roda o NSApplication é Teclado.Rodar.

const (
	macEstPendente  = 0
	macEstExecutada = 1
	macEstCancelada = 2
)

type tarefaPrincipal struct {
	f      func()
	estado atomic.Int32
	feito  chan struct{}
}

var (
	tarefasPrincipal  sync.Map // id -> *tarefaPrincipal; o C só vê o inteiro
	tarefaPrincipalID atomic.Uintptr
	tarefaCBOnce      sync.Once
	tarefaCB          uintptr
)

func callbackTarefaPrincipal() uintptr {
	tarefaCBOnce.Do(func() {
		tarefaCB = purego.NewCallback(func(id uintptr) {
			v, ok := tarefasPrincipal.LoadAndDelete(id)
			if !ok {
				return
			}
			t := v.(*tarefaPrincipal)
			if !t.estado.CompareAndSwap(macEstPendente, macEstExecutada) {
				return // quem esperava já desistiu
			}
			comPool(t.f)
			close(t.feito)
		})
	})
	return tarefaCB
}

// agendarPrincipal enfileira f na fila principal sem esperar.
func agendarPrincipal(f func()) (*tarefaPrincipal, error) {
	if err := initTecladoRuntime(); err != nil {
		return nil, err
	}
	t := &tarefaPrincipal{f: f, feito: make(chan struct{})}
	id := tarefaPrincipalID.Add(1)
	tarefasPrincipal.Store(id, t)
	dispatchAsyncF(mainQueue, id, callbackTarefaPrincipal())
	return t, nil
}

// noPrincipal roda f na thread principal e espera até teto. Se a thread
// principal não atender a fila (NSApplication parado), f NÃO roda e volta erro.
func noPrincipal(f func(), teto time.Duration) error {
	if isDarwinMainThread() {
		return errors.New("operação do AppKit pedida da própria thread principal; o Pilot roda em outra goroutine")
	}
	t, err := agendarPrincipal(f)
	if err != nil {
		return err
	}
	select {
	case <-t.feito:
		return nil
	case <-time.After(teto):
		if t.estado.CompareAndSwap(macEstPendente, macEstCancelada) {
			return errors.New("a thread principal do app não está rodando o loop do AppKit (o Pilot precisa ser aberto como app ou com --pilot)")
		}
		<-t.feito // começou a rodar no último instante: espera terminar
		return nil
	}
}

// RodarPrincipal executa f numa goroutine enquanto a thread principal roda o
// NSApplication, e devolve o código de f. Sem sessão gráfica (SSH, serviço) o
// AppKit abortaria o processo, então nesse caso f roda direto e NovoHost
// recusa com a mensagem do motivo.
func RodarPrincipal(f func() int) int {
	if !isDarwinMainThread() || initHostMac() != nil || sessaoGraficaMac() != nil {
		return f()
	}
	cod := make(chan int, 1)
	rodando := make(chan struct{})
	go func() {
		// Só começa quando o NSApplication está rodando: o overlay depende dele.
		<-rodando
		cod <- f()
		_, _ = agendarPrincipal(pararAppPrincipal)
	}()
	comPool(func() {
		app := objcIDSharedApplication()
		app.Send(objc.RegisterName("setActivationPolicy:"), int64(macPolicyAccessory))
		if t, err := agendarPrincipal(func() { close(rodando) }); err != nil || t == nil {
			close(rodando)
		}
		app.Send(objc.RegisterName("run"))
	})
	return <-cod
}

// pararAppPrincipal roda na thread principal, dentro do run loop.
func pararAppPrincipal() {
	app := objcIDSharedApplication()
	app.Send(objc.RegisterName("stop:"), objc.ID(0))
	// stop: só vale depois do próximo evento; um evento vazio acorda o run.
	ev := objc.ID(objc.GetClass("NSEvent")).Send(
		objc.RegisterName("otherEventWithType:location:modifierFlags:timestamp:windowNumber:context:subtype:data1:data2:"),
		uint64(15), macPoint{}, uint64(0), float64(0), int64(0), objc.ID(0), int16(0), int64(0), int64(0))
	if ev != 0 {
		app.Send(objc.RegisterName("postEvent:atStart:"), ev, true)
	}
}
