package plataforma

import (
	"testing"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

func TestRotuloDaPilula(t *testing.T) {
	casos := []struct {
		e             host.Estado
		texto, titulo string
		quer          string
	}{
		{host.Ouvindo, "", "", "Ouvindo"},
		{host.Agindo, "", "", "Trabalhando"},
		{host.Agindo, "clicar em Salvar", "", "clicar em Salvar"},
		{host.Ouvindo, "", "Abrir ticket pendente", "Ouvindo · Abrir ticket pendente"},
		{host.Agindo, "clicar em Salvar", "Abrir ticket pendente", "Trabalhando · Abrir ticket pendente"},
		{host.Pensando, "", " Salvar formulário ", "Trabalhando · Salvar formulário"},
		{host.Verificando, "", "Salvar formulário", "Trabalhando · Salvar formulário"},
		// pausa, confirmação e erro não mostram o título
		{host.Pausado, "", "Abrir ticket pendente", "Pausado"},
		{host.Confirmar, "", "Abrir ticket pendente", "Confirmar?"},
		{host.Erro, "sem rede", "Abrir ticket pendente", "sem rede"},
	}
	for _, c := range casos {
		if g := phRotulo(c.e, c.texto, c.titulo); g != c.quer {
			t.Errorf("estado %v texto %q título %q: %q, queria %q", c.e, c.texto, c.titulo, g, c.quer)
		}
	}
}
