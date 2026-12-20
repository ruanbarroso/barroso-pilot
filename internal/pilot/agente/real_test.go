package agente

import (
	"context"
	"image"
	"image/draw"
	"image/png"
	"os"
	"strconv"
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

// telaFalsa devolve sempre a mesma imagem e anota onde o agente clicou.
type telaFalsa struct {
	hostFalso
	img    *image.RGBA
	clique chan [2]int
}

func (h *telaFalsa) Tamanho() (int, int) { b := h.img.Bounds(); return b.Dx(), b.Dy() }
func (h *telaFalsa) Capturar() (*image.RGBA, error) {
	c := image.NewRGBA(h.img.Bounds())
	draw.Draw(c, c.Bounds(), h.img, image.Point{}, draw.Src)
	return c, nil
}
func (h *telaFalsa) Clicar(x, y int, b host.Botao, n int) error {
	select {
	case h.clique <- [2]int{x, y}:
	default:
	}
	return nil
}

// TestRealClique roda o agente contra o gateway com uma tela sintética e
// confere onde ele clicou. Opt-in: PILOT_REAL=<tela.png> PILOT_ALVO=x0,y0,x1,y1
// PILOT_PEDIDO="..." PILOT_N=10.
func TestRealClique(t *testing.T) {
	arq := os.Getenv("PILOT_REAL")
	if arq == "" {
		t.Skip("PILOT_REAL não definido")
	}
	var alvo [4]int
	for i, s := range strings.Split(os.Getenv("PILOT_ALVO"), ",") {
		alvo[i], _ = strconv.Atoi(s)
	}
	n, _ := strconv.Atoi(os.Getenv("PILOT_N"))
	if n == 0 {
		n = 5
	}
	f, err := os.Open(arq)
	if err != nil {
		t.Fatal(err)
	}
	pi, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(pi.Bounds())
	draw.Draw(img, img.Bounds(), pi, pi.Bounds().Min, draw.Src)
	kb, _ := os.ReadFile("/tmp/.bkk")
	chave := strings.TrimSpace(string(kb))
	var loc func(ctx context.Context, jpg []byte, alvo, contexto string) (float64, float64, bool, error)
	if os.Getenv("PILOT_LOC") != "nenhum" {
		gw := gateway.Novo("https://keys.barroso.tec.br/v1", chave)
		loc = func(ctx context.Context, jpg []byte, alvo, contexto string) (float64, float64, bool, error) {
			var p gateway.Ponto
			var ok bool
			var err error
			if os.Getenv("PILOT_LOC") == "lento" {
				p, ok, err = gw.Apontar(ctx, gateway.ModeloApontar, jpg, alvo, contexto)
			} else {
				p, ok, err = gw.ApontarRapido(ctx, jpg, alvo, contexto)
			}
			return p.X, p.Y, ok, err
		}
	}
	acertos := 0
	var lats []time.Duration
	for i := 0; i < n; i++ {
		h := &telaFalsa{hostFalso: hostFalso{ev: make(chan host.Evento, 8)}, img: img, clique: make(chan [2]int, 4)}
		var mu sync.Mutex
		var logs strings.Builder
		sc := sessao.Config{Chave: chave, Modelo: "barroso-live", Instrucao: ferramentas.Instrucao, Ferramentas: ferramentas.Declaracoes()}
		var t0 time.Time
		ag := Novo(Config{Localizar: loc, Host: h, Modo: politica.Dirige, Log: writerFunc(func(p []byte) { mu.Lock(); logs.Write(p); mu.Unlock() }),
			Abrir: func(ctx context.Context, ev sessao.Eventos, handle string) (Conn, error) {
				s, err := sessao.Abrir(ctx, sc, ev)
				if err != nil {
					return nil, err
				}
				go func() {
					time.Sleep(1500 * time.Millisecond)
					t0 = time.Now()
					_ = s.Texto(ctx, os.Getenv("PILOT_PEDIDO"))
				}()
				return s, nil
			}})
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		go ag.Run(ctx)
		select {
		case p := <-h.clique:
			ok := p[0] >= alvo[0] && p[0] <= alvo[2] && p[1] >= alvo[1] && p[1] <= alvo[3]
			if ok {
				acertos++
			}
			d := time.Since(t0)
			lats = append(lats, d)
			t.Logf("REAL %d clique em %v dentro=%v pedido->clique %.1fs", i, p, ok, d.Seconds())
		case <-ctx.Done():
			t.Logf("REAL %d sem clique", i)
		}
		cancel()
		time.Sleep(500 * time.Millisecond)
		if os.Getenv("PILOT_LOG") != "" {
			mu.Lock()
			t.Log(logs.String())
			mu.Unlock()
		}
	}
	t.Logf("REAL acertos %d/%d latências %v", acertos, n, lats)
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }
