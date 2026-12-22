// Package tarefas guarda no disco a tarefa em curso do Pilot, para uma sessão
// nova saber o que ficou pela metade. Cada tarefa é um JSON pequeno em
// <dir>/<id>.json, gravado de forma atômica (arquivo temporário + rename).
// Não usa banco: são poucas tarefas e só o Pilot escreve.
package tarefas

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Estado de uma tarefa.
type Estado string

const (
	// Andamento: o Pilot está trabalhando nela. Se aparece assim no início de
	// uma sessão, o processo anterior morreu no meio.
	Andamento Estado = "andamento"
	// Pausada: o usuário mandou parar, ou o Pilot fechou antes de acabar.
	Pausada Estado = "pausada"
	// Concluida e Falhou: o modelo chamou done (ok=true ou ok=false).
	Concluida Estado = "concluida"
	Falhou    Estado = "falhou"
)

// Limites para o arquivo não crescer sem fim.
const (
	maxNotas     = 20
	maxTamNota   = 300
	maxTamTitulo = 120
	maxTamResumo = 300
)

// Tarefa é o que fica no disco.
type Tarefa struct {
	ID         string    `json:"id"`
	Titulo     string    `json:"titulo"`
	Estado     Estado    `json:"estado"`
	Criada     time.Time `json:"criada"`
	Atualizada time.Time `json:"atualizada"`
	Resumo     string    `json:"resumo,omitempty"`
	Notas      []string  `json:"notas,omitempty"`
}

// Repo é a pasta de tarefas. O zero value não serve: use Dir. Um *Repo nil é
// válido e não faz nada (persistência desligada).
type Repo struct {
	Dir   string
	Agora func() time.Time // nil = time.Now (testes trocam)

	mu  sync.Mutex
	seq int
}

var idValido = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (r *Repo) agora() time.Time {
	if r.Agora != nil {
		return r.Agora()
	}
	return time.Now()
}

func (r *Repo) caminho(id string) (string, error) {
	if !idValido.MatchString(id) {
		return "", fmt.Errorf("id de tarefa inválido: %q", id)
	}
	return filepath.Join(r.Dir, id+".json"), nil
}

func cortar(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// gravar escreve a tarefa de forma atômica. Chamar com r.mu preso.
func (r *Repo) gravar(t Tarefa) error {
	p, err := r.caminho(t.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(r.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	nome := tmp.Name()
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(nome)
		return err
	}
	if err := os.Rename(nome, p); err != nil {
		os.Remove(nome)
		return err
	}
	return nil
}

func (r *Repo) ler(id string) (Tarefa, error) {
	p, err := r.caminho(id)
	if err != nil {
		return Tarefa{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Tarefa{}, err
	}
	var t Tarefa
	if err := json.Unmarshal(b, &t); err != nil {
		return Tarefa{}, fmt.Errorf("tarefa %s: %w", id, err)
	}
	return t, nil
}

// Nova cria uma tarefa em andamento.
func (r *Repo) Nova(titulo string) (Tarefa, error) {
	if r == nil {
		return Tarefa{}, errors.New("persistência de tarefas desligada")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	agora := r.agora()
	r.seq++
	t := Tarefa{
		ID:         fmt.Sprintf("%s-%03d", agora.UTC().Format("20060102T150405"), r.seq%1000),
		Titulo:     cortar(titulo, maxTamTitulo),
		Estado:     Andamento,
		Criada:     agora,
		Atualizada: agora,
	}
	return t, r.gravar(t)
}

// Carregar lê uma tarefa pelo id.
func (r *Repo) Carregar(id string) (Tarefa, error) {
	if r == nil {
		return Tarefa{}, errors.New("persistência de tarefas desligada")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ler(id)
}

// Atualizar lê a tarefa, aplica f e grava de volta, com Atualizada em dia.
func (r *Repo) Atualizar(id string, f func(*Tarefa)) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t, err := r.ler(id)
	if err != nil {
		return err
	}
	f(&t)
	t.Titulo = cortar(t.Titulo, maxTamTitulo)
	t.Resumo = cortar(t.Resumo, maxTamResumo)
	t.Atualizada = r.agora()
	return r.gravar(t)
}

// Nota acrescenta uma anotação de progresso à tarefa.
func (r *Repo) Nota(id, texto string) error {
	texto = cortar(texto, maxTamNota)
	if texto == "" {
		return errors.New("nota vazia")
	}
	return r.Atualizar(id, func(t *Tarefa) {
		t.Notas = append(t.Notas, texto)
		if len(t.Notas) > maxNotas {
			t.Notas = t.Notas[len(t.Notas)-maxNotas:]
		}
	})
}

// Listar devolve todas as tarefas, da mais recente para a mais antiga.
// Arquivo ilegível é ignorado.
func (r *Repo) Listar() ([]Tarefa, error) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listar()
}

func (r *Repo) listar() ([]Tarefa, error) {
	es, err := os.ReadDir(r.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Tarefa
	for _, e := range es {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".json") {
			continue
		}
		t, err := r.ler(strings.TrimSuffix(n, ".json"))
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Atualizada.After(out[j].Atualizada) })
	return out, nil
}

// Recuperar roda no começo da sessão: toda tarefa que ficou "em andamento" é
// de um processo que morreu, então vira pausada. Devolve as pausadas
// atualizadas há menos de idade (no máximo n, mais recentes primeiro).
func (r *Repo) Recuperar(idade time.Duration, n int) []Tarefa {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	todas, err := r.listar()
	if err != nil {
		return nil
	}
	agora := r.agora()
	var out []Tarefa
	for _, t := range todas {
		if t.Estado == Andamento {
			t.Estado = Pausada
			t.Atualizada = agora
			if r.gravar(t) != nil {
				continue
			}
		}
		if t.Estado == Pausada && agora.Sub(t.Atualizada) <= idade && len(out) < n {
			out = append(out, t)
		}
	}
	return out
}

// Podar apaga as tarefas encerradas (concluída, falhou) mais antigas que as
// `manter` mais recentes, e as pausadas com mais de `idade`.
func (r *Repo) Podar(manter int, idade time.Duration) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	todas, err := r.listar()
	if err != nil {
		return
	}
	agora := r.agora()
	encerradas := 0
	for _, t := range todas {
		apagar := false
		switch t.Estado {
		case Concluida, Falhou:
			encerradas++
			apagar = encerradas > manter
		case Pausada:
			apagar = agora.Sub(t.Atualizada) > idade
		}
		if apagar {
			if p, err := r.caminho(t.ID); err == nil {
				os.Remove(p)
			}
		}
	}
}

// Prompt monta o trecho do prompt de sistema sobre tarefas interrompidas.
// Vazio quando não há nenhuma.
func Prompt(ts []Tarefa, agora time.Time) string {
	if len(ts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nTarefas interrompidas de sessões anteriores. Elas podem até já estar prontas. Só retome uma se o usuário pedir (\"continua\", \"retoma\"); antes de agir, olhe a tela para ver em que ponto está e confirme com ele se houver dúvida.")
	for _, t := range ts {
		fmt.Fprintf(&b, "\n- %q, %s há %s", t.Titulo, t.Estado, duracao(agora.Sub(t.Atualizada)))
		if len(t.Notas) > 0 {
			b.WriteString(". Anotações do que já foi feito: " + strings.Join(t.Notas, "; "))
		}
	}
	return b.String()
}

func duracao(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "instantes"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d dias", int(d/(24*time.Hour)))
}
