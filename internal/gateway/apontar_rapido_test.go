package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// servidorApontar responde por modelo: atraso, status e conteúdo.
func servidorApontar(t *testing.T, cfg map[string]struct {
	atraso time.Duration
	status int
	corpo  string
}) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		c := cfg[req.Model]
		select {
		case <-time.After(c.atraso):
		case <-r.Context().Done():
			return
		}
		if c.status != 0 && c.status != 200 {
			w.WriteHeader(c.status)
			fmt.Fprint(w, `{"error":{"message":"x"}}`)
			return
		}
		b, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": c.corpo}}}})
		w.Write(b)
	}))
}

type cfgM = struct {
	atraso time.Duration
	status int
	corpo  string
}

func TestApontarRapido(t *testing.T) {
	const achou = `{"encontrado":true,"point":[100,200]}`
	const nao = `{"encontrado":false}`
	casos := []struct {
		nome    string
		cfg     map[string]cfgM
		ok      bool
		err     bool
		x       float64
		maxTemp time.Duration
	}{
		{"rápido acerta", map[string]cfgM{ModeloApontarRapido: {0, 200, achou}, ModeloApontar: {3 * time.Second, 200, `{"encontrado":true,"point":[1,1]}`}}, true, false, 200, time.Second},
		{"rápido erra HTTP, preciso responde", map[string]cfgM{ModeloApontarRapido: {0, 429, ""}, ModeloApontar: {100 * time.Millisecond, 200, achou}}, true, false, 200, 2 * time.Second},
		{"rápido lento, preciso ganha no hedge", map[string]cfgM{ModeloApontarRapido: {6 * time.Second, 200, achou}, ModeloApontar: {200 * time.Millisecond, 200, `{"encontrado":true,"point":[5,7]}`}}, true, false, 7, 4 * time.Second},
		{"rápido diz não achei, preciso confirma", map[string]cfgM{ModeloApontarRapido: {0, 200, nao}, ModeloApontar: {100 * time.Millisecond, 200, nao}}, false, false, 0, 2 * time.Second},
		{"rápido diz não achei, preciso acha", map[string]cfgM{ModeloApontarRapido: {0, 200, nao}, ModeloApontar: {100 * time.Millisecond, 200, achou}}, true, false, 200, 2 * time.Second},
		{"ambos falham", map[string]cfgM{ModeloApontarRapido: {0, 500, ""}, ModeloApontar: {0, 500, ""}}, false, true, 0, 2 * time.Second},
		{"preciso falha rápido, rápido lento responde", map[string]cfgM{ModeloApontarRapido: {3 * time.Second, 200, achou}, ModeloApontar: {0, 500, ""}}, true, false, 200, 5 * time.Second},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			srv := servidorApontar(t, c.cfg)
			defer srv.Close()
			cl := Novo(srv.URL, "k")
			t0 := time.Now()
			p, ok, err := cl.ApontarRapido(context.Background(), []byte("x"), "alvo", "")
			d := time.Since(t0)
			if (err != nil) != c.err || ok != c.ok || (ok && p.X != c.x) {
				t.Fatalf("p=%v ok=%v err=%v; quer ok=%v err=%v x=%v", p, ok, err, c.ok, c.err, c.x)
			}
			if d > c.maxTemp {
				t.Fatalf("demorou %v (> %v)", d, c.maxTemp)
			}
		})
	}
}
