package gateway_test

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
)

// TestRealMapa mede o mapa de elementos nas cenas sintéticas: latência por
// cena e quantos alvos do gabarito caem dentro de alguma caixa do mapa, e a
// que distância (em pixels de 1280x720) fica o centro da caixa.
//
//	PILOT_MAPA=1 PILOT_MODELOS=gemini-3.1-flash-lite,barroso-image-see \
//	PILOT_CENAS=0,2,3 go test ./internal/gateway -run TestRealMapa -v
func TestRealMapa(t *testing.T) {
	if os.Getenv("PILOT_MAPA") == "" {
		t.Skip("PILOT_MAPA não definido")
	}
	kb, err := os.ReadFile("/tmp/.bkk")
	if err != nil {
		t.Skip("sem chave do gateway")
	}
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", strings.TrimSpace(string(kb)))
	b, err := os.ReadFile("/tmp/bench/gt.json")
	if err != nil {
		t.Skip("sem /tmp/bench/gt.json")
	}
	var cenas []struct {
		Img   string `json:"img"`
		Tipo  string `json:"tipo"`
		Alvos []struct {
			Q    string  `json:"q"`
			X, Y float64 // grade 0-1000
		} `json:"alvos"`
	}
	if err := json.Unmarshal(b, &cenas); err != nil {
		t.Fatal(err)
	}
	modelos := []string{gateway.ModeloMapear}
	if m := os.Getenv("PILOT_MODELOS"); m != "" {
		modelos = strings.Split(m, ",")
	}
	quais := map[string]bool{}
	for _, c := range strings.Split(os.Getenv("PILOT_CENAS"), ",") {
		if c = strings.TrimSpace(c); c != "" {
			quais[c] = true
		}
	}
	primeira := true
	for _, m := range modelos {
		var tempos []float64
		dentro, perto, total := 0, 0, 0
		for i, c := range cenas {
			if len(quais) > 0 && !quais[string(rune('0'+i))] {
				continue
			}
			if !primeira {
				time.Sleep(2 * time.Second) // limite de 60 req/min da chave
			}
			primeira = false
			jpeg, err := os.ReadFile(c.Img)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			t0 := time.Now()
			es, err := gw.Mapear(ctx, m, jpeg)
			dt := time.Since(t0)
			cancel()
			if err != nil {
				t.Logf("%-28s c%d (%s): ERRO em %v: %v", m, i, c.Tipo, dt.Round(time.Millisecond), err)
				continue
			}
			tempos = append(tempos, dt.Seconds())
			d, p := 0, 0
			var falhas []string
			for _, a := range c.Alvos {
				total++
				// Entre as caixas que contêm o alvo, vale a menor: é o
				// elemento mais específico (o cartão, não a coluna).
				melhor, ok := mapa.Em(es, a.X, a.Y, 4)
				if !ok {
					falhas = append(falhas, a.Q)
					continue
				}
				d++
				cx, cy := es[melhor].Centro()
				if math.Hypot((cx-a.X)*1.28, (cy-a.Y)*0.72) < 28 {
					p++
				}
			}
			dentro += d
			perto += p
			t.Logf("%-28s c%d (%-6s): %5.2fs, %2d elementos; alvos dentro de caixa %d/%d, centro < 28 px %d/%d",
				m, i, c.Tipo, dt.Seconds(), len(es), d, len(c.Alvos), p, len(c.Alvos))
			if len(falhas) > 0 {
				t.Logf("    sem caixa: %s", strings.Join(falhas, "; "))
			}
			if os.Getenv("PILOT_MAPA_VER") != "" {
				for _, e := range es {
					t.Logf("    %-40q grupo=%q n=%d caixa=(%.0f,%.0f)-(%.0f,%.0f)", e.Rotulo, e.Grupo, e.Ordem, e.X0, e.Y0, e.X1, e.Y1)
				}
			}
		}
		if len(tempos) > 0 {
			sort.Float64s(tempos)
			t.Logf("== %s: p50 %.2fs, máx %.2fs; dentro %d/%d, centro < 28 px %d/%d", m,
				tempos[len(tempos)/2], tempos[len(tempos)-1], dentro, total, perto, total)
		}
	}
}
