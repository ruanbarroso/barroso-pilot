//go:build windows || darwin || linux

package main

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/config"
	"github.com/ruanbarroso/barroso-pilot/internal/plataforma"
)

const janelaToqueDuplo = 400 * time.Millisecond

// atalhoPilot abre e fecha a sessão do copiloto com dois toques rápidos em
// Ctrl+Alt (esquerdos), sem outra tecla no meio.
type atalhoPilot struct {
	log  io.Writer
	modo string

	mu       sync.Mutex
	desde    time.Time // quando o atalho foi apertado
	ultimo   time.Time // soltura do último toque curto
	sujo     bool
	apertado bool
	cancela  context.CancelFunc
	fim      chan struct{}
}

func (a *atalhoPilot) Pressionou() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.apertado, a.sujo, a.desde = true, false, time.Now()
}

func (a *atalhoPilot) OutraTecla() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sujo = true
	a.ultimo = time.Time{}
}

func (a *atalhoPilot) Soltou() {
	a.mu.Lock()
	defer a.mu.Unlock()
	agora := time.Now()
	if !a.apertado {
		return
	}
	a.apertado = false
	if a.sujo || agora.Sub(a.desde) > 250*time.Millisecond {
		a.ultimo = time.Time{}
		return
	}
	if !a.ultimo.IsZero() && agora.Sub(a.ultimo) <= janelaToqueDuplo {
		a.ultimo = time.Time{}
		a.alternar()
		return
	}
	a.ultimo = agora
}

// alternar abre a sessão se não há uma, ou fecha a que está aberta. Chamado com mu preso.
func (a *atalhoPilot) alternar() {
	if a.cancela != nil {
		a.cancela()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	fim := make(chan struct{})
	a.cancela, a.fim = cancel, fim
	fmt.Fprintf(a.log, "%s pilot: sessão aberta pelo atalho (modo %s)\n", time.Now().Format("15:04:05.000"), a.modo)
	go func() {
		rodarPilotCtx(ctx, a.log, a.modo, "", "", 0)
		cancel()
		a.mu.Lock()
		a.cancela = nil
		a.mu.Unlock()
		close(fim)
		fmt.Fprintf(a.log, "%s pilot: sessão encerrada\n", time.Now().Format("15:04:05.000"))
	}()
}

// rodarComAtalho escuta o atalho global até Parar; é o modo normal do app.
func rodarComAtalho(log io.Writer, pref config.Preferencias, versao string) int {
	modo := pref.Modo
	if modo == "" {
		modo = "dirige"
	}
	a := &atalhoPilot{log: log, modo: modo}
	t := &plataforma.Teclado{Pressionou: a.Pressionou, Soltou: a.Soltou, OutraTecla: a.OutraTecla}
	fmt.Fprintf(log, "barroso-pilot %s: dois toques em Ctrl+Alt (esquerdos) abrem e fecham o copiloto (modo %s)\n", versao, modo)
	if err := t.Rodar(); err != nil {
		mostrarErro(log, "Não foi possível iniciar o atalho global de teclado", err)
		return 1
	}
	return 0
}
