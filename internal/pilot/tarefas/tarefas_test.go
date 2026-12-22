package tarefas

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func novoRepo(t *testing.T) (*Repo, *time.Time) {
	t.Helper()
	agora := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	return &Repo{Dir: filepath.Join(t.TempDir(), "tarefas"), Agora: func() time.Time { return agora }}, &agora
}

func TestNovaSalvaECarrega(t *testing.T) {
	r, _ := novoRepo(t)
	n, err := r.Nova("Preencher formulário")
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.Carregar(n.ID)
	if err != nil || g.Titulo != "Preencher formulário" || g.Estado != Andamento {
		t.Fatalf("%+v %v", g, err)
	}
	b, _ := r.Nova("Outra")
	if b.ID == n.ID {
		t.Fatal("ids repetidos no mesmo instante")
	}
}

func TestGravacaoAtomicaNaoDeixaTemporario(t *testing.T) {
	r, _ := novoRepo(t)
	n, _ := r.Nova("x")
	if err := r.Nota(n.ID, "passo 1"); err != nil {
		t.Fatal(err)
	}
	es, _ := os.ReadDir(r.Dir)
	for _, e := range es {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("sobrou temporário: %s", e.Name())
		}
	}
	if len(es) != 1 {
		t.Fatalf("esperava 1 arquivo, há %d", len(es))
	}
}

func TestIDInvalidoNaoSaiDaPasta(t *testing.T) {
	r, _ := novoRepo(t)
	if _, err := r.Carregar("../../etc/passwd"); err == nil {
		t.Fatal("id com ../ deve ser recusado")
	}
	if err := r.Nota("a/b", "x"); err == nil {
		t.Fatal("id com / deve ser recusado")
	}
}

func TestNotasLimitadas(t *testing.T) {
	r, _ := novoRepo(t)
	n, _ := r.Nova("x")
	for i := 0; i < 30; i++ {
		if err := r.Nota(n.ID, strings.Repeat("a", 500)); err != nil {
			t.Fatal(err)
		}
	}
	g, _ := r.Carregar(n.ID)
	if len(g.Notas) != maxNotas {
		t.Fatalf("notas: %d", len(g.Notas))
	}
	if len([]rune(g.Notas[0])) > maxTamNota+1 {
		t.Fatalf("nota grande demais: %d", len([]rune(g.Notas[0])))
	}
	if err := r.Nota(n.ID, "   "); err == nil {
		t.Fatal("nota vazia deve dar erro")
	}
}

func TestRecuperarMarcaAndamentoComoPausada(t *testing.T) {
	r, ag := novoRepo(t)
	a, _ := r.Nova("morreu no meio")
	r.Nota(a.ID, "fiz o passo 1")
	b, _ := r.Nova("terminada")
	r.Atualizar(b.ID, func(t *Tarefa) { t.Estado = Concluida })
	*ag = ag.Add(time.Hour)
	out := r.Recuperar(24*time.Hour, 3)
	if len(out) != 1 || out[0].ID != a.ID || out[0].Estado != Pausada {
		t.Fatalf("recuperar: %+v", out)
	}
	g, _ := r.Carregar(a.ID)
	if g.Estado != Pausada {
		t.Fatalf("deveria ter gravado pausada: %v", g.Estado)
	}
}

func TestRecuperarIgnoraVelhasELimita(t *testing.T) {
	r, ag := novoRepo(t)
	r.Nova("velha")
	*ag = ag.Add(72 * time.Hour)
	for i := 0; i < 5; i++ {
		r.Nova("nova")
		*ag = ag.Add(time.Minute)
	}
	out := r.Recuperar(24*time.Hour, 3)
	if len(out) != 3 {
		t.Fatalf("limite de 3: %d", len(out))
	}
	for _, x := range out {
		if x.Titulo == "velha" {
			t.Fatal("tarefa de 72 h não entra")
		}
	}
}

func TestPodar(t *testing.T) {
	r, ag := novoRepo(t)
	for i := 0; i < 5; i++ {
		n, _ := r.Nova("c")
		r.Atualizar(n.ID, func(t *Tarefa) { t.Estado = Concluida })
		*ag = ag.Add(time.Minute)
	}
	velha, _ := r.Nova("pausada velha")
	r.Atualizar(velha.ID, func(t *Tarefa) { t.Estado = Pausada })
	*ag = ag.Add(10 * 24 * time.Hour)
	r.Podar(2, 7*24*time.Hour)
	ts, _ := r.Listar()
	if len(ts) != 2 {
		t.Fatalf("depois de podar: %d", len(ts))
	}
}

func TestListarIgnoraArquivoQuebrado(t *testing.T) {
	r, _ := novoRepo(t)
	r.Nova("boa")
	os.WriteFile(filepath.Join(r.Dir, "ruim.json"), []byte("{quebrado"), 0o600)
	os.WriteFile(filepath.Join(r.Dir, "nota.txt"), []byte("x"), 0o600)
	ts, err := r.Listar()
	if err != nil || len(ts) != 1 {
		t.Fatalf("%v %v", ts, err)
	}
}

func TestRepoNilNaoFazNada(t *testing.T) {
	var r *Repo
	if _, err := r.Nova("x"); err == nil {
		t.Fatal("Nova em repo nil deve dar erro")
	}
	if r.Atualizar("a", func(*Tarefa) {}) != nil || r.Recuperar(time.Hour, 3) != nil {
		t.Fatal("repo nil é no-op")
	}
	r.Podar(1, time.Hour)
}

func TestPrompt(t *testing.T) {
	agora := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	if Prompt(nil, agora) != "" {
		t.Fatal("sem tarefas, sem texto")
	}
	p := Prompt([]Tarefa{{Titulo: "Enviar relatório", Estado: Pausada, Atualizada: agora.Add(-3 * time.Hour), Notas: []string{"anexei o PDF"}}}, agora)
	for _, s := range []string{"Enviar relatório", "pausada há 3 h", "anexei o PDF", "Só retome"} {
		if !strings.Contains(p, s) {
			t.Errorf("falta %q em %q", s, p)
		}
	}
}
