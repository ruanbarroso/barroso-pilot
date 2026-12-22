package politica

import (
	"sync"
	"time"
)

// Tipo de entrada do usuário para medir quanto tempo ele ficou parado.
type Tipo int

const (
	// Ponteiro é movimento do mouse e roda.
	Ponteiro Tipo = iota
	// Teclado é qualquer tecla.
	Teclado
	// Clique é botão do mouse.
	Clique
	nTipos
)

// Quietude é quanto tempo o usuário precisa ficar sem mexer, por tipo de
// entrada, para uma pausa suave acabar. Zero em um campo = usa o padrão que
// Preencher recebe. Teclado e clique costumam pedir mais calma que o mouse:
// quem está digitando ou acabou de clicar provavelmente continua.
type Quietude struct {
	Ponteiro, Teclado, Clique time.Duration
}

// Preencher troca os campos zerados por padrao.
func (q Quietude) Preencher(padrao time.Duration) Quietude {
	if q.Ponteiro <= 0 {
		q.Ponteiro = padrao
	}
	if q.Teclado <= 0 {
		q.Teclado = padrao
	}
	if q.Clique <= 0 {
		q.Clique = padrao
	}
	return q
}

// Para devolve o tempo exigido para o tipo.
func (q Quietude) Para(t Tipo) time.Duration {
	switch t {
	case Teclado:
		return q.Teclado
	case Clique:
		return q.Clique
	}
	return q.Ponteiro
}

// Atividade guarda o último instante de cada tipo de entrada do usuário.
// Seguro para uso concorrente.
type Atividade struct {
	mu     sync.Mutex
	ultimo [nTipos]time.Time
}

// Marcar registra uma entrada do tipo t em agora.
func (a *Atividade) Marcar(t Tipo, agora time.Time) {
	if t < 0 || t >= nTipos {
		return
	}
	a.mu.Lock()
	a.ultimo[t] = agora
	a.mu.Unlock()
}

// Ultimo é o instante da última entrada do tipo t (zero se nunca houve).
func (a *Atividade) Ultimo(t Tipo) time.Time {
	if t < 0 || t >= nTipos {
		return time.Time{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ultimo[t]
}

// Parado diz se, para CADA tipo, já passou o tempo de quietude desde a última
// entrada daquele tipo. Tipo sem nenhuma entrada conta como parado.
func (a *Atividade) Parado(q Quietude, agora time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for t := Tipo(0); t < nTipos; t++ {
		if a.ultimo[t].IsZero() {
			continue
		}
		if agora.Sub(a.ultimo[t]) < q.Para(t) {
			return false
		}
	}
	return true
}

// Falta é quanto ainda falta para Parado ficar verdadeiro (0 = já parado).
func (a *Atividade) Falta(q Quietude, agora time.Time) time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	var max time.Duration
	for t := Tipo(0); t < nTipos; t++ {
		if a.ultimo[t].IsZero() {
			continue
		}
		if r := q.Para(t) - agora.Sub(a.ultimo[t]); r > max {
			max = r
		}
	}
	return max
}
