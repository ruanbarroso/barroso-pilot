package agente

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/tarefas"
)

func novoComTarefas(t *testing.T) (*Agente, *hostFalso, *tarefas.Repo) {
	t.Helper()
	r := &tarefas.Repo{Dir: filepath.Join(t.TempDir(), "tarefas")}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	return Novo(Config{Host: h, Modo: politica.Dirige, Tarefas: r}), h, r
}

func agirComTitulo(a *Agente, titulo string) map[string]any {
	c := clicar()
	c.Args["title"] = titulo
	return a.agirSemMarca(context.Background(), c)
}

func TestTarefaNasceNoTituloERecebeNotas(t *testing.T) {
	a, _, r := novoComTarefas(t)
	if res := agirComTitulo(a, "Abrir o relatório"); res["ok"] != true {
		t.Fatalf("%v", res)
	}
	ts, _ := r.Listar()
	if len(ts) != 1 || ts[0].Estado != tarefas.Andamento || len(ts[0].Notas) != 1 {
		t.Fatalf("tarefa: %+v", ts)
	}
	if ts[0].Titulo == "" {
		t.Fatal("título vazio")
	}
}

func TestDoneConcluiTarefa(t *testing.T) {
	a, _, r := novoComTarefas(t)
	agirComTitulo(a, "Abrir o relatório")
	a.executar(context.Background(), sessao.Chamada{ID: "9", Nome: "done", Args: map[string]any{"summary": "pronto", "ok": true}})
	ts, _ := r.Listar()
	if len(ts) != 1 || ts[0].Estado != tarefas.Concluida || ts[0].Resumo != "pronto" {
		t.Fatalf("tarefa: %+v", ts)
	}
	a.mu.Lock()
	id := a.tarefaID
	a.mu.Unlock()
	if id != "" {
		t.Fatal("tarefa concluída não deve ficar como atual")
	}
}

func TestParadaPausaTarefa(t *testing.T) {
	a, _, r := novoComTarefas(t)
	agirComTitulo(a, "Abrir o relatório")
	a.parar("teste")
	ts, _ := r.Listar()
	if len(ts) != 1 || ts[0].Estado != tarefas.Pausada {
		t.Fatalf("tarefa: %+v", ts)
	}
}

func TestSemRepoNaoQuebra(t *testing.T) {
	a, h := novoTeste()
	if res := agirComTitulo(a, "x"); res["ok"] != true || h.cliques != 1 {
		t.Fatalf("%v", res)
	}
}
