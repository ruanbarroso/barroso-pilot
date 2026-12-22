package agente

import (
	"context"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

func (h *hostFalso) apertadas() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.teclas...)
}

func (h *hostFalso) limpezas() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.limpou
}

func (h *hostFalso) ultimoTitulo() (string, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.titulos) == 0 {
		return "", 0
	}
	return h.titulos[len(h.titulos)-1], len(h.titulos)
}

func (a *Agente) estaPausado() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pausado
}

func TestComandoDe(t *testing.T) {
	casos := []struct {
		fala string
		quer comandoLocal
	}{
		{"Para.", cmdParar},
		{"para aí, por favor", cmdParar},
		{"Pare!", cmdParar},
		{"Stop", cmdParar},
		{"Limpa.", cmdLimpar},
		{"limpa a tela", cmdLimpar},
		{"apaga os desenhos", cmdLimpar},
		{"Desfaz.", cmdDesfazer},
		{"desfaz isso aí", cmdDesfazer},
		{"Modo rápido", cmdRapido},
		{"mais devagar", cmdDeliberado},
		{"modo equilibrado", cmdEquilibrado},
		// no meio de uma frase não é ordem
		{"abre o site para mim", cmdNenhum},
		{"para de gravar", cmdNenhum},
		{"clica em limpar filtros", cmdNenhum},
		{"limpa o campo nome", cmdNenhum},
		{"desfaz a troca do nome", cmdNenhum},
		{"para o ticket pendente", cmdNenhum},
		{"", cmdNenhum},
	}
	for _, c := range casos {
		if g := comandoDe(c.fala); g != c.quer {
			t.Errorf("%q: comando %d, queria %d", c.fala, g, c.quer)
		}
	}
}

func TestParaPorVozPausaNaHora(t *testing.T) {
	m := &marcos{}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento})
	a.falaNova()
	t0 := time.Now()
	a.AoParcial("Para.")
	esperar(t, a.estaPausado)
	if d := time.Since(t0); d < assentaComando-50*time.Millisecond || d > assentaComando+400*time.Millisecond {
		t.Fatalf("\"para\" devia valer depois do assentamento (%v); levou %v", assentaComando, d)
	}
	if e := m.de("stop"); len(e) != 1 || e[0]["origem"] != "voz" {
		t.Fatalf("marco stop: %v", e)
	}
	if h.limpezas() == 0 {
		t.Error("parar devia apagar os desenhos")
	}
	// a ação pedida pelo modelo depois do "para" é recusada
	r := a.agirSemMarca(context.Background(), clicar())
	if ok, _ := r["ok"].(bool); ok || len(h.clicados()) != 0 {
		t.Fatalf("depois de \"para\" a ação devia ser recusada: %v", r)
	}
	// a transcrição da própria ordem, que chega depois, não retoma a pausa
	a.aoOuvir("Para.")
	if !a.estaPausado() {
		t.Fatal("a transcrição do próprio \"para\" não pode retomar")
	}
	// a mesma fala não vale duas vezes
	a.AoParcial("Para.")
	a.comandoLocalFim()
	time.Sleep(assentaComando + 150*time.Millisecond)
	if e := m.de("stop"); len(e) != 1 {
		t.Fatalf("a mesma fala parou %d vezes", len(e))
	}
}

func TestParaNoMeioDaFraseNaoPausa(t *testing.T) {
	a, _ := novoTeste()
	a.falaNova()
	a.AoParcial("Para")
	time.Sleep(100 * time.Millisecond)
	a.AoParcial("Para de gravar")
	time.Sleep(assentaComando + 200*time.Millisecond)
	if a.estaPausado() {
		t.Fatal("\"para de gravar\" não é a ordem de parar")
	}
	a.falaNova()
	a.AoParcial("abre o site para")
	a.AoParcial("abre o site para mim")
	a.comandoLocalFim()
	time.Sleep(assentaComando + 200*time.Millisecond)
	if a.estaPausado() {
		t.Fatal("\"para\" no meio da frase não é ordem")
	}
}

func TestFimDaFalaNaoEsperaAssentar(t *testing.T) {
	a, _ := novoTeste()
	a.falaNova()
	a.AoParcial("Para")
	t0 := time.Now()
	a.falaFim()
	a.comandoLocalFim()
	esperar(t, a.estaPausado)
	if d := time.Since(t0); d > 200*time.Millisecond {
		t.Fatalf("com a fala fechada a ordem vale já; levou %v", d)
	}
}

func TestLimpaPorVoz(t *testing.T) {
	m := &marcos{}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento})
	a.falaNova()
	a.AoParcial("Limpa a tela.")
	esperar(t, func() bool { return h.limpezas() == 1 })
	if a.estaPausado() {
		t.Fatal("limpar não pausa")
	}
	if e := m.de("limpou"); len(e) != 1 {
		t.Fatalf("marco limpou: %v", e)
	}
}

func TestDesfazPorVozApertaCtrlZUmaVez(t *testing.T) {
	m := &marcos{}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento})
	a.falaNova()
	a.AoParcial("Desfaz.")
	esperar(t, func() bool { return len(h.apertadas()) == 1 })
	if k := h.apertadas(); k[0] != teclasDesfazer() {
		t.Fatalf("queria %s: %v", teclasDesfazer(), k)
	}
	esperar(t, func() bool { return len(m.de("desfez")) == 1 })
	// o modelo ao vivo ouve o mesmo "desfaz" e pede ctrl+z: não aperta de novo
	r := a.agirSemMarca(context.Background(), sessao.Chamada{ID: "2", Nome: "act", Args: map[string]any{"action": "press", "text": "ctrl+z"}})
	if ja, _ := r["ja_feito"].(bool); !ja || len(h.apertadas()) != 1 {
		t.Fatalf("o ctrl+z do modelo devia ser ja_feito: %v teclas=%v", r, h.apertadas())
	}
	// um segundo pedido do modelo é dele mesmo: vale
	r = a.agirSemMarca(context.Background(), sessao.Chamada{ID: "3", Nome: "act", Args: map[string]any{"action": "press", "text": "ctrl+z"}})
	if ok, _ := r["ok"].(bool); !ok || len(h.apertadas()) != 2 {
		t.Fatalf("o segundo ctrl+z do modelo devia ser apertado: %v teclas=%v", r, h.apertadas())
	}
}

func TestDesfazNaoAgeNoModoGuia(t *testing.T) {
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Guia})
	a.falaNova()
	a.AoParcial("Desfaz.")
	a.comandoLocalFim()
	time.Sleep(200 * time.Millisecond)
	if k := h.apertadas(); len(k) != 0 {
		t.Fatalf("no modo guia o Pilot não aperta teclas: %v", k)
	}
}

func TestComandoPelaTranscricaoDaSessaoSemOuvido(t *testing.T) {
	// sem o ouvido (ou quando ele não entregou o texto), vale o que a sessão
	// ao vivo transcreveu, em pedaços
	a, h := novoTeste()
	a.aoOuvir("Lim")
	a.aoOuvir("pa.")
	esperar(t, func() bool { return h.limpezas() == 1 })
	a.aoOuvir("Para")
	esperar(t, a.estaPausado)
}

func TestVelocidadePorVozEPeloPainel(t *testing.T) {
	m := &marcos{}
	var salvas []Velocidade
	hp := &hostPainel{hostFalso: &hostFalso{ev: make(chan host.Evento, 8)}, ctl: make(chan host.Controle, 4), baloes: map[string]string{}}
	a := Novo(Config{Host: hp, Modo: politica.Dirige, Evento: m.evento, AoMudarVelocidade: func(v Velocidade) { salvas = append(salvas, v) }})
	if a.Velocidade() != Equilibrada {
		t.Fatalf("padrão devia ser Equilibrada: %v", a.Velocidade())
	}
	a.falaNova()
	a.AoParcial("Modo rápido")
	esperar(t, func() bool { return a.Velocidade() == Rapida })
	// o balão sai logo depois de a velocidade ser gravada: espera, não confere já
	esperar(t, func() bool { return hp.balao("velocidade") != "" })
	if hp.balao("velocidade") == "" {
		t.Error("o painel devia avisar a troca de velocidade")
	}
	// o botão do painel cicla: Rápido -> Deliberado -> Equilibrado
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Velocidade})
	if a.Velocidade() != Deliberada {
		t.Fatalf("depois de Rápido vem Deliberado: %v", a.Velocidade())
	}
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Velocidade})
	if a.Velocidade() != Equilibrada {
		t.Fatalf("depois de Deliberado vem Equilibrado: %v", a.Velocidade())
	}
	if len(salvas) != 3 || salvas[0] != Rapida || salvas[1] != Deliberada || salvas[2] != Equilibrada {
		t.Fatalf("a escolha devia ser guardada a cada troca: %v", salvas)
	}
	hp.hostFalso.mu.Lock()
	r := append([]int(nil), hp.hostFalso.ritmos...)
	hp.hostFalso.mu.Unlock()
	if len(r) != 3 || r[0] != 3 || r[1] != 1 || r[2] != 2 {
		t.Fatalf("o painel devia mostrar 3, 1 e 2 barras: %v", r)
	}
	if e := m.de("velocidade"); len(e) != 3 {
		t.Fatalf("marcos de velocidade: %v", e)
	}
}

func TestTituloDe(t *testing.T) {
	casos := map[string]string{
		"abrir ticket pendente":                     "Abrir ticket pendente",
		"  Salvar o formulário.  ":                  "Salvar o formulário",
		"abrir o segundo ticket da coluna pendente": "Abrir o segundo ticket",
		"\"Enviar e-mail\"":                         "Enviar e-mail",
		"":                                          "",
	}
	for e, quer := range casos {
		if g := tituloDe(e); g != quer {
			t.Errorf("%q: %q, queria %q", e, g, quer)
		}
	}
}

func TestTituloDoModeloApareceNaPilulaUmaVezPorTarefa(t *testing.T) {
	m := &marcos{}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento})
	c := clicar()
	c.Args["title"] = "abrir ticket pendente"
	a.agirSemMarca(context.Background(), c)
	if tt, n := h.ultimoTitulo(); tt != "Abrir ticket pendente" || n != 1 {
		t.Fatalf("título na pílula: %q (%d chamadas)", tt, n)
	}
	// ações seguintes sem título (ou com o mesmo) não mexem na pílula
	a.agirSemMarca(context.Background(), clicar())
	c2 := clicar()
	c2.Args["title"] = "Abrir ticket pendente"
	a.agirSemMarca(context.Background(), c2)
	if _, n := h.ultimoTitulo(); n != 1 {
		t.Fatalf("o título devia ser definido uma vez: %d chamadas", n)
	}
	if e := m.de("titulo"); len(e) != 1 || e[0]["texto"] != "Abrir ticket pendente" || e[0]["origem"] != "modelo" {
		t.Fatalf("marco titulo: %v", e)
	}
	// done encerra a tarefa: o título sai
	a.executar(context.Background(), sessao.Chamada{ID: "9", Nome: "done", Args: map[string]any{"summary": "pronto"}})
	if tt, n := h.ultimoTitulo(); tt != "" || n != 2 {
		t.Fatalf("depois de done o título devia sair: %q (%d chamadas)", tt, n)
	}
}

func TestTituloProvisorioDoCliqueAntecipado(t *testing.T) {
	m := &marcos{}
	a, h := agenteMapa(Config{Velocidade: Rapida, Evento: m.evento})
	a.falaNova()
	a.AoParcial("Clica no botão Salvar")
	esperar(t, func() bool { return len(h.clicados()) == 1 })
	esperar(t, func() bool { tt, _ := h.ultimoTitulo(); return tt == "Clicar em Salvar" })
	// o título do modelo ao vivo substitui o provisório
	c := clicarEm("botão Cancelar", 350, 120)
	c.Args["title"] = "Salvar e fechar"
	a.agirSemMarca(context.Background(), c)
	if tt, _ := h.ultimoTitulo(); tt != "Salvar e fechar" {
		t.Fatalf("o título do modelo devia substituir o provisório: %q", tt)
	}
	e := m.de("titulo")
	if len(e) != 2 || e[0]["origem"] != "pilot" || e[1]["origem"] != "modelo" {
		t.Fatalf("marcos de título: %v", e)
	}
	// "para" tira o título
	a.parar("teste")
	if tt, _ := h.ultimoTitulo(); tt != "" {
		t.Fatalf("parar devia tirar o título: %q", tt)
	}
}

func TestBotaoDeOndaEncerraASessao(t *testing.T) {
	m := &marcos{}
	hp := &hostPainel{hostFalso: &hostFalso{ev: make(chan host.Evento, 8)}, ctl: make(chan host.Controle, 4), baloes: map[string]string{}}
	a := Novo(Config{Host: hp, Modo: politica.Dirige, Evento: m.evento})
	fechou := make(chan struct{})
	a.mu.Lock()
	a.fechar = func() { close(fechou) }
	a.mu.Unlock()
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Encerrar})
	select {
	case <-fechou:
	case <-time.After(time.Second):
		t.Fatal("o botão de onda devia encerrar a sessão")
	}
	if e := m.de("encerrou"); len(e) != 1 {
		t.Fatalf("marco encerrou: %v", e)
	}
}

func (h *hostFalso) marcadas() []host.Marca {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]host.Marca(nil), h.marcas...)
}

func TestDrawSublinhadoETique(t *testing.T) {
	m := &marcos{}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento})
	a.w, a.h = 1000, 1000
	r := a.desenhar(sessao.Chamada{Nome: "draw", Args: map[string]any{"shape": "underline", "x": 100.0, "y": 200.0, "x2": 300.0, "y2": 200.0}})
	if ok, _ := r["ok"].(bool); !ok {
		t.Fatalf("underline: %v", r)
	}
	r = a.desenhar(sessao.Chamada{Nome: "draw", Args: map[string]any{"shape": "check", "x": 100.0, "y": 400.0, "text": "Abrir o menu"}})
	if ok, _ := r["ok"].(bool); !ok {
		t.Fatalf("check: %v", r)
	}
	ms := h.marcadas()
	if len(ms) != 2 || ms[0].Tipo != host.Sublinhado || ms[0].X2 <= ms[0].X1 || ms[1].Tipo != host.Tique || ms[1].Texto != "Abrir o menu" {
		t.Fatalf("marcas: %+v", ms)
	}
	if e := m.de("desenho"); len(e) != 2 || e[1]["forma"] != "check" {
		t.Fatalf("marcos de desenho: %v", e)
	}
	if r := a.desenhar(sessao.Chamada{Nome: "draw", Args: map[string]any{"shape": "estrela"}}); r["ok"] != false {
		t.Fatalf("forma desconhecida devia dar erro: %v", r)
	}
	// o X sobre os desenhos apaga tudo
	a.tratarControle(context.Background(), host.Controle{Tipo: host.LimparDesenhos})
	if h.limpezas() != 1 {
		t.Fatal("o X devia apagar os desenhos")
	}
	if e := m.de("limpou"); len(e) != 1 || e[0]["origem"] != "x" {
		t.Fatalf("marco limpou: %v", e)
	}
}
