package sessao

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
)

// TestSondaCoord mede onde o modelo clica numa tela sintética. Opt-in:
// PILOT_COORD=<imagem.jpg> PILOT_PEDIDO="..." PILOT_N=5.
func TestSondaCoord(t *testing.T) {
	img := os.Getenv("PILOT_COORD")
	if img == "" {
		t.Skip("PILOT_COORD não definido")
	}
	n, _ := strconv.Atoi(os.Getenv("PILOT_N"))
	if n == 0 {
		n = 3
	}
	pedido := os.Getenv("PILOT_PEDIDO")
	kb, _ := os.ReadFile("/tmp/.bkk")
	jpg, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		cham := make(chan Chamada, 4)
		c := Config{Chave: strings.TrimSpace(string(kb)), Modelo: "barroso-live", Instrucao: ferramentas.Instrucao, Ferramentas: ferramentas.Declaracoes()}
		s, err := Abrir(context.Background(), c, Eventos{OnChamada: func(x Chamada) { cham <- x }})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		_ = s.Quadro(ctx, jpg)
		time.Sleep(1500 * time.Millisecond)
		_ = s.Texto(ctx, pedido)
		select {
		case x := <-cham:
			t.Logf("COORD %d %s %v", i, x.Nome, x.Args)
		case <-time.After(40 * time.Second):
			t.Logf("COORD %d sem chamada", i)
		}
		s.Fechar()
	}
}
