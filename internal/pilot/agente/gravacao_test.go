package agente

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// marcos junta o que o agente manda para a linha do tempo da gravação.
type marcos struct {
	mu sync.Mutex
	ev []marcoVisto
}

type marcoVisto struct {
	tipo  string
	dados map[string]any
}

func (m *marcos) evento(tipo string, dados map[string]any) {
	m.mu.Lock()
	m.ev = append(m.ev, marcoVisto{tipo, dados})
	m.mu.Unlock()
}

func (m *marcos) de(tipo string) []map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []map[string]any
	for _, e := range m.ev {
		if e.tipo == tipo {
			out = append(out, e.dados)
		}
	}
	return out
}

func TestComandoGravar(t *testing.T) {
	casos := []struct {
		fala      string
		ligar, ok bool
	}{
		{"Para de gravar.", false, true},
		{"pare a gravação, por favor", false, true},
		{"ei, não grava isso", false, true},
		{"desliga a gravação", false, true},
		{"Volta a gravar", true, true},
		{"grava a sessão", true, true},
		{"para de gravar... não, volta a gravar", true, true},
		{"volta a gravar, aliás para de gravar", false, true},
		{"abre o gravador de voz", false, false},
		{"clica em gravar", false, false},
		{"para", false, false},
		{"", false, false},
	}
	for _, c := range casos {
		ligar, ok := comandoGravar(c.fala)
		if ok != c.ok || (ok && ligar != c.ligar) {
			t.Errorf("%q: ligar=%v ok=%v, queria ligar=%v ok=%v", c.fala, ligar, ok, c.ligar, c.ok)
		}
	}
}

func TestGravacaoPorVozEPeloPainel(t *testing.T) {
	var mu sync.Mutex
	var pedidos []bool
	hp := &hostPainel{hostFalso: &hostFalso{ev: make(chan host.Evento, 8)}, ctl: make(chan host.Controle, 4), baloes: map[string]string{}}
	a := Novo(Config{Host: hp, Modo: politica.Dirige, Gravar: func(l bool) {
		mu.Lock()
		pedidos = append(pedidos, l)
		mu.Unlock()
	}})
	ver := func(quer ...bool) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(pedidos) != len(quer) {
			t.Fatalf("pedidos de gravação: %v, queria %v", pedidos, quer)
		}
		for i := range quer {
			if pedidos[i] != quer[i] {
				t.Fatalf("pedidos de gravação: %v, queria %v", pedidos, quer)
			}
		}
	}
	// a transcrição da sessão ao vivo chega em pedaços
	a.aoOuvir("para de ")
	ver()
	a.aoOuvir("gravar")
	ver(false)
	if hp.balao("gravacao") == "" {
		t.Error("o painel devia avisar que a gravação desligou")
	}
	// o mesmo comando não vale de novo no pedaço seguinte
	a.aoOuvir(" por favor")
	ver(false)
	// pelo texto parcial do ouvido: uma vez por fala
	a.falaNova()
	a.AoParcial("volta a")
	a.AoParcial("volta a gravar")
	a.AoParcial("volta a gravar agora")
	ver(false, true)
	// botão do painel
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Gravar, Ligado: false})
	mu.Lock()
	ult := pedidos[len(pedidos)-1]
	mu.Unlock()
	if ult {
		t.Fatal("o botão do painel devia desligar a gravação")
	}
}

func TestSemGravadorComandoNaoFazNada(t *testing.T) {
	a, _ := novoTeste()
	a.aoOuvir("para de gravar")
	a.AoParcial("volta a gravar")
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Gravar, Ligado: true})
}

func TestMarcosDaLinhaDoTempo(t *testing.T) {
	m := &marcos{}
	var mic [][]byte
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento, Audio: func(p []byte) { mic = append(mic, p) }})

	a.aoOuvir("clica em salvar")
	if e := m.de("ouvi"); len(e) != 1 || e[0]["texto"] != "clica em salvar" {
		t.Fatalf("ouvi: %v", e)
	}
	a.aoLegenda("feito")
	if e := m.de("modelo"); len(e) != 1 || e[0]["texto"] != "feito" {
		t.Fatalf("modelo: %v", e)
	}
	a.AoParcial("clica em")
	if e := m.de("parcial"); len(e) != 1 {
		t.Fatalf("o parcial vai para a linha do tempo mesmo sem mapa: %v", e)
	}

	// clique do modelo: registra onde clicou
	res := a.executar(context.Background(), clicar())
	if ok, _ := res["ok"].(bool); !ok {
		t.Fatalf("clique: %v", res)
	}
	e := m.de("clique")
	if len(e) != 1 || e[0]["x"] != 500 || e[0]["y"] != 500 || e[0]["acao"] != "click" || e[0]["origem"] != "modelo" {
		t.Fatalf("clique: %v", e)
	}

	// pausa e Stop
	a.pausarSuave("você mexeu no mouse")
	a.pausarSuave("você mexeu no mouse") // repetida: uma linha só
	a.parar("Stop")
	p := m.de("pausa")
	if len(p) != 2 || p[0]["duro"] != false || p[1]["duro"] != true || p[1]["motivo"] != "Stop" {
		t.Fatalf("pausa: %v", p)
	}
	a.aoOuvir("continua")
	if e := m.de("retomou"); len(e) != 1 {
		t.Fatalf("retomou: %v", e)
	}

	// áudio: o que foi para o modelo; com o microfone mudo, só zeros
	a.blocoAudio([]byte{1, 2, 3, 4})
	a.mudo.Store(true)
	a.blocoAudio([]byte{5, 6, 7, 8})
	if len(mic) != 2 || mic[0][0] != 1 || mic[1][0] != 0 || len(mic[1]) != 4 {
		t.Fatalf("áudio gravado: %v", mic)
	}
}

func TestMarcosDeFerramenta(t *testing.T) {
	m := &marcos{}
	h := &hostFalso{ev: make(chan host.Evento, 8)}
	a := Novo(Config{Host: h, Modo: politica.Dirige, Evento: m.evento})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.laçoFerramentas(ctx)
	a.aoChamar(sessao.Chamada{ID: "9", Nome: "clear", Args: map[string]any{}})
	esperar(t, func() bool { return len(m.de("tool_fim")) == 1 })
	if e := m.de("tool"); len(e) != 1 || e[0]["nome"] != "clear" {
		t.Fatalf("tool: %v", e)
	}
	f := m.de("tool_fim")[0]
	if f["nome"] != "clear" || f["ok"] != true {
		t.Fatalf("tool_fim: %v", f)
	}
	if _, ok := f["ferramenta_ms"].(int64); !ok {
		t.Fatalf("tool_fim sem tempo: %v", f)
	}
}

// esperar aguarda a condição por até 2 s.
func esperar(t *testing.T, cond func() bool) {
	t.Helper()
	for fim := time.Now().Add(2 * time.Second); time.Now().Before(fim); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal("a condição não aconteceu em 2 s")
}
