package transcribe_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/transcribe"
)

// TestSondaFatias mede a transcrição em fatias: a fala vai em tempo real numa
// sessão com a detecção automática desligada e o cliente fecha uma "atividade"
// (activityEnd + activityStart) a cada fatia, de preferência num vale de energia
// entre palavras. Cada fatia volta transcrita sozinha; o teste diz quantos ms
// depois de cada palavra terminar o texto dela chegou.
//
//	PILOT_FATIAS=/tmp/fala/longo PILOT_FATIA_MS=400,900 go test ./internal/transcribe -run TestSondaFatias -v
func TestSondaFatias(t *testing.T) {
	base := os.Getenv("PILOT_FATIAS")
	if base == "" {
		t.Skip("PILOT_FATIAS não definido")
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
	minMs, maxMs := 400, 900
	if p := strings.Split(os.Getenv("PILOT_FATIA_MS"), ","); len(p) == 2 {
		minMs, _ = strconv.Atoi(p[0])
		maxMs, _ = strconv.Atoi(p[1])
	}
	modelo := os.Getenv("PILOT_MODELOS")
	if modelo == "" {
		modelo = "gemini-transcribe-live-1"
	}
	kb, _ := os.ReadFile("/tmp/.bkk")
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", strings.TrimSpace(string(kb)))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	tok, err := gw.LiveToken(ctx, modelo)
	if err != nil {
		t.Fatalf("live-token: %v", err)
	}
	conn, _, err := websocket.Dial(ctx, transcribe.URLDaSessao(tok.Token), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	setup := transcribe.MensagemSetup(tok.Servido, "")
	setup["setup"].(map[string]any)["realtimeInputConfig"] = map[string]any{
		"automaticActivityDetection": map[string]any{"disabled": true}}
	var wmu sync.Mutex
	manda := func(v any) {
		b, _ := json.Marshal(v)
		wmu.Lock()
		defer wmu.Unlock()
		_ = conn.Write(ctx, websocket.MessageText, b)
	}
	manda(setup)
	if _, raw, err := conn.Read(ctx); err != nil || !strings.Contains(string(raw), "setupComplete") {
		t.Fatalf("setup: %v %s", err, raw)
	}
	var (
		mu     sync.Mutex
		inicio time.Time
		acum   strings.Builder
		marcas []string
		quando []int64
		textos []string
	)
	go func() {
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var q struct {
				ServerContent *struct {
					InputTranscription *struct{ Text string } `json:"inputTranscription"`
				} `json:"serverContent"`
			}
			_ = json.Unmarshal(raw, &q)
			if q.ServerContent == nil || q.ServerContent.InputTranscription == nil || q.ServerContent.InputTranscription.Text == "" {
				continue
			}
			mu.Lock()
			ms := time.Since(inicio).Milliseconds()
			acum.WriteString(q.ServerContent.InputTranscription.Text + " ")
			marcas = append(marcas, fmt.Sprintf("  %5d ms  %q", ms, q.ServerContent.InputTranscription.Text))
			quando = append(quando, ms)
			textos = append(textos, strings.ToLower(acum.String()))
			mu.Unlock()
		}
	}()
	const bloco = 640 // 20 ms
	rms := func(b []byte) float64 {
		var s float64
		for i := 0; i+1 < len(b); i += 2 {
			v := float64(int16(uint16(b[i]) | uint16(b[i+1])<<8))
			s += v * v
		}
		return math.Sqrt(s / float64(len(b)/2))
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	mu.Lock()
	inicio = time.Now()
	mu.Unlock()
	manda(map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}})
	fatia, cortes := 0, []int{}
	for o := 0; o < len(pcm); o += bloco {
		b := pcm[o:min(o+bloco, len(pcm))]
		manda(map[string]any{"realtimeInput": map[string]any{"audio": map[string]string{
			"data": base64.StdEncoding.EncodeToString(b), "mimeType": transcribe.MimePCM}}})
		fatia += 20
		// Corta num vale (bloco quase mudo) depois do mínimo, ou à força no teto.
		if (fatia >= minMs && rms(b) < 250) || fatia >= maxMs {
			manda(map[string]any{"realtimeInput": map[string]any{"activityEnd": map[string]any{}}})
			manda(map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}})
			cortes = append(cortes, o/32)
			fatia = 0
		}
		<-tick.C
	}
	manda(map[string]any{"realtimeInput": map[string]any{"activityEnd": map[string]any{}}})
	time.Sleep(3 * time.Second)
	mu.Lock()
	defer mu.Unlock()
	t.Logf("%s (fatia %d a %d ms), cortes em %v\n%s", tok.Servido, minMs, maxMs, cortes, strings.Join(marcas, "\n"))
	var at strings.Builder
	for _, w := range palavras {
		alvo := strings.ToLower(strings.Trim(w.P, ".,!?"))
		achou := int64(-1)
		for i, x := range textos {
			if strings.Contains(x, alvo) {
				achou = quando[i]
				break
			}
		}
		if achou < 0 {
			at.WriteString(" " + w.P + "=?")
			continue
		}
		at.WriteString(fmt.Sprintf(" %s=+%d", w.P, achou-int64(w.F)))
	}
	t.Log("ms depois do fim de cada palavra:" + at.String())
}
