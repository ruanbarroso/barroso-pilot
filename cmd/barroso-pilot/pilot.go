//go:build windows || darwin || linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/agentecfg"
	"github.com/ruanbarroso/barroso-pilot/internal/app"
	"github.com/ruanbarroso/barroso-pilot/internal/config"
	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/agente"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/gravacao"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ouvido"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/tarefas"
	"github.com/ruanbarroso/barroso-pilot/internal/plataforma"
)

// rodarPilot abre uma sessão do copiloto e fica nela até Ctrl+C, Esc 2x
// seguido de silêncio longo, ou a conexão não voltar.
func rodarPilot(log io.Writer, modo, audio, texto string, espera time.Duration) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	// No macOS o overlay (AppKit) precisa que a thread principal rode o loop.
	return plataforma.RodarPrincipal(func() int {
		r := rodarPilotCtx(ctx, log, modo, audio, texto, espera)
		// Sessão avulsa (--pilot): o processo acaba aqui, então espera o vídeo
		// da gravação terminar de ser montado.
		if g := ultimaGravacao.Load(); g != nil {
			g.EsperarVideo()
		}
		return r
	})
}

// ultimaGravacao é o gravador da sessão mais recente.
var ultimaGravacao atomic.Pointer[gravacao.Gravador]

// indicadorGravacao é opcional no host: o ponto vermelho do painel.
type indicadorGravacao interface{ Gravando(ligado bool) }

// rodarPilotCtx roda uma sessão até ctx terminar.
func rodarPilotCtx(ctx context.Context, log io.Writer, modo, audio, texto string, espera time.Duration) int {
	dest, err := config.Resolver(config.Carregar())
	if err != nil {
		mostrarErro(log, "Não foi possível iniciar o Pilot", err)
		return 1
	}
	hReal, err := plataforma.NovoHost()
	if err != nil {
		mostrarErro(log, "Não foi possível iniciar o Pilot", err)
		return 1
	}
	defer hReal.Fechar()

	// Gravação local da sessão (internal/pilot/gravacao): só em disco, nesta
	// máquina. Ligada por padrão; "session_recording": false no config.json
	// desliga, e o painel ou a voz ligam e desligam no meio da sessão.
	pref := config.Carregar()
	grav := gravacao.Novo(gravacao.Opcoes{
		Raiz:   filepath.Join(config.Home(), "sessoes"),
		Ligado: pref.GravarSessao(),
		Video:  true,
		Versao: Versao,
		Log: func(f string, args ...any) {
			fmt.Fprintf(log, "%s pilot: %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(f, args...))
		},
	})
	ultimaGravacao.Store(grav)
	h, comp := gravacao.Envolver(hReal, grav)
	if ind, ok := hReal.(indicadorGravacao); ok {
		grav.AoMudar(ind.Gravando)
		ind.Gravando(grav.Ligado())
	}
	gctx, gcancel := context.WithCancel(ctx)
	var gwg sync.WaitGroup
	gwg.Add(1)
	go func() {
		defer gwg.Done()
		grav.Rodar(gctx, comp.Quadro)
	}()
	// Ordem ao sair: para de capturar, fecha a gravação e só então o host.
	defer func() {
		gcancel()
		gwg.Wait()
		grav.Fechar()
	}()

	instr := ferramentas.Instrucao
	if politica.ModoDe(modo) == politica.Cauteloso {
		instr += ferramentas.InstrucaoCautelosa
	}
	// Tarefas persistentes: o que ficou pela metade na sessão anterior entra no
	// prompt, e o Pilot só retoma quando o usuário pedir. "persist_tasks": false
	// no config.json desliga.
	var repoTarefas *tarefas.Repo
	if pref.GuardarTarefas() {
		repoTarefas = &tarefas.Repo{Dir: filepath.Join(config.Home(), "tarefas")}
		repoTarefas.Podar(20, 7*24*time.Hour)
		instr += tarefas.Prompt(repoTarefas.Recuperar(24*time.Hour, 3), time.Now())
	}
	sc := sessao.Config{Chave: dest.APIKey, Modelo: "barroso-live", Instrucao: instr + agentecfg.Extra(), Ferramentas: ferramentas.Declaracoes()}
	if dest.Provider == config.ProviderGoogle {
		sc.Base, sc.Modelo = sessao.HostGoog, dest.Modelo
	}
	var mic agente.Mic = &plataforma.Microfone{}
	if audio != "" {
		pcm, err := os.ReadFile(audio)
		if err != nil {
			mostrarErro(log, "Não foi possível ler o áudio", err)
			return 1
		}
		mic = &app.MicArquivo{PCM: pcm, Bloco: plataforma.BlocoBytes}
	}
	var conn *sessao.Sessao
	var localizar func(ctx context.Context, jpg []byte, alvo, contexto string) (float64, float64, bool, error)
	saida := io.MultiWriter(log, os.Stderr)
	cfg := agente.Config{Host: h, Mic: mic, Modo: politica.ModoDe(modo), Log: saida}
	cfg.Evento = grav.Evento
	cfg.Audio = grav.Audio
	cfg.AudioResposta = grav.AudioResposta
	cfg.Gravar = grav.Ligar
	// Velocidade (Deliberado, Equilibrado, Rápido): "speed" no config.json; o
	// botão do painel e a voz trocam e a escolha fica guardada.
	cfg.Velocidade = agente.VelocidadeDe(pref.Velocidade)
	cfg.AoMudarVelocidade = func(v agente.Velocidade) {
		if err := config.DefinirCampo("speed", agente.ChaveVelocidade(v)); err != nil {
			fmt.Fprintf(log, "%s pilot: não guardei a velocidade: %v\n", time.Now().Format("15:04:05.000"), err)
		}
	}
	cfg.Quietude = politica.Quietude{
		Ponteiro: time.Duration(pref.QuietudePonteiroMs) * time.Millisecond,
		Teclado:  time.Duration(pref.QuietudeTecladoMs) * time.Millisecond,
		Clique:   time.Duration(pref.QuietudeCliqueMs) * time.Millisecond,
	}
	cfg.Tarefas = repoTarefas
	cfg.QuadrosPorSegundo = pref.QuadrosPorSegundo
	cfg.Apps = politica.Apps{Permitidos: pref.AppsPermitidos, Negados: pref.AppsNegados}
	var ag *agente.Agente
	if dest.Provider != config.ProviderGoogle {
		gw := gateway.Novo(dest.BaseURL, dest.APIKey)
		localizar = func(ctx context.Context, jpg []byte, alvo, contexto string) (float64, float64, bool, error) {
			p, ok, err := gw.ApontarRapido(ctx, jpg, alvo, contexto)
			return p.X, p.Y, ok, err
		}
		// Reação no meio da fala: mapa da tela pronto antes do pedido, texto
		// parcial da fala e um modelo de texto rápido para quando o rótulo não
		// é dito ao pé da letra (ver agente/antecipar.go).
		cfg.Mapear = func(ctx context.Context, jpg []byte) ([]mapa.Elemento, error) {
			return gw.Mapear(ctx, gateway.ModeloMapear, jpg)
		}
		cfg.Decidir = func(ctx context.Context, fala string, es []mapa.Elemento) (int, error) {
			return gw.Decidir(ctx, gateway.ModeloDecidir, fala, es)
		}
		if strings.EqualFold(pref.ClassificadorRisco, "on") {
			cfg.Classificar = func(ctx context.Context, desc, app string) (politica.NivelRisco, string, error) {
				resp, err := gw.Chat(ctx, gateway.ModeloDecidir, politica.SistemaRisco, politica.PedidoRisco(desc, app))
				if err != nil {
					return politica.RiscoBaixo, "", err
				}
				n, m, ok := politica.LerRisco(resp)
				if !ok {
					return politica.RiscoBaixo, "", errors.New("resposta do classificador ilegível")
				}
				return n, m, nil
			}
		}
		ov := ouvido.Novo(ouvido.Config{
			Idioma: "pt-BR",
			Token: func(ctx context.Context) (string, string, error) {
				tok, err := gw.LiveToken(ctx, "barroso-stt-stream")
				return tok.Token, tok.Servido, err
			},
			OnParcial: func(t string) {
				if ag != nil {
					ag.AoParcial(t)
				}
			},
			Log: func(f string, args ...any) {
				fmt.Fprintf(saida, "%s pilot: ouvido: %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(f, args...))
			},
		})
		go ov.Run(ctx)
		cfg.Ouvido = ov
	}
	cfg.Localizar = localizar
	cfg.Abrir = func(ctx context.Context, ev sessao.Eventos, handle string) (agente.Conn, error) {
		c := sc
		c.Handle = handle
		s, err := sessao.Abrir(ctx, c, ev)
		if err != nil {
			return nil, err
		}
		conn = s
		if texto != "" && handle == "" {
			go func() {
				time.Sleep(1200 * time.Millisecond)
				_ = s.Texto(ctx, texto)
			}()
		}
		return s, nil
	}
	ag = agente.Novo(cfg)
	if espera > 0 {
		var c context.CancelFunc
		ctx, c = context.WithTimeout(ctx, espera)
		defer c()
	}
	fmt.Fprintf(log, "%s pilot: sessão aberta (modo %s)\n", time.Now().Format("15:04:05.000"), modo)
	if err := ag.Run(ctx); err != nil {
		mostrarErro(log, "O Pilot parou", err)
		return 1
	}
	_ = conn
	_ = strings.TrimSpace
	return 0
}
