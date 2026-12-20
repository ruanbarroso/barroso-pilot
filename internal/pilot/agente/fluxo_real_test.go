package agente

import (
	"context"
	"encoding/json"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// telaReativa troca de cena quando o clique cai no alvo esperado do passo atual.
type telaReativa struct {
	hostFalso
	mu2    sync.Mutex
	cenas  map[string]*image.RGBA
	atual  string
	passos []passoFluxo
	i      int
	marcos []marcoFluxo
	t0     time.Time
}

type passoFluxo struct {
	nome    string
	cena    string  // cena em que o passo vale
	x, y    float64 // alvo em pixels
	proxima string  // cena depois do clique certo
}

type marcoFluxo struct {
	passo string
	ok    bool
	em    time.Duration
	x, y  int
}

func (h *telaReativa) Tamanho() (int, int) { return 1280, 720 }
func (h *telaReativa) Capturar() (*image.RGBA, error) {
	h.mu2.Lock()
	defer h.mu2.Unlock()
	im := h.cenas[h.atual]
	c := image.NewRGBA(im.Bounds())
	draw.Draw(c, c.Bounds(), im, image.Point{}, draw.Src)
	return c, nil
}
func (h *telaReativa) Mover(x, y int) error {
	h.hostFalso.mu.Lock()
	h.px, h.py = x, y
	h.hostFalso.mu.Unlock()
	return nil
}
func (h *telaReativa) Clicar(x, y int, b host.Botao, n int) error {
	_ = h.Mover(x, y)
	h.mu2.Lock()
	defer h.mu2.Unlock()
	if h.i >= len(h.passos) {
		return nil
	}
	p := h.passos[h.i]
	ok := h.atual == p.cena && math.Hypot(float64(x)-p.x, float64(y)-p.y) < 28
	h.marcos = append(h.marcos, marcoFluxo{p.nome, ok, time.Since(h.t0), x, y})
	if ok {
		h.atual = p.proxima
		h.i++
	}
	return nil
}

func carregarJPG(t *testing.T, f string) *image.RGBA {
	fh, err := os.Open(f)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	im, err := jpeg.Decode(fh)
	if err != nil {
		t.Fatal(err)
	}
	r := image.NewRGBA(im.Bounds())
	draw.Draw(r, r.Bounds(), im, im.Bounds().Min, draw.Src)
	return r
}

// TestRealFluxo: pedido composto de 4 cliques em 3 telas sintéticas, com o
// Live e o localizador reais. Opt-in: PILOT_FLUXO=1 (usa /tmp/bench e /tmp/.bkk).
func TestRealFluxo(t *testing.T) {
	if os.Getenv("PILOT_FLUXO") == "" {
		t.Skip("PILOT_FLUXO não definido")
	}
	var gt []struct {
		Img   string
		Alvos []struct {
			Q    string
			X, Y float64
		}
	}
	b, _ := os.ReadFile("/tmp/bench/gt.json")
	if err := json.Unmarshal(b, &gt); err != nil {
		t.Fatal(err)
	}
	pos := func(cena int, q string) (float64, float64) {
		for _, a := range gt[cena].Alvos {
			if a.Q == q {
				return a.X * 1.28, a.Y * 0.72
			}
		}
		t.Fatalf("alvo %q não existe na cena %d", q, cena)
		return 0, 0
	}
	cenas := map[string]*image.RGBA{"botoes": carregarJPG(t, "/tmp/bench/c0.jpg"), "board": carregarJPG(t, "/tmp/bench/c2.jpg"), "form": carregarJPG(t, "/tmp/bench/c3.jpg")}
	x1, y1 := pos(0, "a aba Tickets na barra de abas do navegador")
	x2, y2 := pos(2, "o 2º ticket da coluna Pendente")
	x3, y3 := pos(3, "o campo Nome")
	x4, y4 := pos(3, "o botão Salvar")
	passos := []passoFluxo{
		{"aba Tickets", "botoes", x1, y1, "board"},
		{"2º ticket Pendente", "board", x2, y2, "form"},
		{"campo Nome", "form", x3, y3, "form"},
		{"botão Salvar", "form", x4, y4, "form"},
	}
	chave, _ := os.ReadFile("/tmp/.bkk")
	k := strings.TrimSpace(string(chave))
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", k)
	loc := func(ctx context.Context, jpg []byte, alvo, contexto string) (float64, float64, bool, error) {
		p, ok, err := gw.ApontarRapido(ctx, jpg, alvo, contexto)
		return p.X, p.Y, ok, err
	}
	pedido := os.Getenv("PILOT_PEDIDO")
	if pedido == "" {
		pedido = "Clica na aba Tickets, depois abre o segundo ticket da coluna Pendente, clica no campo Nome e por fim no botão Salvar."
	}
	h := &telaReativa{hostFalso: hostFalso{ev: make(chan host.Evento, 8)}, cenas: cenas, atual: "botoes", passos: passos}
	var mu sync.Mutex
	var logs strings.Builder
	sc := sessao.Config{Chave: k, Modelo: "barroso-live", Instrucao: ferramentas.Instrucao, Ferramentas: ferramentas.Declaracoes()}
	ag := Novo(Config{Localizar: loc, Host: h, Modo: politica.Dirige,
		Log: writerFunc(func(p []byte) { mu.Lock(); logs.Write(p); mu.Unlock() }),
		Abrir: func(ctx context.Context, ev sessao.Eventos, handle string) (Conn, error) {
			s, err := sessao.Abrir(ctx, sc, ev)
			if err != nil {
				return nil, err
			}
			go func() {
				time.Sleep(1500 * time.Millisecond)
				h.t0 = time.Now()
				_ = s.Texto(ctx, pedido)
			}()
			return s, nil
		}})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	go ag.Run(ctx)
	for ctx.Err() == nil {
		h.mu2.Lock()
		feito := h.i >= len(passos)
		h.mu2.Unlock()
		if feito {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	h.mu2.Lock()
	defer h.mu2.Unlock()
	for _, m := range h.marcos {
		t.Logf("FLUXO %-20s ok=%v em %.1fs clique (%d,%d)", m.passo, m.ok, m.em.Seconds(), m.x, m.y)
	}
	t.Logf("FLUXO passos concluídos %d/%d", h.i, len(passos))
	if os.Getenv("PILOT_LOG") != "" {
		mu.Lock()
		t.Log(logs.String())
		mu.Unlock()
	}
	if h.i < len(passos) {
		t.Fail()
	}
}
