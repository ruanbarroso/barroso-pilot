package agente

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// hostPainel é o hostFalso com a extensão host.Painel.
type hostPainel struct {
	*hostFalso
	ctl     chan host.Controle
	mu2     sync.Mutex
	baloes  map[string]string
	mudo    bool
	rotulos []string
}

func (h *hostPainel) Controles() <-chan host.Controle { return h.ctl }
func (h *hostPainel) Balao(chave, texto string) {
	h.mu2.Lock()
	defer h.mu2.Unlock()
	if texto == "" {
		delete(h.baloes, chave)
		return
	}
	h.baloes[chave] = texto
}
func (h *hostPainel) Silenciado(m bool) { h.mu2.Lock(); h.mudo = m; h.mu2.Unlock() }
func (h *hostPainel) balao(chave string) string {
	h.mu2.Lock()
	defer h.mu2.Unlock()
	return h.baloes[chave]
}

type connFalsa struct {
	mu     sync.Mutex
	textos []string
	audio  [][]byte
	fim    chan struct{}
}

func (c *connFalsa) Audio(_ context.Context, p []byte) error {
	c.mu.Lock()
	c.audio = append(c.audio, p)
	c.mu.Unlock()
	return nil
}
func (c *connFalsa) Quadro(context.Context, []byte) error { return nil }
func (c *connFalsa) Texto(_ context.Context, t string) error {
	c.mu.Lock()
	c.textos = append(c.textos, t)
	c.mu.Unlock()
	return nil
}
func (c *connFalsa) Resposta(context.Context, sessao.Chamada, map[string]any, []byte) error {
	return nil
}
func (c *connFalsa) Fechar()              {}
func (c *connFalsa) Fim() <-chan struct{} { return c.fim }
func (c *connFalsa) ultimoTexto() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.textos) == 0 {
		return ""
	}
	return c.textos[len(c.textos)-1]
}

// barraAgora lê o estado da barra com o lock do host falso.
func barraAgora(h *hostFalso) host.Estado {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.barra
}

// rodarRetomar roda laçoRetomar e devolve a função que o encerra e espera.
func rodarRetomar(a *Agente) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { a.laçoRetomar(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func novoComPainel() (*Agente, *hostPainel, *connFalsa) {
	h := &hostPainel{hostFalso: &hostFalso{ev: make(chan host.Evento, 8)}, ctl: make(chan host.Controle, 8), baloes: map[string]string{}}
	a := Novo(Config{Host: h, Modo: politica.Dirige})
	c := &connFalsa{fim: make(chan struct{})}
	a.conn = c
	return a, h, c
}

func TestStopCancelaTarefaERecusaAcoes(t *testing.T) {
	a, h, _ := novoComPainel()
	cancelada := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	a.cancelAcao = func() { cancel(); close(cancelada) }
	a.mu.Unlock()
	// duas ferramentas na fila que ainda não começaram
	a.fila <- clicar()
	a.fila <- clicar()
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Parar})
	select {
	case <-cancelada:
	default:
		t.Fatal("Stop deve cancelar a ação em curso")
	}
	if ctx.Err() == nil {
		t.Fatal("contexto da ação deveria estar cancelado")
	}
	if len(a.fila) != 0 {
		t.Fatalf("Stop deve descartar a fila, sobraram %d", len(a.fila))
	}
	if !a.pausado || a.pausaSuave {
		t.Fatalf("Stop é pausa dura: pausado=%v suave=%v", a.pausado, a.pausaSuave)
	}
	if barraAgora(h.hostFalso) != host.Pausado {
		t.Fatalf("barra = %v", barraAgora(h.hostFalso))
	}
	if r := a.agirSemMarca(context.Background(), clicar()); r["ok"] == true || h.cliques != 0 {
		t.Fatalf("ação depois do Stop deve ser recusada: %v", r)
	}
}

func TestStopNaoRetomaSozinho(t *testing.T) {
	old := RetomaApos
	RetomaApos = 50 * time.Millisecond
	a, _, _ := novoComPainel()
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Parar})
	parar := rodarRetomar(a)
	defer func() { parar(); RetomaApos = old }()
	time.Sleep(1300 * time.Millisecond)
	a.mu.Lock()
	p := a.pausado
	a.mu.Unlock()
	if !p {
		t.Fatal("pausa dura (Stop) não pode terminar sozinha")
	}
}

func TestPausaSuaveRetomaDepoisDeParado(t *testing.T) {
	old := RetomaApos
	RetomaApos = 50 * time.Millisecond
	a, h, c := novoComPainel()
	a.mu.Lock()
	a.agindoAte = time.Now().Add(5 * time.Second)
	a.mu.Unlock()
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "outra"})
	a.mu.Lock()
	p, suave := a.pausado, a.pausaSuave
	a.mu.Unlock()
	if !p || !suave {
		t.Fatalf("usuário assumiu: pausado=%v suave=%v", p, suave)
	}
	parar := rodarRetomar(a)
	defer func() { parar(); RetomaApos = old }()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		a.mu.Lock()
		p = a.pausado
		a.mu.Unlock()
		if !p {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if p {
		t.Fatal("pausa suave deveria acabar depois que o usuário parou")
	}
	if barraAgora(h.hostFalso) != host.Ouvindo {
		t.Fatalf("barra = %v, quer Ouvindo", barraAgora(h.hostFalso))
	}
	if c.ultimoTexto() == "" {
		t.Fatal("o modelo deve ser avisado de que o usuário parou")
	}
}

func TestUsuarioContinuaMexendoAdiaRetomada(t *testing.T) {
	old := RetomaApos
	RetomaApos = 800 * time.Millisecond
	a, _, _ := novoComPainel()
	a.pausarSuave("teste")
	parar := rodarRetomar(a)
	defer func() { parar(); RetomaApos = old }()
	fim := time.Now().Add(2 * time.Second)
	for time.Now().Before(fim) {
		a.ativ.Marcar(politica.Ponteiro, time.Now())
		time.Sleep(100 * time.Millisecond)
	}
	a.mu.Lock()
	p := a.pausado
	a.mu.Unlock()
	if !p {
		t.Fatal("enquanto o usuário mexe, a pausa não pode acabar")
	}
}

func TestTextoDigitadoRetomaEEnviaAoModelo(t *testing.T) {
	a, h, c := novoComPainel()
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Parar})
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Digitado, Texto: "  abra a calculadora  "})
	if c.ultimoTexto() != "abra a calculadora" {
		t.Fatalf("texto enviado = %q", c.ultimoTexto())
	}
	if a.pausado {
		t.Fatal("texto novo retoma depois de um Stop")
	}
	if barraAgora(h.hostFalso) != host.Ouvindo {
		t.Fatalf("barra = %v", barraAgora(h.hostFalso))
	}
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Digitado, Texto: "   "})
	if c.ultimoTexto() != "abra a calculadora" {
		t.Fatal("texto vazio não deve ser enviado")
	}
}

func TestMudoNaoMandaAudioReal(t *testing.T) {
	a, h, c := novoComPainel()
	a.tratarControle(context.Background(), host.Controle{Tipo: host.Silenciar, Ligado: true})
	if !h.mudo {
		t.Fatal("painel deve refletir o mudo")
	}
	alto := make([]byte, 3200)
	for i := 0; i+1 < len(alto); i += 2 {
		alto[i], alto[i+1] = 0xFF, 0x3F // amplitude grande
	}
	a.blocoAudio(alto)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.audio) != 1 {
		t.Fatalf("blocos = %d", len(c.audio))
	}
	for _, b := range c.audio[0] {
		if b != 0 {
			t.Fatal("com o mic mudo só zeros podem sair da máquina")
		}
	}
}

func TestRespostasVãoParaBalaoQuandoHaPainel(t *testing.T) {
	a, h, _ := novoComPainel()
	a.executar(context.Background(), sessao.Chamada{Nome: "say", Args: map[string]any{"text": "Achei o botão azul"}})
	achou := false
	h.mu2.Lock()
	for _, v := range h.baloes {
		if v == "Achei o botão azul" {
			achou = true
		}
	}
	h.mu2.Unlock()
	if !achou {
		t.Fatalf("say deve virar balão: %v", h.baloes)
	}
}

func TestClicarNoPainelNaoEhOUsuarioAssumindo(t *testing.T) {
	// Esc 2x continua parando (dura) mesmo com painel.
	a, _, _ := novoComPainel()
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "escape"})
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "escape"})
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.pausado || a.pausaSuave {
		t.Fatalf("Esc 2x é pausa dura: pausado=%v suave=%v", a.pausado, a.pausaSuave)
	}
}

func TestQuietudePorTipoSeguraRetomada(t *testing.T) {
	old := RetomaApos
	RetomaApos = 50 * time.Millisecond
	a, _, _ := novoComPainel()
	// teclado exige 3 s; mouse e clique usam o padrão (50 ms)
	a.c.Quietude = politica.Quietude{Teclado: 3 * time.Second}
	a.pausarSuave("teste")
	a.tratarEvento(host.Evento{Tipo: host.TeclaDesceu, Tecla: "outra"})
	parar := rodarRetomar(a)
	defer func() { parar(); RetomaApos = old }()
	time.Sleep(1500 * time.Millisecond)
	a.mu.Lock()
	p := a.pausado
	a.mu.Unlock()
	if !p {
		t.Fatal("tecla recente: a quietude do teclado (3 s) ainda não passou")
	}
}

func TestCercaRecusaPrimeiraAcaoDepoisDeReconectar(t *testing.T) {
	a, h, c := novoComPainel()
	a.armarCerca("A conexão com o modelo foi refeita.")
	if !strings.Contains(c.ultimoTexto(), "não repita nada às cegas") {
		t.Fatalf("o modelo deve ser avisado: %q", c.ultimoTexto())
	}
	r := a.agirSemMarca(context.Background(), clicar())
	if r["ok"] == true || r["cerca"] != true || h.cliques != 0 {
		t.Fatalf("a primeira ação com coordenadas deve ser recusada: %v cliques=%d", r, h.cliques)
	}
	a.mu.Lock()
	temQuadro := len(a.quadroResp) > 0
	a.mu.Unlock()
	if !temQuadro {
		t.Fatal("a recusa deve levar a tela atual")
	}
	r = a.agirSemMarca(context.Background(), clicar())
	if r["cerca"] == true {
		t.Fatalf("a cerca vale uma vez só: %v", r)
	}
	if h.cliques != 1 {
		t.Fatalf("a segunda ação deve executar, cliques=%d", h.cliques)
	}
}

func TestCercaNaoSegurarAcaoSemCoordenada(t *testing.T) {
	a, _, _ := novoComPainel()
	a.armarCerca("teste")
	if r := a.recusarPelaCerca("press"); r != nil {
		t.Fatalf("press não usa coordenadas: %v", r)
	}
	if r := a.recusarPelaCerca("click"); r == nil {
		t.Fatal("a cerca deveria continuar armada para o click")
	}
}

func TestCercaExpira(t *testing.T) {
	a, _, _ := novoComPainel()
	a.cerca.Store(time.Now().Add(-2 * cercaValidade).UnixNano())
	if r := a.recusarPelaCerca("click"); r != nil {
		t.Fatalf("cerca velha não pode recusar: %v", r)
	}
}

func TestRetomadaDePausaSuaveArmaCerca(t *testing.T) {
	old := RetomaApos
	RetomaApos = 50 * time.Millisecond
	a, _, c := novoComPainel()
	a.pausarSuave("teste")
	parar := rodarRetomar(a)
	defer func() { parar(); RetomaApos = old }()
	time.Sleep(1300 * time.Millisecond)
	if a.cerca.Load() == 0 {
		t.Fatal("ao retomar, a cerca deve armar")
	}
	if !strings.Contains(c.ultimoTexto(), "não repita nada às cegas") {
		t.Fatalf("aviso = %q", c.ultimoTexto())
	}
}
