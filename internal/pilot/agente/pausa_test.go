package agente

import (
	"context"
	"image"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// hostFalso registra o que o agente injeta e devolve um ponteiro programável.
type hostFalso struct {
	mu      sync.Mutex
	px, py  int
	cliques int
	barra   host.Estado
	ev      chan host.Evento
	curs    []cursorVisto
	clks    [][2]int // onde cada clique caiu
	teclas  []string // combinações apertadas
	limpou  int      // chamadas a Limpar
	titulos []string // chamadas a Titulo (host.PainelTitulo)
	ritmos  []int    // chamadas a Ritmo (host.PainelRitmo)
	marcas  []host.Marca
}

func (h *hostFalso) Titulo(t string) { h.mu.Lock(); h.titulos = append(h.titulos, t); h.mu.Unlock() }
func (h *hostFalso) Ritmo(b int, _ string) {
	h.mu.Lock()
	h.ritmos = append(h.ritmos, b)
	h.mu.Unlock()
}

// cursorVisto é uma chamada a Cursor: onde o cursor do Pilot foi mandado.
type cursorVisto struct {
	x, y int
	vis  bool
	em   time.Time
}

func (h *hostFalso) Tamanho() (int, int) { return 1000, 1000 }
func (h *hostFalso) Capturar() (*image.RGBA, error) {
	return image.NewRGBA(image.Rect(0, 0, 100, 100)), nil
}
func (h *hostFalso) Ponteiro() (int, int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.px, h.py, nil
}
func (h *hostFalso) Mover(x, y int) error { return nil }
func (h *hostFalso) Clicar(x, y int, b host.Botao, n int) error {
	h.mu.Lock()
	h.cliques++
	h.clks = append(h.clks, [2]int{x, y})
	h.mu.Unlock()
	return nil
}
func (h *hostFalso) Arrastar(a, b, c, d int) error { return nil }
func (h *hostFalso) Rolar(x, y, dx, dy int) error  { return nil }
func (h *hostFalso) Digitar(string) error          { return nil }
func (h *hostFalso) Teclas(t string) error {
	h.mu.Lock()
	h.teclas = append(h.teclas, t)
	h.mu.Unlock()
	return nil
}
func (h *hostFalso) Abrir(string) error { return nil }
func (h *hostFalso) Cursor(x, y int, vis bool) {
	h.mu.Lock()
	h.curs = append(h.curs, cursorVisto{x, y, vis, time.Now()})
	h.mu.Unlock()
}
func (h *hostFalso) Marcar(m host.Marca)           { h.mu.Lock(); h.marcas = append(h.marcas, m); h.mu.Unlock() }
func (h *hostFalso) Limpar()                       { h.mu.Lock(); h.limpou++; h.mu.Unlock() }
func (h *hostFalso) Barra(e host.Estado, _ string) { h.mu.Lock(); h.barra = e; h.mu.Unlock() }
func (h *hostFalso) Eventos() <-chan host.Evento   { return h.ev }
func (h *hostFalso) Fechar()                       {}

func novoTeste() (*Agente, *hostFalso) {
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	return Novo(Config{Host: h, Modo: politica.Dirige}), h
}

func clicar() sessao.Chamada {
	return sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{"action": "click", "x": 500.0, "y": 500.0, "what": "botão"}}
}

func TestEscDuasVezesPausaERecusaAcao(t *testing.T) {
	a, h := novoTeste()
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "escape"})
	if a.pausado {
		t.Fatal("um Esc só não pausa")
	}
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "escape"})
	if !a.pausado || h.barra != host.Pausado {
		t.Fatalf("Esc 2x deve pausar (pausado=%v barra=%v)", a.pausado, h.barra)
	}
	r := a.agirSemMarca(context.Background(), clicar())
	if ok, _ := r["ok"].(bool); ok || h.cliques != 0 {
		t.Fatalf("ação depois do Esc 2x deve ser recusada: %v cliques=%d", r, h.cliques)
	}
}

func TestMouseDoUsuarioPausa(t *testing.T) {
	a, h := novoTeste()
	a.arb.Esperar(100, 100)
	a.mu.Lock()
	a.agindoAte = time.Now().Add(10 * time.Second)
	a.mu.Unlock()
	h.mu.Lock()
	h.px, h.py = 100, 100
	h.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.laçoMouse(ctx)
	time.Sleep(200 * time.Millisecond)
	if a.pausado {
		t.Fatal("ponteiro onde o agente deixou não pausa")
	}
	h.mu.Lock()
	h.px, h.py = 400, 300
	h.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	a.mu.Lock()
	p := a.pausado
	a.mu.Unlock()
	if !p {
		t.Fatal("mexer no mouse durante a ação deve pausar")
	}
}

func TestTecladoDoUsuarioDuranteAcaoPausa(t *testing.T) {
	a, _ := novoTeste()
	a.mu.Lock()
	a.agindoAte = time.Now().Add(5 * time.Second)
	a.mu.Unlock()
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "outra"})
	if !a.pausado {
		t.Fatal("tecla do usuário durante a ação deve pausar")
	}
}

func TestMouseParadoSemAcaoNaoPausa(t *testing.T) {
	a, h := novoTeste()
	a.arb.Esperar(100, 100)
	h.px, h.py = 700, 700
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.laçoMouse(ctx)
	time.Sleep(250 * time.Millisecond)
	if a.pausado {
		t.Fatal("fora de uma ação o mouse do usuário é livre")
	}
}

// Regressão: o primeiro type da sessão comparava o ponteiro com a referência
// zerada (0,0) e pausava com "você mexeu no mouse" sem o usuário tocar nele.
func TestDigitarSemCliqueAntesNaoPausa(t *testing.T) {
	a, h := novoTeste()
	h.px, h.py = 700, 400
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.laçoMouse(ctx)
	c := sessao.Chamada{ID: "t", Nome: "act", Args: map[string]any{"action": "type", "text": "oi"}}
	r := a.agir(ctx, c)
	time.Sleep(200 * time.Millisecond)
	if r["ok"] != true || a.pausado {
		t.Fatalf("type com o ponteiro parado não pode pausar: %v pausado=%v", r, a.pausado)
	}
}

func TestDisjuntorCortaCliqueRepetido(t *testing.T) {
	a, h := novoTeste()
	for i := 0; i < maxCliquesMesmo; i++ {
		if r := a.agir(context.Background(), clicar()); r["ok"] != true {
			t.Fatalf("clique %d deveria passar: %v", i, r)
		}
	}
	r := a.agir(context.Background(), clicar())
	if r["ok"] == true || r["bloqueado"] != true {
		t.Fatalf("4º clique na mesma região deveria ser bloqueado: %v", r)
	}
	if h.cliques != maxCliquesMesmo {
		t.Fatalf("cliques injetados = %d, quer %d", h.cliques, maxCliquesMesmo)
	}
	// outra região continua liberada; o usuário falar zera o contador.
	outra := sessao.Chamada{ID: "2", Nome: "act", Args: map[string]any{"action": "click", "x": 100.0, "y": 100.0}}
	if r := a.agir(context.Background(), outra); r["ok"] != true {
		t.Fatalf("outra região deveria passar: %v", r)
	}
	a.aoOuvir("tenta de novo")
	if r := a.agir(context.Background(), clicar()); r["ok"] != true {
		t.Fatalf("depois de o usuário falar deveria passar: %v", r)
	}
}

func TestDisjuntorLimiteDeAcoes(t *testing.T) {
	a, _ := novoTeste()
	for i := 0; i < maxAcoesPedido; i++ {
		c := sessao.Chamada{ID: "x", Nome: "act", Args: map[string]any{"action": "click", "x": float64(i * 20 % 1000), "y": float64(i * 37 % 1000)}}
		a.cliquesRec = nil
		if r := a.agir(context.Background(), c); r["ok"] != true {
			t.Fatalf("ação %d: %v", i, r)
		}
	}
	if r := a.agir(context.Background(), clicar()); r["bloqueado"] != true {
		t.Fatalf("deveria bloquear no limite: %v", r)
	}
}
