//go:build windows || darwin || linux

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/atualizacao"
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
	trocando bool // atualização em andamento: não abre sessão nova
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

// Alternar é o atalho Ctrl+Shift+Space (o mesmo no Windows e no macOS).
func (a *atalhoPilot) Alternar() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.alternar()
}

// alternar abre a sessão se não há uma, ou fecha a que está aberta. Chamado com mu preso.
func (a *atalhoPilot) alternar() {
	if a.cancela != nil {
		a.cancela()
		return
	}
	if a.trocando {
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

// ocioso diz se não há sessão aberta nem troca de versão em curso.
func (a *atalhoPilot) ocioso() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cancela == nil && !a.trocando
}

// pedirTroca espera o Pilot ficar sem sessão, roda f (que prepara o auxiliar
// de atualização) e, se deu certo, encerra o app para a versão nova assumir.
// Enquanto f roda, o atalho não abre sessão nova.
func (a *atalhoPilot) pedirTroca(f func() bool, parar func()) {
	go func() {
		for {
			a.mu.Lock()
			if a.cancela == nil && !a.trocando {
				a.trocando = true
				a.mu.Unlock()
				break
			}
			a.mu.Unlock()
			time.Sleep(2 * time.Second)
		}
		if f() {
			parar()
			return
		}
		a.mu.Lock()
		a.trocando = false
		a.mu.Unlock()
	}()
}

// rodarComAtalho escuta o atalho global até Parar; é o modo normal do app.
// Depois que o gancho de teclado está de pé, checa atualizações sozinho.
func rodarComAtalho(log io.Writer, pref config.Preferencias, versao, readyPath string) int {
	modo := pref.Modo
	if modo == "" {
		modo = "dirige"
	}
	a := &atalhoPilot{log: log, modo: modo}
	t := &plataforma.Teclado{Pressionou: a.Pressionou, Soltou: a.Soltou, OutraTecla: a.OutraTecla, OnPilot: a.Alternar}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.OnReady = func() {
		if readyPath != "" {
			_ = os.WriteFile(readyPath, []byte("ready"), 0o600)
		} else {
			// Cópia iniciada pelo auxiliar guarda o backup até a próxima partida normal.
			atualizacao.LimparBackupsAoIniciar()
		}
		go atualizacao.Rodar(ctx, atualizacao.Deps{
			Versao:     versao,
			Home:       config.Home(),
			Log:        log,
			Ocioso:     a.ocioso,
			PedirTroca: func(f func() bool) { a.pedirTroca(f, t.Parar) },
		})
	}
	fmt.Fprintf(log, "barroso-pilot %s: Ctrl+Shift+Space (Windows e macOS) ou dois toques em Ctrl+Alt (esquerdos) abrem e fecham o copiloto (modo %s)\n", versao, modo)
	if err := t.Rodar(); err != nil {
		mostrarErro(log, "Não foi possível iniciar o atalho global de teclado", err)
		return 1
	}
	return 0
}
