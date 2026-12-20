package gateway

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Opt-in: PILOT_APONTAR=<jpg> usa /tmp/.bkk. Imprime o ponto para cada alvo.
func TestApontarLive(t *testing.T) {
	img := os.Getenv("PILOT_APONTAR")
	if img == "" {
		t.Skip("PILOT_APONTAR não definido")
	}
	jpg, _ := os.ReadFile(img)
	k, _ := os.ReadFile("/tmp/.bkk")
	c := Novo("https://keys.barroso.tec.br/v1", strings.TrimSpace(string(k)))
	c.HTTP.Timeout = 90 * time.Second
	for _, al := range []string{"o segundo ticket da coluna Pendente", "a aba Tickets", "o quarto ticket da coluna Review", "o botão Salvar", "a barra de filtro"} {
		p, ok, err := c.Apontar(context.Background(), ModeloApontar, jpg, al, "")
		t.Logf("%-40s -> px 1920x1080: %.0f,%.0f ok=%v err=%v", al, p.X*1.92, p.Y*1.08, ok, err)
	}
}
