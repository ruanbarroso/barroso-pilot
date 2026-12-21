//go:build windows || darwin || linux

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/agentecfg"
	"github.com/ruanbarroso/barroso-pilot/internal/app"
	"github.com/ruanbarroso/barroso-pilot/internal/config"
	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/agente"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ouvido"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
	"github.com/ruanbarroso/barroso-pilot/internal/plataforma"
)

// rodarPilot abre uma sessão do copiloto e fica nela até Ctrl+C, Esc 2x
// seguido de silêncio longo, ou a conexão não voltar.
func rodarPilot(log io.Writer, modo, audio, texto string, espera time.Duration) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	// No macOS o overlay (AppKit) precisa que a thread principal rode o loop.
	return plataforma.RodarPrincipal(func() int { return rodarPilotCtx(ctx, log, modo, audio, texto, espera) })
}

// rodarPilotCtx roda uma sessão até ctx terminar.
func rodarPilotCtx(ctx context.Context, log io.Writer, modo, audio, texto string, espera time.Duration) int {
	dest, err := config.Resolver(config.Carregar())
	if err != nil {
		mostrarErro(log, "Não foi possível iniciar o Pilot", err)
		return 1
	}
	h, err := plataforma.NovoHost()
	if err != nil {
		mostrarErro(log, "Não foi possível iniciar o Pilot", err)
		return 1
	}
	defer h.Fechar()

	instr := ferramentas.Instrucao
	if politica.ModoDe(modo) == politica.Cauteloso {
		instr += ferramentas.InstrucaoCautelosa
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
