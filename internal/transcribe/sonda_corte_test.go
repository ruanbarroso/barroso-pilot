package transcribe_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/transcribe"
)

// TestSondaCorte mede a transcrição "por corte": com a detecção automática de
// atividade desligada, o cliente manda activityStart, o áudio acumulado desde o
// início da fala (de uma vez só) e activityEnd, e cronometra quanto demora a
// transcrição desse trecho. Se for rápido, dá para ter parciais a cada meio
// segundo enquanto o usuário ainda fala.
//
//	PILOT_CORTE=/tmp/fala/longo PILOT_CORTES=1500,3000,4000,6288 \
//	PILOT_MODELOS=gemini-transcribe-live-1 go test ./internal/transcribe -run TestSondaCorte -v
func TestSondaCorte(t *testing.T) {
	base := os.Getenv("PILOT_CORTE")
	if base == "" {
		t.Skip("PILOT_CORTE não definido")
	}
	pcm, err := os.ReadFile(base + ".pcm")
	if err != nil {
		t.Fatal(err)
	}
	var cortes []int
	for _, c := range strings.Split(os.Getenv("PILOT_CORTES"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(c)); err == nil {
			cortes = append(cortes, n)
		}
	}
	if len(cortes) == 0 {
		cortes = []int{1500, 3000, 4000}
	}
	kb, _ := os.ReadFile("/tmp/.bkk")
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", strings.TrimSpace(string(kb)))
	modelos := strings.Split(os.Getenv("PILOT_MODELOS"), ",")
	if os.Getenv("PILOT_MODELOS") == "" {
		modelos = []string{"gemini-transcribe-live-1"}
	}
	for i, m := range modelos {
		if i > 0 {
			time.Sleep(3 * time.Second)
		}
		t.Run(m, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			tok, err := gw.LiveToken(ctx, m)
			if err != nil {
				t.Logf("live-token: %v", err)
				return
			}
			conn, _, err := websocket.Dial(ctx, transcribe.URLDaSessao(tok.Token), nil)
			if err != nil {
				t.Logf("dial: %v", err)
				return
			}
			defer conn.CloseNow()
			conn.SetReadLimit(4 << 20)
			setup := transcribe.MensagemSetup(tok.Servido, "")
			setup["setup"].(map[string]any)["realtimeInputConfig"] = map[string]any{
				"automaticActivityDetection": map[string]any{"disabled": true}}
			manda := func(v any) {
				b, _ := json.Marshal(v)
				if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
					t.Logf("write: %v", err)
				}
			}
			manda(setup)
			if _, raw, err := conn.Read(ctx); err != nil || !strings.Contains(string(raw), "setupComplete") {
				t.Logf("setup: %v %s", err, raw)
				return
			}
			for _, c := range cortes {
				fim := min(c*32, len(pcm))
				t0 := time.Now()
				manda(map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}})
				manda(map[string]any{"realtimeInput": map[string]any{"audio": map[string]string{
					"data": base64.StdEncoding.EncodeToString(pcm[:fim]), "mimeType": transcribe.MimePCM}}})
				manda(map[string]any{"realtimeInput": map[string]any{"activityEnd": map[string]any{}}})
				var texto strings.Builder
				primeira := time.Duration(0)
				for {
					rctx, rc := context.WithTimeout(ctx, 8*time.Second)
					_, raw, err := conn.Read(rctx)
					rc()
					if err != nil {
						t.Logf("corte %d ms: leitura: %v (texto %q)", c, err, texto.String())
						return
					}
					var q struct {
						ServerContent *struct {
							InputTranscription *struct{ Text string } `json:"inputTranscription"`
							TurnComplete       bool                   `json:"turnComplete"`
							GenerationComplete bool                   `json:"generationComplete"`
						} `json:"serverContent"`
					}
					_ = json.Unmarshal(raw, &q)
					if q.ServerContent == nil {
						continue
					}
					if it := q.ServerContent.InputTranscription; it != nil && it.Text != "" {
						if primeira == 0 {
							primeira = time.Since(t0)
						}
						texto.WriteString(it.Text)
					}
					if q.ServerContent.TurnComplete || q.ServerContent.GenerationComplete {
						break
					}
				}
				t.Logf("corte %4d ms: 1ª parcial em %4d ms, fim em %4d ms: %q", c, primeira.Milliseconds(), time.Since(t0).Milliseconds(), texto.String())
				time.Sleep(700 * time.Millisecond)
			}
		})
	}
}
