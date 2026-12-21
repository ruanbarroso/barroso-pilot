package transcribe_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/transcribe"
)

// TestSondaParcial mede o atraso das parciais da transcrição ao vivo: transmite
// a fala em tempo real e, para cada palavra do gabarito (tempos do TTS), diz
// quantos ms depois de ela terminar de ser dita a parcial que a contém chegou.
// É o número que decide se dá para agir enquanto o usuário ainda fala.
//
//	PILOT_PARCIAL=/tmp/fala/longo PILOT_MODELOS=barroso-stt-stream,gemini-transcribe-live-1 \
//	go test ./internal/transcribe -run TestSondaParcial -v
func TestSondaParcial(t *testing.T) {
	base := os.Getenv("PILOT_PARCIAL")
	if base == "" {
		t.Skip("PILOT_PARCIAL não definido")
	}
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
	kb, _ := os.ReadFile("/tmp/.bkk")
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", strings.TrimSpace(string(kb)))
	modelos := strings.Split(os.Getenv("PILOT_MODELOS"), ",")
	if os.Getenv("PILOT_MODELOS") == "" {
		modelos = []string{"barroso-stt-stream"}
	}
	for i, m := range modelos {
		if i > 0 {
			time.Sleep(3 * time.Second)
		}
		t.Run(m, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			t0 := time.Now()
			tok, err := gw.LiveToken(ctx, m)
			if err != nil {
				t.Logf("%s: live-token: %v", m, err)
				return
			}
			tTok := time.Since(t0)
			var (
				mu     sync.Mutex
				inicio time.Time
				marcas []struct {
					ms    int64
					texto string
				}
			)
			s, err := transcribe.Abrir(ctx, tok.Token, tok.Servido, "", func(p string) {
				mu.Lock()
				defer mu.Unlock()
				if inicio.IsZero() {
					return
				}
				marcas = append(marcas, struct {
					ms    int64
					texto string
				}{time.Since(inicio).Milliseconds(), p})
			})
			if err != nil {
				t.Logf("%s (%s): não abriu: %v", m, tok.Servido, err)
				return
			}
			defer s.Fechar()
			t.Logf("%s: servido por %q, token em %d ms, sessão em %d ms", m, tok.Servido, tTok.Milliseconds(), (time.Since(t0) - tTok).Milliseconds())
			const bloco = 3200
			zeros := make([]byte, bloco)
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for i := 0; i < 5; i++ {
				<-tick.C
				_ = s.EnviarAudio(ctx, zeros)
			}
			mu.Lock()
			inicio = time.Now()
			mu.Unlock()
			for o := 0; o < len(pcm); o += bloco {
				_ = s.EnviarAudio(ctx, pcm[o:min(o+bloco, len(pcm))])
				<-tick.C
			}
			for i := 0; i < 25; i++ { // 2,5 s de silêncio para a cauda chegar
				<-tick.C
				_ = s.EnviarAudio(ctx, zeros)
			}
			mu.Lock()
			defer mu.Unlock()
			var sb strings.Builder
			for _, x := range marcas {
				sb.WriteString("\n  ")
				sb.WriteString(time.Duration(x.ms * int64(time.Millisecond)).String())
				sb.WriteString("  ")
				sb.WriteString(x.texto)
			}
			t.Log("parciais:" + sb.String())
			// Atraso por palavra: primeira parcial que contém a palavra.
			var at strings.Builder
			for _, w := range palavras {
				alvo := strings.ToLower(strings.Trim(w.P, ".,!?"))
				achou := int64(-1)
				for _, x := range marcas {
					if strings.Contains(strings.ToLower(x.texto), alvo) {
						achou = x.ms
						break
					}
				}
				if achou < 0 {
					at.WriteString(" " + w.P + "=?")
					continue
				}
				at.WriteString(" " + w.P + "=+" + time.Duration((achou-int64(w.F))*int64(time.Millisecond)).String())
			}
			t.Log("atraso depois do fim de cada palavra:" + at.String())
		})
	}
}
