package agente

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

func novoComRisco(f func(ctx context.Context, desc, app string) (politica.NivelRisco, string, error)) (*Agente, *hostFalso) {
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	return Novo(Config{Host: h, Modo: politica.Dirige, Classificar: f, RiscoEspera: 300 * time.Millisecond, EsperaConfirmacao: 150 * time.Millisecond}), h
}

func TestRiscoBaixoNaoEspera(t *testing.T) {
	a, h := novoComRisco(func(context.Context, string, string) (politica.NivelRisco, string, error) {
		return politica.RiscoBaixo, "", nil
	})
	r := a.agirSemMarca(context.Background(), clicar())
	if r["ok"] != true || h.cliques != 1 {
		t.Fatalf("risco baixo deve clicar: %v", r)
	}
}

func TestRiscoAltoSemConfirmacaoNaoClica(t *testing.T) {
	a, h := novoComRisco(func(context.Context, string, string) (politica.NivelRisco, string, error) {
		return politica.RiscoAlto, "envia e-mail", nil
	})
	r := a.agirSemMarca(context.Background(), clicar())
	if r["negado"] != true || h.cliques != 0 {
		t.Fatalf("risco alto sem confirmar não clica: %v cliques=%d", r, h.cliques)
	}
}

func TestRiscoFalhaOuLentidaoDeixaSeguir(t *testing.T) {
	a, h := novoComRisco(func(context.Context, string, string) (politica.NivelRisco, string, error) {
		return politica.RiscoBaixo, "", errors.New("gateway fora")
	})
	if r := a.agirSemMarca(context.Background(), clicar()); r["ok"] != true || h.cliques != 1 {
		t.Fatalf("erro do classificador deve deixar seguir: %v", r)
	}
	a, h = novoComRisco(func(ctx context.Context, _, _ string) (politica.NivelRisco, string, error) {
		<-ctx.Done()
		return politica.RiscoAlto, "tarde", nil
	})
	t0 := time.Now()
	if r := a.agirSemMarca(context.Background(), clicar()); r["ok"] != true || h.cliques != 1 {
		t.Fatalf("classificador lento deve deixar seguir: %v", r)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("esperou demais: %v", d)
	}
}

func TestRiscoSoParaAcaoQueMuda(t *testing.T) {
	chamou := make(chan struct{}, 1)
	a, _ := novoComRisco(func(context.Context, string, string) (politica.NivelRisco, string, error) {
		chamou <- struct{}{}
		return politica.RiscoAlto, "x", nil
	})
	a.agirSemMarca(context.Background(), sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{"action": "move", "x": 500.0, "y": 500.0, "what": "ponto"}})
	select {
	case <-chamou:
		t.Fatal("mover o ponteiro não passa pelo classificador")
	case <-time.After(100 * time.Millisecond):
	}
}
