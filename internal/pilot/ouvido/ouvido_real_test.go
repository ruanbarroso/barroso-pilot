package ouvido_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ouvido"
)

// TestRealOuvido toca frases gravadas no ouvido em tempo real, em blocos de
// 100 ms como o microfone entrega, e mede quantos ms depois do fim de cada
// palavra o texto dela chegou.
//
//	PILOT_OUVIDO=salvar,longo,correcao,dois,composto PILOT_N=3 go test ./internal/pilot/ouvido -run TestRealOuvido -v
func TestRealOuvido(t *testing.T) {
	nomes := os.Getenv("PILOT_OUVIDO")
	if nomes == "" {
		t.Skip("PILOT_OUVIDO não definido")
	}
	n := 1
	if v, err := strconv.Atoi(os.Getenv("PILOT_N")); err == nil && v > 0 {
		n = v
	}
	kb, _ := os.ReadFile("/tmp/.bkk")
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", strings.TrimSpace(string(kb)))
	var (
		mu     sync.Mutex
		inicio time.Time
		quando []int64
		textos []string
	)
	var fmin, fmax time.Duration
	if p := strings.Split(os.Getenv("PILOT_FATIA_MS"), ","); len(p) == 2 {
		a, _ := strconv.Atoi(p[0])
		b, _ := strconv.Atoi(p[1])
		fmin, fmax = time.Duration(a)*time.Millisecond, time.Duration(b)*time.Millisecond
	}
	o := ouvido.Novo(ouvido.Config{
		Min: fmin, Max: fmax,
		Instrucao: os.Getenv("PILOT_OUVIDO_INSTRUCAO"),
		Idioma:    os.Getenv("PILOT_OUVIDO_IDIOMA"),
		Token: func(ctx context.Context) (string, string, error) {
			tok, err := gw.LiveToken(ctx, "barroso-stt-stream")
			return tok.Token, tok.Servido, err
		},
		OnParcial: func(s string) {
			mu.Lock()
			quando = append(quando, time.Since(inicio).Milliseconds())
			textos = append(textos, s)
			mu.Unlock()
		},
		Log:     t.Logf,
		Depurar: os.Getenv("PILOT_OUVIDO_CRU") != "",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	go o.Run(ctx)
	for fim := time.Now().Add(15 * time.Second); !o.Pronto(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(fim) {
			t.Fatal("ouvido não abriu em 15 s")
		}
	}
	var todos []int
	for _, nome := range strings.Split(nomes, ",") {
		base := "/tmp/fala/" + nome
		pcm, err := os.ReadFile(base + ".pcm")
		if err != nil {
			t.Fatal(err)
		}
		var palavras []struct {
			T, F int
			P    string
		}
		if b, err := os.ReadFile(base + ".json"); err == nil {
			_ = json.Unmarshal(b, &palavras)
		}
		for r := 0; r < n; r++ {
			// Cada fala usa uma sessão nova: espera a reserva ser reposta, como
			// acontece entre dois pedidos de verdade.
			for fim := time.Now().Add(15 * time.Second); !o.Pronto(); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(fim) {
					t.Fatal("reserva do ouvido não voltou em 15 s")
				}
			}
			mu.Lock()
			inicio, quando, textos = time.Now(), nil, nil
			mu.Unlock()
			// Onde o fatiador corta este áudio (mesma regra, instância à parte).
			var cortes []int
			fat := ouvido.Fatiador{Min: fmin, Max: fmax}
			for p := 0; p+ouvido.BlocoBytes <= len(pcm); p += ouvido.BlocoBytes {
				if fat.Bloco(pcm[p : p+ouvido.BlocoBytes]) {
					cortes = append(cortes, (p/ouvido.BlocoBytes+1)*20)
				}
			}
			t.Logf("--- %s #%d começa em %s", nome, r+1, inicio.Format("05.000"))
			o.Inicio()
			tick := time.NewTicker(100 * time.Millisecond)
			for p := 0; p < len(pcm); p += 3200 {
				<-tick.C
				o.Audio(pcm[p:min(p+3200, len(pcm))])
			}
			tick.Stop()
			// A porta do microfone fecha 700 ms depois da última voz.
			time.Sleep(700 * time.Millisecond)
			o.Fim()
			time.Sleep(1500 * time.Millisecond)
			mu.Lock()
			var at strings.Builder
			vistas := map[string]int{}
			for _, w := range palavras {
				alvo := mapa.Palavras(w.P)
				if len(alvo) == 0 {
					continue
				}
				// Palavra repetida na frase ("no", "botão"): vale a enésima
				// ocorrência no texto, não a primeira.
				vistas[alvo[0]]++
				achou := int64(-1)
				for i, x := range textos {
					if conta(mapa.Palavras(x), alvo[0]) >= vistas[alvo[0]] {
						achou = quando[i]
						break
					}
				}
				if achou < 0 {
					at.WriteString(" " + w.P + "=?")
					continue
				}
				d := int(achou) - w.F
				todos = append(todos, d)
				at.WriteString(fmt.Sprintf(" %s=+%d", w.P, d))
			}
			final := ""
			if len(textos) > 0 {
				final = textos[len(textos)-1]
			}
			var linha strings.Builder
			ant := ""
			for i, x := range textos {
				linha.WriteString(fmt.Sprintf("\n     %5d ms  %q", quando[i], strings.TrimPrefix(x, ant)))
				ant = x
			}
			t.Logf("%s #%d: %d parciais, texto %q\n   cortes em %v%s\n   ms depois do fim de cada palavra:%s", nome, r+1, len(textos), final, cortes, linha.String(), at.String())
			mu.Unlock()
		}
	}
	if len(todos) > 0 {
		sort.Ints(todos)
		t.Logf("atraso por palavra (%d palavras): p50 %d ms, p90 %d ms, máx %d ms",
			len(todos), todos[len(todos)/2], todos[len(todos)*9/10], todos[len(todos)-1])
	}
}

func conta(ps []string, p string) int {
	n := 0
	for _, x := range ps {
		if x == p {
			n++
		}
	}
	return n
}
