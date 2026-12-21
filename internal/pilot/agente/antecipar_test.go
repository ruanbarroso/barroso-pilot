package agente

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
)

// mapaTeste: grade 0-1000 numa tela de 1000x1000, então grade = pixel.
func mapaTeste() []mapa.Elemento {
	return []mapa.Elemento{
		{Rotulo: "Salvar", X0: 100, Y0: 100, X1: 200, Y1: 140},                              // centro 150,120
		{Rotulo: "Cancelar", X0: 300, Y0: 100, X1: 400, Y1: 140},                            // centro 350,120
		{Rotulo: "Excluir", X0: 500, Y0: 100, X1: 600, Y1: 140},                             // centro 550,120
		{Rotulo: "zydon #1", Grupo: "Pendente", Ordem: 1, X0: 0, Y0: 300, X1: 200, Y1: 400}, // centro 100,350
		{Rotulo: "zydon #2", Grupo: "Pendente", Ordem: 2, X0: 0, Y0: 420, X1: 200, Y1: 520}, // centro 100,470
	}
}

// agenteMapa devolve um agente que já tem o mapa da tela do hostFalso.
func agenteMapa(c Config) (*Agente, *hostFalso) {
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	c.Host, c.Modo = h, politica.Dirige
	if c.Mapear == nil {
		c.Mapear = func(context.Context, []byte) ([]mapa.Elemento, error) { return mapaTeste(), nil }
	}
	a := Novo(c)
	img, _ := h.Capturar()
	a.ant.es, a.ant.de, a.ant.valido = mapaTeste(), captura.NovaMiniatura(img), true
	a.ant.ultima = a.ant.de
	return a, h
}

func (h *hostFalso) cursores() []cursorVisto {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]cursorVisto(nil), h.curs...)
}

func TestParcialMoveOCursorNoMeioDaFala(t *testing.T) {
	a, h := agenteMapa(Config{})
	a.falaNova()
	a.AoParcial("Clica no")
	a.AoParcial("Clica no botão")
	if n := len(h.cursores()); n != 0 {
		t.Fatalf("sem alvo dito o cursor não se mexe; veio %d", n)
	}
	a.AoParcial("Clica no botão Salvar")
	c := h.cursores()
	if len(c) != 1 || c[0].x != 150 || c[0].y != 120 || !c[0].vis {
		t.Fatalf("queria o cursor em Salvar (150,120): %+v", c)
	}
	// O mesmo alvo com mais texto não move de novo.
	a.AoParcial("Clica no botão Salvar, por favor")
	if n := len(h.cursores()); n != 1 {
		t.Fatalf("o cursor não deve repetir o mesmo alvo; veio %d", n)
	}
}

func TestParcialSegueACorrecaoEFicaNoPrimeiroPasso(t *testing.T) {
	a, h := agenteMapa(Config{})
	a.falaNova()
	a.AoParcial("Clica no botão Cancelar")
	a.AoParcial("Clica no botão Cancelar. Não, o outro, o Salvar")
	c := h.cursores()
	if len(c) != 2 || c[0].x != 350 || c[1].x != 150 {
		t.Fatalf("queria Cancelar e depois Salvar: %+v", c)
	}
	// Pedido de dois passos: o cursor fica no primeiro.
	a.falaNova()
	a.AoParcial("Clica em Excluir e depois em Cancelar")
	c = h.cursores()
	if len(c) != 3 || c[2].x != 550 {
		t.Fatalf("o cursor deve ficar no primeiro passo (Excluir): %+v", c)
	}
	// Fala nova começa do zero: o mesmo alvo da fala anterior move de novo.
	a.falaNova()
	a.AoParcial("clica em Excluir")
	if c = h.cursores(); len(c) != 4 {
		t.Fatalf("fala nova deve apontar de novo: %+v", c)
	}
}

func TestParcialSemMapaValidoNaoAponta(t *testing.T) {
	a, h := agenteMapa(Config{})
	a.ant.valido = false
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	if n := len(h.cursores()); n != 0 {
		t.Fatalf("mapa de tela antiga não pode mover o cursor; veio %d", n)
	}
	// Com ferramenta em curso o cursor é dela.
	a.ant.valido = true
	a.ocupa.Store(true)
	a.AoParcial("Clica no botão Salvar")
	if n := len(h.cursores()); n != 0 {
		t.Fatalf("com ferramenta em curso a fala não move o cursor; veio %d", n)
	}
}

func TestParcialSemRotuloPerguntaAoModelo(t *testing.T) {
	var mu sync.Mutex
	var falas []string
	a, h := agenteMapa(Config{Decidir: func(_ context.Context, fala string, es []mapa.Elemento) (int, error) {
		mu.Lock()
		falas = append(falas, fala)
		mu.Unlock()
		if fala == "apaga isso aí" {
			return 2, nil
		}
		return -1, nil
	}})
	a.falaNova()
	a.AoParcial("apaga")
	a.AoParcial("apaga isso")
	a.AoParcial("apaga isso aí")
	espera := time.Now().Add(2 * time.Second)
	for len(h.cursores()) == 0 && time.Now().Before(espera) {
		time.Sleep(5 * time.Millisecond)
	}
	c := h.cursores()
	if len(c) != 1 || c[0].x != 550 {
		t.Fatalf("queria o cursor em Excluir (550,120) pela decisão: %+v", c)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(falas) == 0 || falas[len(falas)-1] != "apaga isso aí" {
		t.Fatalf("a última decisão deve usar o texto mais novo: %q", falas)
	}
	if falas[0] == "apaga" {
		t.Fatalf("uma palavra só não justifica chamada: %q", falas)
	}
}

func TestDecisaoAtrasadaDeFalaAntigaEDescartada(t *testing.T) {
	solta := make(chan struct{})
	a, h := agenteMapa(Config{Decidir: func(context.Context, string, []mapa.Elemento) (int, error) {
		<-solta
		return 2, nil
	}})
	a.falaNova()
	a.AoParcial("apaga isso aí")
	a.falaNova() // o usuário começou outra fala antes de a decisão voltar
	close(solta)
	time.Sleep(50 * time.Millisecond)
	if n := len(h.cursores()); n != 0 {
		t.Fatalf("decisão de fala antiga não pode mover o cursor; veio %d", n)
	}
}

func TestCliquePeloMapaNaoChamaOLocalizador(t *testing.T) {
	chamou := false
	a, _ := agenteMapa(Config{Localizar: func(context.Context, []byte, string, string) (float64, float64, bool, error) {
		chamou = true
		return 900, 900, true, nil
	}})
	x, y := 160, 110 // o modelo ao vivo mirou perto, não no centro
	if e := a.refinarAlvo(context.Background(), "click", map[string]any{"what": "botão Salvar", "x": 160.0, "y": 110.0}, &x, &y); e != "" {
		t.Fatal(e)
	}
	if chamou || x != 150 || y != 120 {
		t.Fatalf("o mapa devia resolver sem localizador: chamou=%v x=%d y=%d", chamou, x, y)
	}
	// Descrição que o mapa não entende e sem outra evidência: localizador.
	x, y = 160, 110
	a.refinarAlvo(context.Background(), "click", map[string]any{"what": "ícone de engrenagem ao lado do Salvar", "x": 160.0, "y": 110.0}, &x, &y)
	if !chamou || x != 900 {
		t.Fatalf("sem evidência no mapa quem resolve é o localizador: chamou=%v x=%d", chamou, x)
	}
}

func TestCliquePeloMapaExigeDuasEvidencias(t *testing.T) {
	a, _ := agenteMapa(Config{})
	img, _ := a.c.Host.Capturar()
	mini := captura.NovaMiniatura(img)
	// Só a coordenada do modelo ao vivo: não basta.
	if _, _, _, ok := a.alvoNoMapa(context.Background(), mini, "aquele ali de cima", 150, 120); ok {
		t.Fatal("a coordenada sozinha não pode decidir o alvo")
	}
	// A fala já tinha apontado o mesmo elemento que está sob a coordenada.
	a.falaNova()
	a.AoParcial("clica em salvar")
	x, y, origem, ok := a.alvoNoMapa(context.Background(), mini, "aquele ali de cima", 160, 110)
	if !ok || x != 150 || y != 120 {
		t.Fatalf("fala + coordenada deviam bastar: ok=%v (%d,%d) %s", ok, x, y, origem)
	}
	// Fala apontou um, coordenada caiu em outro: não decide.
	if _, _, _, ok := a.alvoNoMapa(context.Background(), mini, "aquele ali de cima", 350, 120); ok {
		t.Fatal("fala e coordenada discordam: não pode decidir")
	}
	// Mapa de outra tela não vale.
	outra := captura.Miniatura{W: mini.W, H: mini.H, Pix: make([]uint8, len(mini.Pix))}
	for i := range outra.Pix {
		outra.Pix[i] = 200
	}
	if _, _, _, ok := a.alvoNoMapa(context.Background(), outra, "botão Salvar", 150, 120); ok {
		t.Fatal("mapa de outra tela não pode resolver o clique")
	}
}

func TestCliquePeloMapaComDecisaoQueConcordaComACoordenada(t *testing.T) {
	a, _ := agenteMapa(Config{Decidir: func(_ context.Context, fala string, _ []mapa.Elemento) (int, error) {
		if fala == "o de apagar" {
			return 2, nil
		}
		return -1, errors.New("fora do teste")
	}})
	img, _ := a.c.Host.Capturar()
	mini := captura.NovaMiniatura(img)
	x, y, _, ok := a.alvoNoMapa(context.Background(), mini, "o de apagar", 560, 130)
	if !ok || x != 550 || y != 120 {
		t.Fatalf("decisão + coordenada no mesmo elemento deviam bastar: ok=%v (%d,%d)", ok, x, y)
	}
	if _, _, _, ok := a.alvoNoMapa(context.Background(), mini, "o de apagar", 150, 120); ok {
		t.Fatal("decisão e coordenada discordam: não pode decidir")
	}
}

func TestLaçoMapaPedeUmaVezPorTela(t *testing.T) {
	var n atomic.Int32
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Mapear: func(context.Context, []byte) ([]mapa.Elemento, error) {
		n.Add(1)
		return mapaTeste(), nil
	}})
	a.mu.Lock()
	a.falouEm = time.Now() // sessão ativa: intervalos curtos
	a.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	fim := make(chan struct{})
	go func() { a.laçoMapa(ctx); close(fim) }()
	time.Sleep(1500 * time.Millisecond)
	cancel()
	<-fim
	a.wg.Wait()
	if v := n.Load(); v != 1 {
		t.Fatalf("tela parada deve ser mapeada uma vez; foram %d", v)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ant.valido || len(a.ant.es) != 5 {
		t.Fatalf("mapa devia estar válido: valido=%v n=%d", a.ant.valido, len(a.ant.es))
	}
}

func TestLaçoMapaComErroNaoMartela(t *testing.T) {
	var n atomic.Int32
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Mapear: func(context.Context, []byte) ([]mapa.Elemento, error) {
		n.Add(1)
		return nil, errors.New("503")
	}})
	a.mu.Lock()
	a.falouEm = time.Now()
	a.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	fim := make(chan struct{})
	go func() { a.laçoMapa(ctx); close(fim) }()
	time.Sleep(2 * time.Second)
	cancel()
	<-fim
	a.wg.Wait()
	if v := n.Load(); v != 1 {
		t.Fatalf("erro do gateway não pode virar um pedido por tique; foram %d em 2 s", v)
	}
}
