package agente

import (
	"context"
	"errors"
	"testing"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
)

func agenteLoc(f func(context.Context, []byte, string, string) (float64, float64, bool, error)) (*Agente, *hostFalso) {
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	return Novo(Config{Host: h, Modo: politica.Dirige, Localizar: f}), h
}

func TestLocalizadorSubstituiCoordenada(t *testing.T) {
	var alvo string
	a, _ := agenteLoc(func(_ context.Context, jpg []byte, al, _ string) (float64, float64, bool, error) {
		alvo = al
		if len(jpg) == 0 {
			t.Error("sem imagem")
		}
		return 250, 750, true, nil
	})
	x, y := 1, 2
	if e := a.refinarAlvo(context.Background(), "click", map[string]any{"what": "segundo card"}, &x, &y); e != "" {
		t.Fatal(e)
	}
	if x != 250 || y != 750 || alvo != "segundo card" {
		t.Fatalf("x=%d y=%d alvo=%q", x, y, alvo)
	}
}

func TestLocalizadorNaoAchouBloqueiaClique(t *testing.T) {
	a, h := agenteLoc(func(context.Context, []byte, string, string) (float64, float64, bool, error) {
		return 0, 0, false, nil
	})
	c := clicar()
	r := a.agirSemMarca(context.Background(), c)
	if ok, _ := r["ok"].(bool); ok || h.cliques != 0 {
		t.Fatalf("não deve clicar quando o alvo não está na tela: %v", r)
	}
}

func TestLocalizadorComErroMantemCoordenada(t *testing.T) {
	a, _ := agenteLoc(func(context.Context, []byte, string, string) (float64, float64, bool, error) {
		return 0, 0, false, errors.New("503")
	})
	x, y := 10, 20
	if e := a.refinarAlvo(context.Background(), "click", map[string]any{"what": "botão"}, &x, &y); e != "" || x != 10 || y != 20 {
		t.Fatalf("e=%q x=%d y=%d", e, x, y)
	}
}

func TestLocalizadorIgnoraAcaoSemAlvo(t *testing.T) {
	chamou := false
	a, _ := agenteLoc(func(context.Context, []byte, string, string) (float64, float64, bool, error) {
		chamou = true
		return 1, 1, true, nil
	})
	x, y := 5, 5
	a.refinarAlvo(context.Background(), "type", map[string]any{"what": "campo"}, &x, &y)
	a.refinarAlvo(context.Background(), "click", map[string]any{}, &x, &y)
	if chamou {
		t.Fatal("não deve localizar type nem click sem what")
	}
}
