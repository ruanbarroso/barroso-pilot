package sessao

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSondaReal(t *testing.T) {
	if os.Getenv("PILOT_SONDA") == "" {
		t.Skip("PILOT_SONDA não definido")
	}
	kb, _ := os.ReadFile("/tmp/.bkk")
	jpg, _ := os.ReadFile("/tmp/sonda.jpg")
	cham := make(chan Chamada, 4)
	fala := make(chan string, 8)
	c := Config{Chave: strings.TrimSpace(string(kb)), Modelo: "barroso-live",
		Instrucao:   "Você é um copiloto de tela. Veja a tela (frames) e use point(x,y) com grade 0-1000 para apontar o que o usuário pedir. Responda em poucas palavras.",
		Ferramentas: []map[string]any{{"name": "point", "description": "Aponta um ponto da tela, grade 0-1000", "parameters": map[string]any{"type": "OBJECT", "properties": map[string]any{"x": map[string]any{"type": "NUMBER"}, "y": map[string]any{"type": "NUMBER"}, "label": map[string]any{"type": "STRING"}}, "required": []string{"x", "y"}}}}}
	ini := time.Now()
	s, err := Abrir(context.Background(), c, Eventos{
		OnChamada: func(x Chamada) { cham <- x },
		OnLegenda: func(x string) { fala <- x },
		OnFim:     func(err error) { t.Log("fim:", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Fechar()
	t.Log("aberta em", time.Since(ini), "servido:", s.Servido)
	ctx := context.Background()
	if err := s.Quadro(ctx, jpg); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	s.Texto(ctx, "Aponte o botão azul Enviar.")
	select {
	case x := <-cham:
		t.Logf("chamada %s %v em %v", x.Nome, x.Args, time.Since(ini))
		s.Resposta(ctx, x, map[string]any{"ok": true}, nil)
	case <-time.After(30 * time.Second):
		t.Fatal("sem chamada")
	}
	time.Sleep(3 * time.Second)
}
