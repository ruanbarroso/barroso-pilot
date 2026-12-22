package politica

import (
	"testing"
	"time"
)

func TestQuietudePreencher(t *testing.T) {
	q := Quietude{Teclado: 8 * time.Second}.Preencher(5 * time.Second)
	if q.Ponteiro != 5*time.Second || q.Clique != 5*time.Second || q.Teclado != 8*time.Second {
		t.Fatalf("q = %+v", q)
	}
}

func TestAtividadeParadoPorTipo(t *testing.T) {
	q := Quietude{Ponteiro: 2 * time.Second, Teclado: 6 * time.Second, Clique: 4 * time.Second}
	t0 := time.Unix(1000, 0)
	var a Atividade
	if !a.Parado(q, t0) {
		t.Fatal("sem nenhuma entrada deve contar como parado")
	}
	a.Marcar(Ponteiro, t0)
	if a.Parado(q, t0.Add(time.Second)) {
		t.Fatal("1s depois do mouse (quietude 2s) ainda não está parado")
	}
	if !a.Parado(q, t0.Add(2*time.Second)) {
		t.Fatal("2s depois do mouse deve estar parado")
	}
	a.Marcar(Teclado, t0)
	if a.Parado(q, t0.Add(5*time.Second)) {
		t.Fatal("teclado exige 6s")
	}
	if got := a.Falta(q, t0.Add(5*time.Second)); got != time.Second {
		t.Fatalf("falta = %v, quer 1s", got)
	}
	a.Marcar(Clique, t0.Add(5*time.Second))
	if a.Parado(q, t0.Add(8*time.Second)) {
		t.Fatal("clique recente (4s) segura a retomada")
	}
	if !a.Parado(q, t0.Add(9*time.Second)) {
		t.Fatal("9s: todos os tipos já esperaram o suficiente")
	}
}

func TestAtividadeTipoInvalidoIgnorado(t *testing.T) {
	var a Atividade
	a.Marcar(Tipo(99), time.Now())
	if !a.Ultimo(Tipo(99)).IsZero() {
		t.Fatal("tipo inválido não guarda nada")
	}
}
