package sessao

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
)

// TestSondaParts verifica se o gateway aceita imagem em functionResponse.parts.
func TestSondaParts(t *testing.T) {
	if os.Getenv("PILOT_PARTS") == "" {
		t.Skip("PILOT_PARTS não definido")
	}
	kb, _ := os.ReadFile("/tmp/.bkk")
	jpg, _ := os.ReadFile("/tmp/exp/banana.jpg")
	base, _ := os.ReadFile("/tmp/exp/d1280.jpg")
	cham := make(chan Chamada, 4)
	var mu sync.Mutex
	var fala strings.Builder
	c := Config{Chave: strings.TrimSpace(string(kb)), Modelo: "barroso-live", Instrucao: ferramentas.Instrucao, Ferramentas: ferramentas.Declaracoes()}
	s, err := Abrir(context.Background(), c, Eventos{
		OnChamada: func(x Chamada) { cham <- x },
		OnLegenda: func(x string) { mu.Lock(); fala.WriteString(x); mu.Unlock() },
		OnFim:     func(err error) { t.Log("fim:", err) },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Fechar()
	ctx := context.Background()
	_ = s.Quadro(ctx, base)
	time.Sleep(1500 * time.Millisecond)
	_ = s.Texto(ctx, "Clique no segundo card da coluna Pendente.")
	x := <-cham
	t.Logf("chamada %s %v", x.Nome, x.Args)
	err = s.enviar(ctx, map[string]any{"toolResponse": map[string]any{"functionResponses": []map[string]any{{
		"id": x.ID, "name": x.Nome,
		"response": map[string]any{"ok": false, "nota": "O clique NÃO foi feito. A imagem anexa é uma prévia. Diga em voz alta, palavra por palavra, o texto grande que aparece nela, e chame done."},
		"parts":    []map[string]any{{"inlineData": map[string]any{"mimeType": "image/jpeg", "data": base64.StdEncoding.EncodeToString(jpg)}}},
	}}}})
	t.Log("envio:", err)
	deadline := time.After(25 * time.Second)
loop:
	for {
		select {
		case y := <-cham:
			t.Logf("chamada2 %s %v", y.Nome, y.Args)
			_ = s.Resposta(ctx, y, map[string]any{"ok": true}, nil)
		case <-deadline:
			break loop
		}
	}
	mu.Lock()
	t.Logf("FALA: %q", fala.String())
	mu.Unlock()
}
