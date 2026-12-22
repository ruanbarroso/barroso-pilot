package agente

import (
	"context"
	"errors"
	"testing"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
)

// hostComApp é um hostFalso que sabe dizer o app em primeiro plano.
type hostComApp struct {
	*hostFalso
	bundle, nome string
	err          error
}

func (h *hostComApp) AppEmFoco() (string, string, error) { return h.bundle, h.nome, h.err }

func novoComApp(apps politica.Apps, bundle, nome string, err error) (*Agente, *hostComApp) {
	h := &hostComApp{hostFalso: &hostFalso{ev: make(chan host.Evento, 8)}, bundle: bundle, nome: nome, err: err}
	return Novo(Config{Host: h, Modo: politica.Dirige, Apps: apps}), h
}

func TestAppNegadoRecusaAcaoQueMuda(t *testing.T) {
	a, h := novoComApp(politica.Apps{Negados: []string{"com.apple.keychainaccess"}}, "com.apple.keychainaccess", "Acesso às Chaves", nil)
	r := a.agirSemMarca(context.Background(), clicar())
	if b, _ := r["bloqueado"].(bool); !b || h.cliques != 0 {
		t.Fatalf("clique em app negado deve ser bloqueado: %v cliques=%d", r, h.cliques)
	}
}

func TestAppPermitidoDeixaAgir(t *testing.T) {
	a, h := novoComApp(politica.Apps{Permitidos: []string{"com.apple.Safari"}}, "com.apple.Safari", "Safari", nil)
	r := a.agirSemMarca(context.Background(), clicar())
	if b, _ := r["bloqueado"].(bool); b || h.cliques != 1 {
		t.Fatalf("clique em app permitido deve passar: %v cliques=%d", r, h.cliques)
	}
}

func TestAppForaDaListaDePermitidosRecusa(t *testing.T) {
	a, h := novoComApp(politica.Apps{Permitidos: []string{"com.apple.Safari"}}, "com.apple.Terminal", "Terminal", nil)
	r := a.agirSemMarca(context.Background(), clicar())
	if b, _ := r["bloqueado"].(bool); !b || h.cliques != 0 {
		t.Fatalf("app fora da lista deve ser bloqueado: %v cliques=%d", r, h.cliques)
	}
}

func TestAppDesconhecidoComListaDePermitidosRecusa(t *testing.T) {
	a, h := novoComApp(politica.Apps{Permitidos: []string{"Safari"}}, "", "", errors.New("sem foco"))
	r := a.agirSemMarca(context.Background(), clicar())
	if b, _ := r["bloqueado"].(bool); !b || h.cliques != 0 {
		t.Fatalf("app desconhecido com permitidos deve ser bloqueado: %v", r)
	}
}

func TestAppDesconhecidoSoComNegadosDeixaAgir(t *testing.T) {
	a, h := novoComApp(politica.Apps{Negados: []string{"keepass"}}, "", "", errors.New("sem foco"))
	r := a.agirSemMarca(context.Background(), clicar())
	if b, _ := r["bloqueado"].(bool); b || h.cliques != 1 {
		t.Fatalf("sem lista de permitidos, app desconhecido passa: %v", r)
	}
}

func TestFiltroDeAppsVazioNaoConsultaOHost(t *testing.T) {
	a, h := novoComApp(politica.Apps{}, "com.apple.keychainaccess", "Chaves", nil)
	a.agirSemMarca(context.Background(), clicar())
	if h.cliques != 1 {
		t.Fatalf("sem filtro, o clique passa: cliques=%d", h.cliques)
	}
}
