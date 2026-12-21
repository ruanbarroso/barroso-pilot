package agente

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// hostTroca é uma tela lisa que muda de tom a cada clique.
type hostTroca struct {
	hostFalso
	tom atomic.Int32
}

func (h *hostTroca) Capturar() (*image.RGBA, error) {
	im := image.NewRGBA(image.Rect(0, 0, 100, 100))
	v := uint8(h.tom.Load())
	for i := 0; i < len(im.Pix); i += 4 {
		im.Pix[i], im.Pix[i+1], im.Pix[i+2], im.Pix[i+3] = v, v, v, 255
	}
	return im, nil
}

func (h *hostTroca) Clicar(x, y int, b host.Botao, n int) error {
	h.tom.Add(80)
	return h.hostFalso.Clicar(x, y, b, n)
}

func (h *hostTroca) mini() captura.Miniatura {
	im, _ := h.Capturar()
	return captura.NovaMiniatura(im)
}

func novoTroca(c Config) (*Agente, *hostTroca) {
	h := &hostTroca{hostFalso: hostFalso{ev: make(chan host.Evento, 8)}}
	c.Host, c.Modo = h, politica.Dirige
	return Novo(c), h
}

// tomDoJPEG diz de que tela é o JPEG (o tom do pixel central).
func tomDoJPEG(t *testing.T, jpg []byte) int {
	t.Helper()
	im, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatal(err)
	}
	b := im.Bounds()
	r, _, _, _ := color.RGBAModel.Convert(im.At(b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2)).RGBA()
	return int(r >> 8)
}

func perto(a, b int) bool { return a-b < 12 && b-a < 12 }

func TestTelaNovaPedeOMapaNaHoraSemAMira(t *testing.T) {
	var mu sync.Mutex
	var tons []int
	var quando []time.Time
	a, _ := novoTroca(Config{})
	a.c.Mapear = func(_ context.Context, jpg []byte) ([]mapa.Elemento, error) {
		mu.Lock()
		tons = append(tons, tomDoJPEG(t, jpg))
		quando = append(quando, time.Now())
		mu.Unlock()
		return mapaTeste(), nil
	}
	// Sem laçoMapa rodando: quem pede o mapa é a própria ação.
	r := a.agir(context.Background(), sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{"action": "click", "x": 500.0, "y": 500.0}})
	fim := time.Now()
	if r["ok"] != true || r["tela_mudou"] != true {
		t.Fatalf("clique devia mudar a tela: %v", r)
	}
	a.wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if len(tons) != 1 || !perto(tons[0], 80) {
		t.Fatalf("queria UM mapa, da tela nova (tom 80) e sem mira no centro: %v", tons)
	}
	if d := quando[0].Sub(fim); d > 50*time.Millisecond {
		t.Fatalf("o mapa devia sair antes de a ação devolver; saiu %v depois", d)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ant.valido || len(a.ant.es) != 5 {
		t.Fatalf("o mapa da tela nova devia estar valendo: valido=%v n=%d", a.ant.valido, len(a.ant.es))
	}
}

func TestMapaDeTelaVelhaNaoSobrescreveODaNova(t *testing.T) {
	soltaVelho := make(chan struct{})
	a, h := novoTroca(Config{})
	velho := []mapa.Elemento{{Rotulo: "Velho", X0: 0, Y0: 0, X1: 10, Y1: 10}}
	novo := []mapa.Elemento{{Rotulo: "Novo", X0: 0, Y0: 0, X1: 10, Y1: 10}}
	cancelouVelho := make(chan struct{})
	a.c.Mapear = func(ctx context.Context, jpg []byte) ([]mapa.Elemento, error) {
		if perto(tomDoJPEG(t, jpg), 0) {
			select {
			case <-ctx.Done():
				close(cancelouVelho)
				<-soltaVelho
				return velho, nil // um gateway que ignora o cancelamento
			case <-soltaVelho:
				return velho, nil
			}
		}
		return novo, nil
	}
	ctx := context.Background()
	m0 := h.mini()
	_, j0, _ := a.capturar()
	a.pedirMapa(ctx, m0, j0)
	// Pedir de novo a mesma tela não duplica o pedido.
	a.pedirMapa(ctx, m0, j0)
	a.mu.Lock()
	if a.ant.ger != 1 {
		t.Fatalf("mesma tela, um pedido só: geração %d", a.ant.ger)
	}
	a.mu.Unlock()
	h.tom.Store(80)
	m1 := h.mini()
	_, j1, _ := a.capturar()
	a.pedirMapa(ctx, m1, j1)
	select {
	case <-cancelouVelho:
	case <-time.After(time.Second):
		t.Fatal("o pedido da tela velha devia ser cancelado quando a tela troca")
	}
	// Espera o mapa novo e só então deixa o velho responder.
	for i := 0; i < 200; i++ {
		if es := a.mapaDaTela(m1); es != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(soltaVelho)
	a.wg.Wait()
	es := a.mapaDaTela(m1)
	if len(es) != 1 || es[0].Rotulo != "Novo" {
		t.Fatalf("o mapa da tela nova devia ficar: %+v", es)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ant.mapeando || !a.ant.valido {
		t.Fatalf("estado final: mapeando=%v valido=%v", a.ant.mapeando, a.ant.valido)
	}
}

func TestProximoAlvoEProcuradoAntesDoPedido(t *testing.T) {
	var mu sync.Mutex
	var pedidos []string
	a, h := novoTroca(Config{})
	a.c.Localizar = func(_ context.Context, jpg []byte, alvo, _ string) (float64, float64, bool, error) {
		mu.Lock()
		pedidos = append(pedidos, alvo)
		mu.Unlock()
		if !perto(tomDoJPEG(t, jpg), 80) {
			t.Errorf("a procura do próximo alvo tem de ser na tela NOVA, sem mira")
		}
		time.Sleep(120 * time.Millisecond)
		return 700, 300, true, nil
	}
	// 1º clique sem what (não chama o localizador) e com next.
	r := a.agir(context.Background(), sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{
		"action": "click", "x": 500.0, "y": 500.0, "next": "segundo card da coluna Pendente"}})
	if r["ok"] != true {
		t.Fatal(r)
	}
	// O modelo pede o clique seguinte com outras palavras para o mesmo alvo.
	x, y := 10, 10
	t0 := time.Now()
	if e := a.refinarAlvo(context.Background(), "click", map[string]any{"what": "o 2º ticket da coluna Pendente", "x": 10.0, "y": 10.0}, &x, &y); e != "" {
		t.Fatal(e)
	}
	if x != 700 || y != 300 {
		t.Fatalf("queria a posição da procura especulativa (700,300): (%d,%d)", x, y)
	}
	if d := time.Since(t0); d > 200*time.Millisecond {
		t.Fatalf("a procura já estava a caminho; o clique esperou %v", d)
	}
	a.wg.Wait()
	mu.Lock()
	if len(pedidos) != 1 {
		t.Fatalf("o localizador devia ser chamado UMA vez (a especulativa): %q", pedidos)
	}
	mu.Unlock()
	// O cursor do Pilot foi para o alvo previsto.
	c := h.cursores()
	if len(c) == 0 || c[len(c)-1].x != 700 || c[len(c)-1].y != 300 {
		t.Fatalf("o cursor devia ir para o próximo alvo: %+v", c)
	}
	// Outro alvo, ou a mesma descrição em outra tela, não aproveita a procura.
	if a.especulado(h.mini(), "terceiro ticket da coluna Pendente") != nil {
		t.Fatal("alvo diferente não pode usar a procura especulativa")
	}
	h.tom.Store(160)
	if a.especulado(h.mini(), "segundo card da coluna Pendente") != nil {
		t.Fatal("a tela mudou: a procura especulativa não vale mais")
	}
}

func TestProcuraEspeculativaQueFalhaCaiNoLocalizador(t *testing.T) {
	var n atomic.Int32
	a, _ := novoTroca(Config{})
	a.c.Localizar = func(context.Context, []byte, string, string) (float64, float64, bool, error) {
		if n.Add(1) == 1 {
			return 0, 0, false, context.DeadlineExceeded
		}
		return 400, 400, true, nil
	}
	a.agir(context.Background(), sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{"action": "click", "x": 500.0, "y": 500.0, "next": "botão Salvar"}})
	x, y := 10, 10
	if e := a.refinarAlvo(context.Background(), "click", map[string]any{"what": "botão Salvar"}, &x, &y); e != "" {
		t.Fatal(e)
	}
	if x != 400 || n.Load() != 2 {
		t.Fatalf("erro na especulativa: procura de novo. x=%d chamadas=%d", x, n.Load())
	}
}

func TestCliqueFicaComOMapaSeEleChegaAntesDoLocalizador(t *testing.T) {
	soltaMapa := make(chan struct{})
	soltaLoc := make(chan struct{})
	a, h := novoTroca(Config{})
	a.c.Mapear = func(context.Context, []byte) ([]mapa.Elemento, error) {
		<-soltaMapa
		return mapaTeste(), nil
	}
	a.c.Localizar = func(ctx context.Context, _ []byte, _, _ string) (float64, float64, bool, error) {
		select {
		case <-soltaLoc:
		case <-ctx.Done():
		}
		return 900, 900, true, nil
	}
	_, jpg, _ := a.capturar()
	a.pedirMapa(context.Background(), h.mini(), jpg)
	go func() {
		time.Sleep(60 * time.Millisecond)
		close(soltaMapa)
	}()
	x, y := 10, 10
	if e := a.refinarAlvo(context.Background(), "click", map[string]any{"what": "botão Salvar"}, &x, &y); e != "" {
		t.Fatal(e)
	}
	close(soltaLoc)
	if x != 150 || y != 120 {
		t.Fatalf("o mapa chegou primeiro e resolve (150,120): (%d,%d)", x, y)
	}
	a.wg.Wait()
}

// No modo padrão (YOLO) uma ação marcada como de risco sai na hora; antes ela
// ficava 20 s esperando um "sim" (medido no teste de voz "dois": o clique em
// Excluir não saía).
func TestPadraoNaoPedeConfirmacao(t *testing.T) {
	h := &hostTroca{hostFalso: hostFalso{ev: make(chan host.Evento, 8)}}
	a := Novo(Config{Host: h}) // sem Modo: o padrão
	t0 := time.Now()
	r := a.agir(context.Background(), sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{
		"action": "click", "x": 500.0, "y": 500.0, "risk": "apagar", "what": "botão Excluir"}})
	if r["ok"] != true || h.tom.Load() != 80 {
		t.Fatalf("o clique de risco devia sair sem confirmação: %v", r)
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("levou %v: ficou esperando confirmação?", d)
	}
	// No modo cauteloso a mesma ação espera o usuário e, sem resposta, não sai.
	h2 := &hostTroca{hostFalso: hostFalso{ev: make(chan host.Evento, 8)}}
	c := Novo(Config{Host: h2, Modo: politica.Cauteloso, EsperaConfirmacao: 150 * time.Millisecond})
	r = c.agir(context.Background(), sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{
		"action": "click", "x": 500.0, "y": 500.0, "risk": "apagar", "what": "botão Excluir"}})
	if r["negado"] != true || h2.tom.Load() != 0 {
		t.Fatalf("cauteloso sem resposta não clica: %v", r)
	}
}
