package agente

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

func (h *hostFalso) clicados() [][2]int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([][2]int(nil), h.clks...)
}

func clicarEm(what string, x, y float64) sessao.Chamada {
	return sessao.Chamada{ID: "1", Nome: "act", Args: map[string]any{"action": "click", "x": x, "y": y, "what": what}}
}

// semClique espera um tempo maior que qualquer assentamento e confere que
// nada foi clicado.
func semClique(t *testing.T, h *hostFalso, porque string) {
	t.Helper()
	time.Sleep(cliqueCresce + 250*time.Millisecond)
	if c := h.clicados(); len(c) != 0 {
		t.Fatalf("%s: não devia clicar, clicou em %v", porque, c)
	}
}

func TestCliqueAntecipadoSaiNoMeioDaFala(t *testing.T) {
	m := &marcos{}
	a, h := agenteMapa(Config{Velocidade: Rapida, Evento: m.evento})
	a.falaNova()
	t0 := time.Now()
	a.AoParcial("Clica no botão")
	a.AoParcial("Clica no botão Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 1 })
	if d := time.Since(t0); d > 600*time.Millisecond {
		t.Fatalf("o clique devia sair em ~150 ms; levou %v", d)
	}
	if c := h.clicados(); c[0] != [2]int{150, 120} {
		t.Fatalf("queria o clique em Salvar (150,120): %v", c)
	}
	esperar(t, func() bool { return len(m.de("clique_antecipado")) == 1 })
	if cl := m.de("clique"); len(cl) != 1 || cl[0]["origem"] != "ouvido" {
		t.Fatalf("o marco do clique devia dizer que veio do ouvido: %v", cl)
	}
	// O mesmo texto de novo (ou com mais palavras) não clica outra vez.
	a.AoParcial("Clica no botão Salvar, por favor")
	time.Sleep(400 * time.Millisecond)
	if n := len(h.clicados()); n != 1 {
		t.Fatalf("clicou %d vezes no mesmo pedido", n)
	}
}

func TestCliqueAntecipadoEncadeiaOsPassosDaMesmaFala(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Clica no botão Salvar e depois abre o segundo ticket da coluna Pendente")
	esperar(t, func() bool { return len(h.clicados()) == 2 })
	c := h.clicados()
	if c[0] != [2]int{150, 120} || c[1] != [2]int{100, 470} {
		t.Fatalf("queria Salvar e depois o 2º ticket de Pendente: %v", c)
	}
}

func TestCliqueAntecipadoEsperaACorrecao(t *testing.T) {
	a, h := agenteMapa(Config{}) // Equilibrada: 350 ms de assentamento
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	time.Sleep(100 * time.Millisecond)
	a.AoParcial("Clica no botão Salvar. Não,")
	time.Sleep(400 * time.Millisecond)
	if c := h.clicados(); len(c) != 0 {
		t.Fatalf("o usuário começou a se corrigir: não devia clicar em %v", c)
	}
	a.AoParcial("Clica no botão Salvar. Não, o segundo ticket da coluna Pendente")
	esperar(t, func() bool { return len(h.clicados()) == 1 })
	if c := h.clicados(); c[0] != [2]int{100, 470} {
		t.Fatalf("queria só o alvo corrigido (100,470): %v", c)
	}
}

func TestCliqueAntecipadoNaoValeParaAlvoArriscadoNemPergunta(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Clica no botão Excluir")
	semClique(t, h, "rótulo arriscado")
	if c := h.cursores(); len(c) != 1 || c[0].x != 550 {
		t.Fatalf("o cursor devia ir para Excluir mesmo sem clicar: %+v", c)
	}
	a.falaNova()
	a.AoParcial("Onde fica o botão Salvar")
	semClique(t, h, "pergunta")
	a.falaNova()
	a.AoParcial("Clica no Salvar do segundo ticket")
	semClique(t, h, "o alvo ainda está sendo dito")
}

func TestCliqueAntecipadoRespeitaPausaEVelocidade(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.parar("teste")
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	semClique(t, h, "pausado")

	a, h = agenteMapa(Config{Velocidade: Deliberada})
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	semClique(t, h, "velocidade deliberada")
	a.DefinirVelocidade(Rapida)
	a.AoParcial("Clica no botão Salvar agora")
	esperar(t, func() bool { return len(h.clicados()) == 1 })
}

func TestCliqueAntecipadoHerdaOPedidoDaFalaAnterior(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Clica no botão Excluir") // arriscado: fica com o modelo ao vivo
	time.Sleep(300 * time.Millisecond)
	a.falaNova() // a pausa fechou a fala; a correção chega como fala nova
	a.AoParcial("Não, o outro, o Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 1 })
	if c := h.clicados(); c[0] != [2]int{150, 120} {
		t.Fatalf("queria Salvar: %v", c)
	}
	// Sem pedido de clique antes, a mesma frase não clica.
	a, h = agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Não, o outro, o Salvar")
	semClique(t, h, "fala sem verbo e sem pedido anterior")
}

func TestModeloPedeCliqueJaFeitoENaoClicaDeNovo(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 1 && !a.ocupa.Load() })
	r := a.executar(context.Background(), clicarEm("botão Salvar", 150, 120))
	if ok, _ := r["ok"].(bool); !ok || r["ja_feito"] != true {
		t.Fatalf("queria ja_feito: %v", r)
	}
	if n := len(h.clicados()); n != 1 {
		t.Fatalf("clicou de novo: %d cliques", n)
	}
	// O mesmo pedido outra vez, sem o usuário ter falado de novo, é o modelo
	// confuso: continua já feito.
	r = a.executar(context.Background(), clicarEm("botão Salvar", 150, 120))
	if r["ja_feito"] != true || len(h.clicados()) != 1 {
		t.Fatalf("pedido repetido na mesma fala devia continuar já feito: %v cliques=%d", r, len(h.clicados()))
	}
	// Depois de o usuário falar de novo, o mesmo pedido é pedido novo: clica.
	a.falaNova()
	r = a.executar(context.Background(), clicarEm("botão Salvar", 150, 120))
	if ok, _ := r["ok"].(bool); !ok || r["ja_feito"] == true || len(h.clicados()) != 2 {
		t.Fatalf("o segundo pedido devia clicar: %v cliques=%d", r, len(h.clicados()))
	}
}

func TestModeloPedeOutroAlvoDepoisDeCliqueAntecipado(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 1 && !a.ocupa.Load() })
	// Alvo que não está no mapa da tela atual: o modelo ainda não viu o que
	// já foi feito. Avisa uma vez, sem clicar.
	r := a.executar(context.Background(), clicarEm("menu Arquivo", 900, 900))
	if ok, _ := r["ok"].(bool); ok || r["ja_feito"] != true || len(h.clicados()) != 1 {
		t.Fatalf("devia segurar e avisar: %v cliques=%d", r, len(h.clicados()))
	}
	r = a.executar(context.Background(), clicarEm("menu Arquivo", 900, 900))
	if ok, _ := r["ok"].(bool); !ok || len(h.clicados()) != 2 {
		t.Fatalf("avisado, o pedido seguinte clica: %v cliques=%d", r, len(h.clicados()))
	}

	// Alvo que está no mapa da tela atual é o passo seguinte: clica direto.
	a, h = agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 1 && !a.ocupa.Load() })
	r = a.executar(context.Background(), clicarEm("botão Cancelar", 350, 120))
	if ok, _ := r["ok"].(bool); !ok || len(h.clicados()) != 2 {
		t.Fatalf("passo seguinte devia clicar: %v cliques=%d", r, len(h.clicados()))
	}
}

func TestCliqueAntecipadoCedeAoModeloQueJaEstaAgindo(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Rapida})
	a.falaNova()
	r := a.executar(context.Background(), clicarEm("menu Arquivo", 900, 900))
	if ok, _ := r["ok"].(bool); !ok || len(h.clicados()) != 1 {
		t.Fatalf("o clique do modelo devia valer: %v", r)
	}
	a.AoParcial("Clica no botão Salvar")
	time.Sleep(cliqueCresce)
	if n := len(h.clicados()); n != 1 {
		t.Fatalf("o modelo ao vivo já está agindo nesta fala: o ouvido não clica; cliques=%d", n)
	}
	// Na fala seguinte, com o modelo parado, volta a valer.
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 2 })
}

func TestCliqueDoModeloSeguradoDuranteACorrecao(t *testing.T) {
	a, h := agenteMapa(Config{Velocidade: Deliberada})
	a.falaNova()
	a.AoParcial("Clica no botão Cancelar")
	a.falaFim()
	a.falaNova()
	a.AoParcial("Não, o outro,")
	// O modelo ao vivo fechou o turno na pausa e pede o alvo desdito.
	r := a.executar(context.Background(), clicarEm("botão Cancelar", 350, 120))
	if ok, _ := r["ok"].(bool); ok || len(h.clicados()) != 0 {
		t.Fatalf("o usuário está se corrigindo: não devia clicar em Cancelar: %v", r)
	}
	a.AoParcial("Não, o outro, o Salvar")
	a.falaFim()
	r = a.executar(context.Background(), clicarEm("botão Salvar", 150, 120))
	if ok, _ := r["ok"].(bool); !ok || len(h.clicados()) != 1 || h.clicados()[0] != [2]int{150, 120} {
		t.Fatalf("o alvo corrigido devia ser clicado: %v %v", r, h.clicados())
	}
}

func TestVelocidadeDe(t *testing.T) {
	casos := map[string]Velocidade{"": Equilibrada, "balanced": Equilibrada, "Fast": Rapida, "rápido": Rapida, "deliberate": Deliberada, "Deliberado": Deliberada, "xyz": Equilibrada}
	for s, quer := range casos {
		if got := VelocidadeDe(s); got != quer {
			t.Errorf("VelocidadeDe(%q)=%v, queria %v", s, got, quer)
		}
	}
}

func TestMapaLentoGanhaPedidoReserva(t *testing.T) {
	var n atomic.Int32
	a, _ := agenteMapa(Config{})
	a.c.Mapear = func(ctx context.Context, jpg []byte) ([]mapa.Elemento, error) {
		if n.Add(1) == 1 { // o primeiro pedido trava
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return mapaTeste(), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), mapaReserva+3*time.Second)
	defer cancel()
	t0 := time.Now()
	es, err := a.mapearComReserva(ctx, []byte{1})
	if err != nil || len(es) == 0 {
		t.Fatalf("o pedido reserva devia responder: %v", err)
	}
	if d := time.Since(t0); d < mapaReserva || d > mapaReserva+time.Second {
		t.Fatalf("a reserva devia sair em %v; levou %v", mapaReserva, d)
	}
	// Erro rápido não dispara a reserva: um pedido só.
	n.Store(0)
	a.c.Mapear = func(ctx context.Context, jpg []byte) ([]mapa.Elemento, error) {
		n.Add(1)
		return nil, errors.New("503")
	}
	if _, err := a.mapearComReserva(context.Background(), []byte{1}); err == nil || n.Load() != 1 {
		t.Fatalf("erro do gateway devia voltar sem novo pedido: %v n=%d", err, n.Load())
	}
}
