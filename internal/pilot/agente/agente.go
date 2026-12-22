// Package agente é o laço do Barroso Pilot: ouve o microfone, olha a tela,
// conversa com o modelo ao vivo e executa as ferramentas que ele chama,
// sempre passando pela política (modos, risco, Esc 2x, pausa ao mexer no
// mouse). Não conhece nenhum SO: tudo vem de host.Host.
package agente

import (
	"context"
	"fmt"
	"image"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/tarefas"
)

// Mic entrega PCM s16le 16 kHz mono em blocos.
type Mic interface {
	Iniciar(bloco func([]byte)) error
	Parar()
}

// Conn é a sessão ao vivo (sessao.Sessao).
type Conn interface {
	Audio(ctx context.Context, pcm []byte) error
	Quadro(ctx context.Context, jpeg []byte) error
	Texto(ctx context.Context, t string) error
	// Resposta devolve o resultado da ferramenta; jpeg (opcional) é a tela que
	// o modelo deve ver junto com ele.
	Resposta(ctx context.Context, c sessao.Chamada, r map[string]any, jpeg []byte) error
	Fechar()
	Fim() <-chan struct{}
}

// Config monta o agente.
type Config struct {
	Host  host.Host
	Mic   Mic // nil = sem microfone (só texto)
	Abrir func(ctx context.Context, ev sessao.Eventos, handle string) (Conn, error)
	Modo  politica.Modo
	Log   io.Writer
	// MaxLado é o maior lado, em px, do frame enviado (padrão 1280).
	MaxLado int
	// EsperaConfirmacao é o tempo para o usuário responder (padrão 20 s).
	EsperaConfirmacao time.Duration
	// Localizar acha o centro de `alvo` na captura (JPEG) e devolve a posição
	// na grade 0-1000. ok=false: o alvo não está na tela. nil = usa só a
	// coordenada que o modelo da Live mandou (que errava cards vizinhos).
	Localizar func(ctx context.Context, jpg []byte, alvo, contexto string) (x, y float64, ok bool, err error)
	// Ouvido recebe o áudio de cada fala para transcrever enquanto ela
	// acontece; o texto volta em AoParcial. nil = sem reação no meio da fala.
	Ouvido Ouvido
	// Mapear lista os elementos clicáveis da captura (JPEG). É chamado quando
	// a tela assenta, fora do caminho crítico. nil = sem mapa: sem cursor
	// antecipado, e todo clique passa pelo Localizar.
	Mapear func(ctx context.Context, jpg []byte) ([]mapa.Elemento, error)
	// Decidir escolhe, só com texto, o elemento do mapa que a fala (talvez
	// incompleta) nomeia; -1 = ainda não dá para saber. nil = só casa rótulo
	// dito ao pé da letra.
	Decidir func(ctx context.Context, fala string, es []mapa.Elemento) (int, error)
	// Evento recebe os marcos da sessão (texto parcial, mapa, cursor
	// antecipado...) para a linha do tempo da gravação. Não pode bloquear.
	Evento func(tipo string, dados map[string]any)
	// Audio recebe o áudio do microfone como foi para o modelo (zeros com o
	// microfone silenciado) para a gravação local. Não pode bloquear.
	Audio func(pcm []byte)
	// AudioResposta recebe a voz do modelo (PCM 24 kHz) para a gravação local.
	AudioResposta func(pcm24k []byte)
	// Gravar liga ou desliga a gravação da sessão (botão do painel ou comando
	// de voz). nil = sem gravação.
	Gravar func(ligar bool)
	// Velocidade é o quanto o Pilot espera antes de clicar pelo que ouviu no
	// meio da fala (padrão Equilibrada; Deliberada nunca antecipa o clique).
	Velocidade Velocidade
	// AoMudarVelocidade é chamado quando o usuário troca a velocidade pelo
	// painel ou pela voz, para a escolha ser guardada. Pode ser nil.
	AoMudarVelocidade func(v Velocidade)
	// Quietude é quanto o usuário precisa ficar parado, por tipo de entrada
	// (mouse, teclado, clique), para uma pausa suave acabar. Campo zerado =
	// RetomaApos.
	Quietude politica.Quietude
	// Classificar é uma segunda opinião de risco, de um modelo rápido e
	// separado das regras da política. Opcional (nil = desligado). Roda em
	// paralelo à preparação da ação, só nas que mudam algo. Erro, resposta
	// ilegível ou estouro de RiscoEspera deixam a ação seguir (a falha do
	// classificador não trava o usuário); nivel "alto" pede confirmação.
	Classificar func(ctx context.Context, descricao, app string) (politica.NivelRisco, string, error)
	// RiscoEspera é quanto a ação espera o classificador. 0 = 2s.
	RiscoEspera time.Duration
	// Tarefas guarda a tarefa em curso no disco, para retomar após fechar ou
	// cair. nil desliga a persistência.
	Tarefas *tarefas.Repo
	// QuadrosPorSegundo é o ritmo máximo do vídeo enquanto há atividade
	// (1 a 4). 0 = 1 por segundo. Só vai quadro quando a tela mudou.
	QuadrosPorSegundo float64
	// Apps limita em quais aplicativos o Pilot age (permitidos e negados).
	// Vale só para ações que mudam algo (clique, digitação, atalho...), olhando
	// o app em primeiro plano. Vazio = sem limite.
	Apps politica.Apps
}

// Agente é uma sessão de copiloto.
type Agente struct {
	c Config
	w int // tela em px
	h int

	connMu sync.RWMutex
	conn   Conn
	handle string

	porta Porta
	esc   politica.Esc

	mu         sync.Mutex
	pausado    bool
	agindoAte  time.Time // atividade recente: vigia o mouse até aqui
	ultimaResp time.Time // quando a última resposta de ferramenta foi devolvida (mede o tempo do modelo)
	falouEm    time.Time
	fala       strings.Builder
	legenda    strings.Builder
	cancelAcao context.CancelFunc
	cancelIDs  map[string]context.CancelFunc
	conf       chan int // resposta de confirmação em curso
	confDesde  time.Time
	ultimoEnv  captura.Miniatura
	antesAcao  captura.Miniatura
	envEm      time.Time
	acaoEm     time.Time
	forcar     chan struct{}
	arb        politica.Arbitro

	inj sync.Mutex // segura enquanto o agente injeta entrada
	// vez serializa quem age na tela: a ferramenta do modelo ao vivo ou o
	// clique antecipado pela fala parcial. vel é a Velocidade em uso.
	vez   sync.Mutex
	vel   atomic.Int32
	fila  chan sessao.Chamada
	ocupa atomic.Bool
	wg    sync.WaitGroup

	// semSucesso é verdadeiro quando a última ação mutante foi negada, bloqueada
	// ou falhou e nenhuma ação deu certo depois.
	semSucesso string

	// Disjuntor: cliques recentes (px) e ações desde a última fala do usuário.
	cliquesRec  [][2]int
	acoesPedido int

	// quadroResp é a tela (JPEG) que a ferramenta em curso quer entregar junto
	// com a resposta. Vai dentro do toolResponse, não como vídeo à parte: os dois
	// fluxos são concorrentes e o modelo podia responder antes de ver o quadro.
	quadroResp []byte

	// pn é o painel interativo do host (nil em hosts sem painel).
	pn host.Painel
	// mudo: o usuário silenciou o microfone no painel. Nenhum áudio real sai.
	mudo atomic.Bool
	// pausaSuave: a pausa veio do usuário mexendo no mouse/teclado e termina
	// sozinha depois de um tempo parado; Stop e Esc 2x só terminam por fala
	// ou texto novo.
	pausaSuave bool
	// cerca marca (UnixNano) quando uma reconexão ou pausa armou a cerca de
	// quadro: a próxima ação com coordenadas é recusada uma vez e devolve a tela
	// atual, para o modelo não agir com coordenadas de uma tela que já mudou.
	// Vale por cercaValidade.
	cerca atomic.Int64

	// ativ guarda o último instante de cada tipo de entrada do usuário
	// (ponteiro, teclado, clique) para medir a quietude por tipo.
	ativ     politica.Atividade
	balaoSeq atomic.Int64

	// raiz é o contexto da Run, para o trabalho disparado pela fala parcial.
	raiz context.Context
	// ant é o mapa da tela e o cursor antecipado (antecipar.go).
	ant antecipacao
	// evento é Config.Evento (nil = ninguém ouvindo).
	evento func(tipo string, dados map[string]any)
	// cmdBuf é o fim do que a sessão ao vivo transcreveu, onde os comandos de
	// voz do próprio Pilot são procurados; cmdSeq marca a fala em que um
	// comando já valeu pelo texto parcial.
	cmdBuf string
	cmdSeq int
	// Ordens locais ("para", "limpa", "desfaz"; comandos.go): cmdGer muda a
	// cada texto novo, cmdLocalSeq marca a fala em que uma ordem já valeu,
	// ouviBuf é a fala em curso como a sessão ao vivo a transcreveu.
	cmdGer        int
	cmdLocalSeq   int
	ouviBuf       string
	ouviEm        time.Time
	paradoVozEm   time.Time
	desfezEm      time.Time
	desfezAvisado bool
	// titulo é o título da tarefa em curso mostrado na pílula.
	titulo   string
	tarefaID string // id da tarefa persistida em curso (sob mu)
	// fechar encerra a Run (botão de onda sonora do painel).
	fechar context.CancelFunc
}

// RetomaApos é quanto tempo o usuário precisa ficar parado para uma pausa
// suave acabar.
var RetomaApos = 5 * time.Second

// Novo prepara o agente.
func Novo(c Config) *Agente {
	if c.MaxLado == 0 {
		c.MaxLado = 1280
	}
	if c.EsperaConfirmacao == 0 {
		c.EsperaConfirmacao = 20 * time.Second
	}
	if c.Modo == "" {
		c.Modo = politica.Dirige
	}
	if c.Log == nil {
		c.Log = io.Discard
	}
	a := &Agente{c: c, forcar: make(chan struct{}, 1), fila: make(chan sessao.Chamada, 32), cancelIDs: map[string]context.CancelFunc{}}
	a.w, a.h = c.Host.Tamanho()
	a.pn, _ = c.Host.(host.Painel)
	a.ant.idx, a.ant.cedeuSeq = -1, -1
	a.vel.Store(int32(c.Velocidade))
	a.evento = c.Evento
	return a
}

// marco registra um evento na linha do tempo da gravação.
func (a *Agente) marco(tipo string, dados map[string]any) {
	if a.evento != nil {
		a.evento(tipo, dados)
	}
}

func (a *Agente) logf(f string, args ...any) {
	fmt.Fprintf(a.c.Log, "%s pilot: %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(f, args...))
}

// Run roda a sessão até o contexto acabar.
func (a *Agente) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.mu.Lock()
	a.raiz = ctx
	a.fechar = cancel
	a.mu.Unlock()
	if err := a.abrir(ctx); err != nil {
		return err
	}
	defer func() {
		a.connMu.RLock()
		if a.conn != nil {
			a.conn.Fechar()
		}
		a.connMu.RUnlock()
	}()
	a.ouvindo()
	a.mostrarRitmo()
	if a.c.Mic != nil {
		if err := a.c.Mic.Iniciar(a.blocoAudio); err != nil {
			return fmt.Errorf("microfone: %w", err)
		}
		defer a.c.Mic.Parar()
	}
	fs := []func(context.Context){a.laçoFrames, a.laçoEntrada, a.laçoMouse, a.laçoFerramentas, a.laçoRetomar, a.laçoMapa}
	if a.pn != nil {
		fs = append(fs, a.laçoControles)
	}
	for _, f := range fs {
		a.wg.Add(1)
		go func(f func(context.Context)) { defer a.wg.Done(); f(ctx) }(f)
	}
	go a.vigiar(ctx, cancel)
	<-ctx.Done()
	a.wg.Wait()
	a.pausarTarefa()
	a.limparTitulo()
	a.c.Host.Limpar()
	a.c.Host.Cursor(0, 0, false)
	a.c.Host.Barra(host.Ocioso, "")
	return nil
}

// Encerrar fecha a sessão: a Run devolve nil.
func (a *Agente) Encerrar() {
	a.mu.Lock()
	f := a.fechar
	a.mu.Unlock()
	if f != nil {
		f()
	}
}

// aviso mostra um texto ao usuário: com painel, o rótulo fica curto
// ("Ouvindo", "Trabalhando") e o texto vai num balão; sem painel, na barra.
func (a *Agente) aviso(e host.Estado, texto, chave string) {
	if a.pn != nil {
		a.c.Host.Barra(e, "")
		if texto != "" {
			a.pn.Balao(chave, texto)
		}
		return
	}
	a.c.Host.Barra(e, texto)
}

// ouvindo volta ao estado de espera.
func (a *Agente) ouvindo() {
	if a.pn != nil && a.c.Modo == politica.Dirige {
		a.c.Host.Barra(host.Ouvindo, "")
		return
	}
	a.aviso(host.Ouvindo, a.textoModo(), "modo")
}

// balaoNovo mostra uma resposta silenciosa numa cápsula própria.
func (a *Agente) balaoNovo(texto string) {
	if a.pn != nil {
		a.pn.Balao("r"+strconv.FormatInt(a.balaoSeq.Add(1), 10), texto)
	}
}

func (a *Agente) textoModo() string {
	switch a.c.Modo {
	case politica.Guia:
		return "Barroso Pilot · modo guia: eu mostro, você clica"
	case politica.Simulacao:
		return "Barroso Pilot · modo simulação: eu digo o que faria"
	case politica.Cauteloso:
		return "Barroso Pilot · modo cauteloso: confirmo antes de enviar, apagar ou pagar"
	}
	return "Barroso Pilot · ouvindo"
}

func (a *Agente) conn_() Conn {
	a.connMu.RLock()
	defer a.connMu.RUnlock()
	return a.conn
}

func (a *Agente) abrir(ctx context.Context) error {
	ev := sessao.Eventos{
		OnChamada:      a.aoChamar,
		OnCancelar:     a.aoCancelar,
		OnInterrompido: func() { a.mu.Lock(); a.legenda.Reset(); a.mu.Unlock() },
		OnFala:         a.aoOuvir,
		OnLegenda:      a.aoLegenda,
		OnFimTurno: func() {
			a.mu.Lock()
			a.legenda.Reset()
			a.mu.Unlock()
		},
		OnHandle: func(h string) { a.mu.Lock(); a.handle = h; a.mu.Unlock() },
	}
	if a.c.AudioResposta != nil {
		ev.OnAudio = a.c.AudioResposta
	}
	a.mu.Lock()
	h := a.handle
	a.mu.Unlock()
	var fim func(error)
	ev.OnFim = func(err error) { fim(err) }
	cn, err := a.c.Abrir(ctx, ev, h)
	if err != nil {
		return err
	}
	fim = func(err error) {
		if ctx.Err() != nil {
			return
		}
		a.logf("sessão caiu: %v; reconectando", err)
		a.aviso(host.Erro, "Conexão caiu, reconectando…", "conexao")
		go a.reconectar(ctx)
	}
	a.connMu.Lock()
	a.conn = cn
	a.connMu.Unlock()
	return nil
}

func (a *Agente) reconectar(ctx context.Context) {
	for i := 0; ctx.Err() == nil; i++ {
		espera := time.Duration(math.Min(8000, 350*math.Pow(2, math.Min(float64(i), 5)))) * time.Millisecond
		select {
		case <-ctx.Done():
			return
		case <-time.After(espera):
		}
		if err := a.abrir(ctx); err != nil {
			a.logf("reconexão %d falhou: %v", i+1, err)
			continue
		}
		a.ouvindo()
		a.armarCerca("A conexão com o modelo foi refeita.")
		select {
		case a.forcar <- struct{}{}:
		default:
		}
		return
	}
}

// cercaValidade é por quanto tempo a cerca de quadro fica armada.
const cercaValidade = 30 * time.Second

// avisoCerca é o que o modelo ouve quando a cerca arma: o que ele pediu antes
// pode já ter sido feito e as coordenadas que ele tem podem estar velhas.
const avisoCerca = " Ações pedidas antes podem já ter sido executadas: não repita nada às cegas. Olhe a tela atual e use só coordenadas dela."

// armarCerca liga a cerca de quadro e avisa o modelo (motivo = o que mudou).
func (a *Agente) armarCerca(motivo string) {
	a.cerca.Store(time.Now().UnixNano())
	a.marco("cerca", map[string]any{"motivo": motivo})
	if cn := a.conn_(); cn != nil {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = cn.Texto(c, "[sistema] "+motivo+avisoCerca)
		cancel()
	}
}

// resultadoRisco é a resposta do classificador de risco.
type resultadoRisco struct {
	nivel  politica.NivelRisco
	motivo string
	err    error
}

// classificarRisco dispara o classificador em paralelo. Devolve nil quando não
// há classificador ou a ação não muda nada.
func (a *Agente) classificarRisco(ctx context.Context, verbo, desc string) <-chan resultadoRisco {
	if a.c.Classificar == nil || !politica.AcaoMutante(verbo) {
		return nil
	}
	espera := a.c.RiscoEspera
	if espera <= 0 {
		espera = 2 * time.Second
	}
	ch := make(chan resultadoRisco, 1)
	app := ""
	if h, ok := a.c.Host.(host.AppFrontal); ok {
		if b, n, err := h.AppEmFoco(); err == nil {
			app = n
			if app == "" {
				app = b
			}
		}
	}
	go func() {
		cx, cancel := context.WithTimeout(ctx, espera)
		defer cancel()
		n, m, err := a.c.Classificar(cx, desc, app)
		if err == nil && cx.Err() != nil {
			err = cx.Err() // resposta fora do prazo não vale
		}
		ch <- resultadoRisco{n, m, err}
	}()
	return ch
}

// aguardarRisco espera o classificador até RiscoEspera. Devolve a resposta de
// recusa se o risco é alto e o usuário não confirmou; nil = pode executar.
func (a *Agente) aguardarRisco(ctx context.Context, ch <-chan resultadoRisco, desc string) map[string]any {
	if ch == nil {
		return nil
	}
	espera := a.c.RiscoEspera
	if espera <= 0 {
		espera = 2 * time.Second
	}
	var r resultadoRisco
	select {
	case r = <-ch:
	case <-time.After(espera + 200*time.Millisecond):
		a.logf("classificador de risco não respondeu a tempo; seguindo")
		return nil
	case <-ctx.Done():
		return map[string]any{"ok": false, "erro": "cancelado"}
	}
	if r.err != nil {
		a.logf("classificador de risco falhou: %v; seguindo", r.err)
		return nil
	}
	if r.nivel != politica.RiscoAlto {
		return nil
	}
	motivo := r.motivo
	if motivo == "" {
		motivo = "o classificador de risco marcou como alto"
	}
	a.marco("risco_alto", map[string]any{"acao": desc, "motivo": motivo})
	if a.confirmar(ctx, desc, motivo) {
		return nil
	}
	return map[string]any{"ok": false, "negado": true, "erro": "o usuário não confirmou (ou não respondeu) uma ação de risco alto: " + motivo + ". Não insista; pergunte o que fazer."}
}

// recusarPorApp aplica a lista de apps permitidos e negados à ação que muda
// algo. Devolve a resposta de recusa, ou nil se pode seguir. Quando o host não
// sabe dizer o app em primeiro plano, quem decide é a política para app
// desconhecido (recusa só se houver lista de permitidos).
func (a *Agente) recusarPorApp(verbo string) map[string]any {
	if a.c.Apps.Vazio() || !politica.AcaoMutante(verbo) {
		return nil
	}
	var bundle, nome string
	if h, ok := a.c.Host.(host.AppFrontal); ok {
		b, n, err := h.AppEmFoco()
		if err != nil {
			a.logf("app em primeiro plano desconhecido: %v", err)
		} else {
			bundle, nome = b, n
		}
	}
	ok, motivo := a.c.Apps.Avaliar(bundle, nome)
	if ok {
		return nil
	}
	a.aviso(host.Verificando, "Bloqueado: "+motivo, "bloqueio-app")
	a.marco("app_bloqueado", map[string]any{"bundle": bundle, "app": nome})
	return map[string]any{"ok": false, "bloqueado": true, "erro": motivo + ". Não aja neste app; avise o usuário ou peça para ele trocar de app."}
}

// recusarPelaCerca devolve a resposta da ferramenta quando a cerca está armada
// e a ação usa coordenadas; desarma a cerca e anexa a tela atual. nil = segue.
func (a *Agente) recusarPelaCerca(acao string) map[string]any {
	switch acao {
	case "click", "double_click", "right_click", "drag", "scroll", "move":
	default:
		return nil
	}
	em := a.cerca.Swap(0)
	if em == 0 || time.Since(time.Unix(0, em)) > cercaValidade {
		return nil
	}
	if mini, jpg, err := a.capturar(); err == nil {
		a.entregarQuadro(mini, jpg)
	}
	a.logf("cerca de quadro: %s recusado uma vez, tela atual enviada", acao)
	a.marco("segurado", map[string]any{"alvo": acao, "motivo": "cerca de quadro"})
	return map[string]any{"ok": false, "cerca": true, "erro": "não executei: a tela pode ter mudado desde o que você viu (reconexão ou pausa). A tela anexa é a atual. Confira as coordenadas nela e refaça o pedido só se ainda fizer sentido; não repita às cegas."}
}

// vigiar encerra a Run se a conexão não voltar em 2 min.
func (a *Agente) vigiar(ctx context.Context, cancel context.CancelFunc) {
	var semConn time.Time
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cn := a.conn_()
		caiu := false
		if cn != nil {
			select {
			case <-cn.Fim():
				caiu = true
			default:
			}
		}
		if !caiu {
			semConn = time.Time{}
			continue
		}
		if semConn.IsZero() {
			semConn = time.Now()
		} else if time.Since(semConn) > 2*time.Minute {
			a.logf("sem conexão há 2 min; encerrando")
			cancel()
			return
		}
	}
}

// ------------------------------------------------------------------ áudio

func (a *Agente) blocoAudio(pcm []byte) {
	if a.mudo.Load() {
		if a.c.Audio != nil {
			a.c.Audio(make([]byte, len(pcm)))
		}
		// Microfone silenciado no painel: só zeros (o servidor vê o tempo
		// passar) e a porta não vê o som real.
		if cn := a.conn_(); cn != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = cn.Audio(ctx, make([]byte, len(pcm)))
		}
		return
	}
	if a.c.Audio != nil {
		a.c.Audio(pcm)
	}
	r := a.porta.Bloco(time.Now(), pcm)
	if r.Abriu {
		a.logf("porta de áudio abriu (rms %.0f)", RMS(pcm))
	}
	if r.Fechou {
		a.logf("porta de áudio fechou")
	}
	if r.Abriu {
		select {
		case a.forcar <- struct{}{}:
		default:
		}
		a.mu.Lock()
		a.falouEm = time.Now()
		a.mu.Unlock()
	}
	if ov := a.c.Ouvido; ov != nil {
		// O ouvido recebe exatamente o que a porta deixa passar (com a
		// pré-rolagem), em paralelo à sessão ao vivo.
		if r.Abriu {
			a.falaNova()
			ov.Inicio()
		}
		for _, b := range r.Enviar {
			ov.Audio(b)
		}
		if r.Fechou {
			a.falaFim()
			a.comandoLocalFim()
			ov.Fim()
		}
	}
	cn := a.conn_()
	if cn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if len(r.Enviar) == 0 {
		// Porta fechada: manda zeros no lugar do ruído. O VAD do servidor
		// precisa ver o tempo passar para fechar o turno; nenhum som real
		// sai da máquina.
		_ = cn.Audio(ctx, make([]byte, len(pcm)))
		return
	}
	for _, b := range r.Enviar {
		if err := cn.Audio(ctx, b); err != nil {
			return
		}
	}
}

func (a *Agente) aoOuvir(t string) {
	a.logf("ouvi: %q", t)
	a.marco("ouvi", map[string]any{"texto": t})
	a.mu.Lock()
	a.falouEm = time.Now()
	a.fala.WriteString(t)
	a.cliquesRec, a.acoesPedido = nil, 0
	txt := a.fala.String()
	if len(txt) > 400 {
		a.fala.Reset()
	}
	conf, desde := a.conf, a.confDesde
	a.mu.Unlock()
	// "para" dito sozinho pausa; essa mesma fala não pode retomar a pausa.
	retomou := false
	if !a.comandoLocalOuvi(t) {
		a.mu.Lock()
		retomou = a.pausado
		a.pausado, a.pausaSuave = false, false
		a.mu.Unlock()
	}
	if retomou {
		a.marco("retomou", map[string]any{"por": "fala"})
		a.ouvindo()
	}
	if a.pn != nil {
		a.pn.Balao("modelo", "")
	}
	a.comandoGravacao(t)
	if conf != nil && time.Since(desde) > time.Second {
		if r := politica.RespostaFalada(t); r != 0 {
			select {
			case conf <- r:
			default:
			}
		}
	}
}

func (a *Agente) aoLegenda(t string) {
	a.logf("modelo: %q", t)
	a.marco("modelo", map[string]any{"texto": t})
	a.mu.Lock()
	a.legenda.WriteString(t)
	l := strings.TrimSpace(a.legenda.String())
	a.mu.Unlock()
	r := []rune(l)
	if len(r) > 90 {
		l = "…" + string(r[len(r)-90:])
	}
	if !a.pausadoOuConfirmando() {
		if a.pn != nil {
			a.c.Host.Barra(host.Pensando, "")
			a.pn.Balao("modelo", l)
		} else {
			a.c.Host.Barra(host.Pensando, l)
		}
	}
}

func (a *Agente) pausadoOuConfirmando() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pausado || a.conf != nil
}

// ------------------------------------------------------------------ frames

func (a *Agente) enviarQuadro(img captura.Miniatura, jpg []byte) {
	cn := a.conn_()
	if cn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cn.Quadro(ctx, jpg); err != nil {
		return
	}
	a.mu.Lock()
	a.ultimoEnv, a.envEm = img, time.Now()
	a.mu.Unlock()
}

// entregarQuadro guarda o quadro para ir dentro da resposta da ferramenta em
// curso e o registra como o último que o modelo viu.
func (a *Agente) entregarQuadro(img captura.Miniatura, jpg []byte) {
	a.mu.Lock()
	a.quadroResp = jpg
	a.ultimoEnv, a.envEm = img, time.Now()
	a.mu.Unlock()
}

func (a *Agente) capturar() (captura.Miniatura, []byte, error) {
	return a.capturarMira(-1, -1)
}

// capturarMira captura a tela; com mx,my >= 0 desenha uma mira vermelha nesse
// pixel só no JPEG enviado (a miniatura de comparação fica sem ela). O
// overlay do Pilot não aparece na captura, então a mira é o que mostra ao
// modelo onde o clique caiu.
func (a *Agente) capturarMira(mx, my int) (captura.Miniatura, []byte, error) {
	img, err := a.c.Host.Capturar()
	if err != nil {
		return captura.Miniatura{}, nil, err
	}
	mini := captura.NovaMiniatura(img)
	if mx >= 0 && my >= 0 {
		img = captura.Mira(img, mx, my)
	}
	red := captura.Reduzir(img, a.c.MaxLado)
	jpg, err := captura.JPEG(red, 70)
	return mini, jpg, err
}

func (a *Agente) laçoFrames(ctx context.Context) {
	gapAtivo, gapParado, passo := ritmoQuadros(a.c.QuadrosPorSegundo)
	t := time.NewTicker(passo)
	defer t.Stop()
	for {
		forcado := false
		select {
		case <-ctx.Done():
			return
		case <-a.forcar:
			forcado = true
		case <-t.C:
		}
		a.mu.Lock()
		ativo := time.Since(a.falouEm) < 8*time.Second || time.Since(a.acaoEm) < 8*time.Second
		envEm, ultimo := a.envEm, a.ultimoEnv
		a.mu.Unlock()
		gap := gapParado
		if ativo {
			gap = gapAtivo
		}
		if !forcado && time.Since(envEm) < gap {
			continue
		}
		mini, jpg, err := a.capturar()
		if err != nil {
			a.logf("captura: %v", err)
			continue
		}
		if forcado || captura.Mudou(ultimo, mini) || time.Since(envEm) > 60*time.Second {
			a.enviarQuadro(mini, jpg)
		}
	}
}

// ------------------------------------------------------------------ usuário

func (a *Agente) laçoEntrada(ctx context.Context) {
	ev := a.c.Host.Eventos()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ev:
			if !ok {
				return
			}
			a.tratarEvento(e)
		}
	}
}

// tipoEntrada classifica um evento do usuário para a quietude por tipo.
func tipoEntrada(t host.TipoEvento) politica.Tipo {
	switch t {
	case host.TeclaDesceu:
		return politica.Teclado
	case host.BotaoDesceu:
		return politica.Clique
	}
	return politica.Ponteiro
}

func (a *Agente) tratarEvento(e host.Evento) {
	a.ativ.Marcar(tipoEntrada(e.Tipo), time.Now())
	if e.Tipo == host.TeclaDesceu {
		a.mu.Lock()
		conf := a.conf
		a.mu.Unlock()
		if conf != nil {
			switch e.Tecla {
			case "enter":
				select {
				case conf <- 1:
				default:
				}
				return
			case "escape":
				select {
				case conf <- -1:
				default:
				}
			}
		}
		if _, parar := a.esc.Tecla(time.Now(), e.Tecla); parar {
			a.parar("Esc duas vezes")
			return
		}
	}
	// Teclado, clique ou roda do usuário no meio de uma ação.
	if e.Tipo != host.Moveu && a.agindo() && !(e.Tipo == host.TeclaDesceu && e.Tecla == "escape") {
		a.mu.Lock()
		conf := a.conf != nil
		a.mu.Unlock()
		if !conf {
			a.pausarSuave("você assumiu o controle")
		}
	}
}

func (a *Agente) agindo() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.agindoAte)
}

// laçoMouse vigia o ponteiro: se ele sai de onde o agente o deixou, o
// usuário pegou o mouse.
func (a *Agente) laçoMouse(ctx context.Context) {
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !a.agindo() || a.pausadoOuConfirmando() {
			continue
		}
		a.inj.Lock()
		x, y, err := a.c.Host.Ponteiro()
		mexeu := err == nil && a.arb.Mexeu(x, y)
		a.inj.Unlock()
		if mexeu {
			a.ativ.Marcar(politica.Ponteiro, time.Now())
			a.pausarSuave("você mexeu no mouse")
		}
	}
}

// pausarSuave interrompe a ação porque o usuário pegou o mouse ou o teclado.
// A pausa acaba sozinha quando ele fica parado (laçoRetomar).
func (a *Agente) pausarSuave(motivo string) { a.pausar(motivo, false) }

// parar é o Stop de verdade: cancela a ação em curso, descarta as pedidas e
// recusa novas até o usuário falar ou escrever. Não encerra a sessão.
func (a *Agente) parar(motivo string) { a.pausar(motivo, true) }

// pausar interrompe a ação em curso e rejeita novas. Com duro=false (usuário
// mexeu) a pausa termina sozinha; com duro=true (Stop, Esc 2x) só termina
// quando o usuário falar ou escrever.
func (a *Agente) pausar(motivo string, duro bool) {
	limpar := duro
	a.mu.Lock()
	ja := a.pausado
	a.pausado = true
	a.pausaSuave = !duro && (!ja || a.pausaSuave)
	a.agindoAte = time.Time{}
	cancel := a.cancelAcao
	conf := a.conf
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if duro {
		a.descartarFila()
	}
	if conf != nil {
		select {
		case conf <- -1:
		default:
		}
	}
	if limpar {
		a.c.Host.Limpar()
		a.pausarTarefa()
		a.limparTitulo()
	}
	a.c.Host.Cursor(0, 0, false)
	if duro {
		a.aviso(host.Pausado, "Parei: "+motivo+". Fale ou escreva para continuar.", "pausa")
	} else {
		a.aviso(host.Pausado, "Pausado: "+motivo+". Continuo quando você parar.", "pausa")
	}
	if !ja {
		a.logf("pausado: %s (duro=%v)", motivo, duro)
	}
	if !ja || duro {
		a.marco("pausa", map[string]any{"motivo": motivo, "duro": duro})
	}
}

// descartarFila responde "cancelado" às ferramentas que ainda não começaram.
func (a *Agente) descartarFila() {
	for {
		select {
		case c := <-a.fila:
			go a.responder(c, map[string]any{"ok": false, "erro": "o usuário apertou Stop: tarefa cancelada. Não continue; espere ele falar ou escrever."}, nil)
		default:
			return
		}
	}
}

// laçoRetomar termina a pausa suave depois que o usuário ficou parado.
func (a *Agente) laçoRetomar(ctx context.Context) {
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.mu.Lock()
		suave := a.pausado && a.pausaSuave && a.conf == nil
		a.mu.Unlock()
		if !suave || !a.ativ.Parado(a.c.Quietude.Preencher(RetomaApos), time.Now()) {
			continue
		}
		a.mu.Lock()
		if !a.pausado || !a.pausaSuave {
			a.mu.Unlock()
			continue
		}
		a.pausado, a.pausaSuave = false, false
		a.mu.Unlock()
		a.logf("pausa suave terminou: usuário parado")
		a.marco("retomou", map[string]any{"por": "usuário parado"})
		a.ouvindo()
		a.cerca.Store(time.Now().UnixNano())
		if cn := a.conn_(); cn != nil {
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = cn.Texto(c, "[sistema] O usuário parou de mexer no computador. Olhe a tela antes de qualquer ação; se a tarefa ainda faz sentido, continue, senão pergunte."+avisoCerca)
			cancel()
		}
		select {
		case a.forcar <- struct{}{}:
		default:
		}
	}
}

// laçoControles trata os cliques do painel: Stop, mudo e texto digitado.
func (a *Agente) laçoControles(ctx context.Context) {
	ch := a.pn.Controles()
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-ch:
			a.tratarControle(ctx, c)
		}
	}
}

func (a *Agente) tratarControle(ctx context.Context, c host.Controle) {
	switch c.Tipo {
	case host.Parar:
		a.marco("stop", map[string]any{"origem": "painel"})
		a.parar("Stop")
	case host.Encerrar:
		a.logf("sessão encerrada pelo painel")
		a.marco("encerrou", map[string]any{"origem": "painel"})
		a.Encerrar()
	case host.Velocidade:
		a.trocarVelocidade(proximaVelocidade(a.Velocidade()), "painel")
	case host.LimparDesenhos:
		// o X sobre os desenhos: o overlay já apagou; o resto (gravação) acompanha
		a.c.Host.Limpar()
		a.marco("limpou", map[string]any{"origem": "x"})
	case host.Silenciar:
		a.mudo.Store(c.Ligado)
		a.pn.Silenciado(c.Ligado)
		a.logf("microfone silenciado=%v", c.Ligado)
		a.marco("mudo", map[string]any{"ligado": c.Ligado})
	case host.Gravar:
		a.gravar(c.Ligado, "painel")
	case host.Digitado:
		a.aoDigitar(ctx, c.Texto)
	}
}

// aoDigitar manda ao modelo o que o usuário escreveu no painel. Vale como
// pedido novo: retoma qualquer pausa e zera os contadores do disjuntor.
func (a *Agente) aoDigitar(ctx context.Context, t string) {
	t = strings.TrimSpace(t)
	if t == "" {
		return
	}
	a.logf("digitado: %q", t)
	a.marco("digitado", map[string]any{"texto": t})
	a.mu.Lock()
	a.falouEm = time.Now()
	a.cliquesRec, a.acoesPedido = nil, 0
	retomou := a.pausado
	a.pausado, a.pausaSuave = false, false
	a.mu.Unlock()
	if retomou {
		a.ouvindo()
	}
	if a.pn != nil {
		a.pn.Balao("modelo", "")
	}
	if cn := a.conn_(); cn != nil {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := cn.Texto(c, t); err != nil {
			a.logf("texto: %v", err)
		}
	}
	select {
	case a.forcar <- struct{}{}:
	default:
	}
}

// ------------------------------------------------------------------ ferramentas

func (a *Agente) aoChamar(c sessao.Chamada) {
	select {
	case a.fila <- c:
	default:
		go a.responder(c, map[string]any{"ok": false, "erro": "fila cheia"}, nil)
	}
}

func (a *Agente) aoCancelar(ids []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, id := range ids {
		if c := a.cancelIDs[id]; c != nil {
			c()
		}
	}
}

func (a *Agente) responder(c sessao.Chamada, r map[string]any, jpg []byte) {
	cn := a.conn_()
	if cn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cn.Resposta(ctx, c, r, jpg); err != nil {
		a.logf("resposta %s: %v", c.Nome, err)
	}
}

func (a *Agente) laçoFerramentas(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case c := <-a.fila:
			a.vez.Lock()
			actx, cancel := context.WithCancel(ctx)
			a.mu.Lock()
			a.cancelAcao = cancel
			if c.ID != "" {
				a.cancelIDs[c.ID] = cancel
			}
			a.mu.Unlock()
			a.ocupa.Store(true)
			a.mu.Lock()
			a.quadroResp = nil
			a.mu.Unlock()
			ini := time.Now()
			a.marco("tool", map[string]any{"nome": c.Nome, "args": c.Args})
			res := a.executar(actx, c)
			a.ocupa.Store(false)
			a.mu.Lock()
			jpg := a.quadroResp
			a.quadroResp = nil
			a.cancelAcao = nil
			delete(a.cancelIDs, c.ID)
			a.mu.Unlock()
			cancel()
			a.vez.Unlock()
			a.logf("%s %v -> %v", c.Nome, c.Args, res)
			a.mu.Lock()
			pensou := time.Duration(0)
			if !a.ultimaResp.IsZero() {
				pensou = ini.Sub(a.ultimaResp)
			}
			a.mu.Unlock()
			a.responder(c, res, jpg)
			a.mu.Lock()
			a.ultimaResp = time.Now()
			if ok, _ := res["ok"].(bool); c.Nome == "act" && ok && res["ja_feito"] != true {
				a.ant.liveEm = a.ultimaResp
			}
			a.mu.Unlock()
			a.logf("tempos %s: modelo %dms desde a última resposta · ferramenta %dms", c.Nome, pensou.Milliseconds(), time.Since(ini).Milliseconds())
			fim := map[string]any{"nome": c.Nome, "modelo_ms": pensou.Milliseconds(), "ferramenta_ms": time.Since(ini).Milliseconds()}
			if ok, tem := res["ok"].(bool); tem {
				fim["ok"] = ok
			}
			if e, _ := res["erro"].(string); e != "" {
				fim["erro"] = e
			}
			a.marco("tool_fim", fim)
		}
	}
}

func (a *Agente) executar(ctx context.Context, c sessao.Chamada) map[string]any {
	switch c.Nome {
	case "act":
		return a.agir(ctx, c)
	case "point":
		x, y := a.px(c.Args, "x", "y")
		a.c.Host.Limpar()
		a.c.Host.Cursor(x, y, true)
		a.c.Host.Marcar(host.Marca{Tipo: host.Circulo, X1: x, Y1: y, X2: a.raio(40)})
		if l := str(c.Args, "label"); l != "" {
			a.c.Host.Marcar(host.Marca{Tipo: host.Texto, X1: x + a.raio(50), Y1: y - a.raio(50), Texto: l})
		}
		return map[string]any{"ok": true}
	case "draw":
		return a.desenhar(c)
	case "clear":
		a.c.Host.Limpar()
		a.c.Host.Cursor(0, 0, false)
		return map[string]any{"ok": true}
	case "say":
		t := str(c.Args, "text")
		a.mostrarResposta(host.Pensando, t)
		return map[string]any{"ok": true}
	case "check":
		return a.conferir(ctx)
	case "done":
		t := str(c.Args, "summary")
		est := host.Ouvindo
		falhou := false
		if ok, _ := c.Args["ok"].(bool); !ok && c.Args["ok"] != nil {
			est, falhou = host.Erro, true
		}
		a.mu.Lock()
		motivo := a.semSucesso
		a.mu.Unlock()
		if motivo != "" && !falhou {
			return map[string]any{"ok": false, "erro": "A última ação NÃO foi executada (" + motivo + "). Não diga que concluiu: chame done com ok=false e explique ao usuário o que aconteceu."}
		}
		a.mu.Lock()
		a.agindoAte = time.Time{}
		a.mu.Unlock()
		a.c.Host.Cursor(0, 0, false)
		a.encerrarTarefa(t, falhou)
		a.limparTitulo()
		a.mostrarResposta(est, t)
		return map[string]any{"ok": true}
	}
	return map[string]any{"ok": false, "erro": "ferramenta desconhecida: " + c.Nome}
}

// mostrarResposta é o texto que o modelo quer que o usuário leia (say, done):
// num balão, se houver painel; senão na barra.
func (a *Agente) mostrarResposta(e host.Estado, t string) {
	if a.pn != nil {
		a.c.Host.Barra(e, "")
		a.balaoNovo(t)
		return
	}
	a.c.Host.Barra(e, t)
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func numero(m map[string]any, k string, padrao float64) float64 {
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return padrao
}

func (a *Agente) px(m map[string]any, kx, ky string) (int, int) {
	return ferramentas.Pixel(numero(m, kx, 500), a.w), ferramentas.Pixel(numero(m, ky, 500), a.h)
}

// raio converte um raio da grade (0-1000 da largura) em pixels.
func (a *Agente) raio(g float64) int {
	r := int(g/ferramentas.Grade*float64(a.w) + 0.5)
	if r < 12 {
		r = 12
	}
	return r
}

func (a *Agente) desenhar(c sessao.Chamada) map[string]any {
	x, y := a.px(c.Args, "x", "y")
	x2, y2 := a.px(c.Args, "x2", "y2")
	switch str(c.Args, "shape") {
	case "circle":
		a.c.Host.Marcar(host.Marca{Tipo: host.Circulo, X1: x, Y1: y, X2: a.raio(numero(c.Args, "r", 40))})
	case "box":
		a.c.Host.Marcar(host.Marca{Tipo: host.Caixa, X1: x, Y1: y, X2: x2, Y2: y2})
	case "arrow":
		a.c.Host.Marcar(host.Marca{Tipo: host.Seta, X1: x, Y1: y, X2: x2, Y2: y2})
	case "text":
		a.c.Host.Marcar(host.Marca{Tipo: host.Texto, X1: x, Y1: y, Texto: str(c.Args, "text")})
	case "underline":
		a.c.Host.Marcar(host.Marca{Tipo: host.Sublinhado, X1: x, Y1: y, X2: x2, Y2: y2})
	case "check":
		a.c.Host.Marcar(host.Marca{Tipo: host.Tique, X1: x, Y1: y, Texto: str(c.Args, "text")})
	default:
		return map[string]any{"ok": false, "erro": "shape deve ser circle, box, arrow, underline, check ou text"}
	}
	a.marco("desenho", map[string]any{"forma": str(c.Args, "shape"), "x": x, "y": y})
	return map[string]any{"ok": true}
}

func (a *Agente) conferir(ctx context.Context) map[string]any {
	mini, jpg, err := a.capturar()
	if err != nil {
		return map[string]any{"ok": false, "erro": err.Error()}
	}
	a.mu.Lock()
	antes, acaoEm := a.antesAcao, a.acaoEm
	a.mu.Unlock()
	a.entregarQuadro(mini, jpg)
	r := map[string]any{"ok": true, "tela_mudou_desde_a_ultima_acao": captura.Mudou(antes, mini)}
	if !acaoEm.IsZero() {
		r["ms_desde_a_ultima_acao"] = time.Since(acaoEm).Milliseconds()
	} else {
		r["nota"] = "nenhuma ação executada ainda"
	}
	return r
}

var verbos = map[string]string{
	"click": "click", "double_click": "double", "right_click": "rightclick", "move": "move",
	"drag": "drag", "scroll": "scroll", "type": "type", "press": "press", "open": "open", "wait": "wait",
}

func (a *Agente) agir(ctx context.Context, c sessao.Chamada) map[string]any {
	r := a.agirSemMarca(ctx, c)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ok, _ := r["ok"].(bool); ok {
		a.semSucesso = ""
	} else if e, _ := r["erro"].(string); e != "" {
		if len(e) > 90 {
			e = e[:90]
		}
		a.semSucesso = e
	}
	return r
}

func (a *Agente) agirSemMarca(ctx context.Context, c sessao.Chamada) map[string]any {
	acao := str(c.Args, "action")
	verbo, ok := verbos[acao]
	if !ok {
		return map[string]any{"ok": false, "erro": "action inválida: " + acao}
	}
	a.mu.Lock()
	pausado := a.pausado
	a.mu.Unlock()
	if pausado {
		return map[string]any{"ok": false, "erro": "o usuário assumiu o controle (mouse, teclado ou Esc 2x). Pare e espere ele falar."}
	}
	// Título da tarefa, escrito pelo modelo na primeira ação do pedido.
	a.definirTitulo(str(c.Args, "title"), false)
	if r := a.recusarPelaCerca(acao); r != nil {
		return r
	}
	if acao == "press" && a.jaDesfez(str(c.Args, "text")) {
		a.logf("press %q: o Pilot já desfez pela ordem de voz", str(c.Args, "text"))
		return map[string]any{"ok": true, "ja_feito": true, "nota": "o Pilot já apertou o atalho de desfazer quando o usuário disse \"desfaz\". Não aperte de novo; olhe a tela."}
	}
	if acao == "click" || acao == "double_click" || acao == "right_click" {
		// O Pilot já deu este clique enquanto o usuário falava?
		if acao == "click" {
			if r := a.jaFeito(c); r != nil {
				return r
			}
		}
		what := str(c.Args, "what")
		if a.corrigindo(ctx, what) {
			a.logf("clique em %q segurado: o usuário está se corrigindo", what)
			a.marco("segurado", map[string]any{"alvo": what, "motivo": "correção em curso"})
			return map[string]any{"ok": false, "erro": "não cliquei: o usuário está se corrigindo agora (trocando de alvo). Espere ele terminar de falar e faça só o que ele pedir por último."}
		}
		// Clique que não é nenhum dos que o Pilot já deu, pedido numa tela
		// que já não é a que o modelo viu: avisa uma vez em vez de clicar.
		// (Se o alvo pedido está no mapa da tela atual, é o passo seguinte.)
		mini, jpg, errCap := a.capturar()
		noMapa := false
		if errCap == nil {
			_, _, _, noMapa = a.alvoNoMapaLocal(mini, what, -1, -1)
		}
		if fs := a.feitosPendentes(); fs != "" && !noMapa {
			if errCap == nil {
				a.entregarQuadro(mini, jpg)
			}
			a.logf("clique em %q segurado: o modelo ainda não viu os cliques antecipados (%s)", what, fs)
			a.marco("segurado", map[string]any{"alvo": what, "motivo": "cliques antecipados: " + fs})
			return map[string]any{"ok": false, "ja_feito": true, "erro": "não cliquei: enquanto o usuário falava o Pilot já clicou em " + fs + ", nesta ordem. A tela anexa é a atual. Não repita esses cliques; peça de novo só o passo que ainda falta."}
		}
	}
	// O modelo ao vivo está agindo de verdade: nesta fala o clique antecipado
	// sai do caminho.
	a.ceder()
	if e := a.disjuntor(acao, c); e != "" {
		return map[string]any{"ok": false, "bloqueado": true, "erro": e}
	}
	texto := str(c.Args, "text")
	risco := str(c.Args, "risk")
	if risco == "none" {
		risco = ""
	}
	x, y := a.px(c.Args, "x", "y")
	x2, y2 := a.px(c.Args, "x2", "y2")
	if e := a.refinarAlvo(ctx, acao, c.Args, &x, &y); e != "" {
		return map[string]any{"ok": false, "erro": e}
	}
	if r := a.recusarPorApp(verbo); r != nil {
		return r
	}
	v := politica.Avaliar(a.c.Modo, politica.Acao{Verbo: verbo, Texto: texto, Risco: risco})
	desc := descrever(acao, str(c.Args, "what"), texto)
	switch v.Nivel {
	case politica.Negar:
		a.aviso(host.Verificando, "Bloqueado: "+v.Motivo, "bloqueio")
		return map[string]any{"ok": false, "bloqueado": true, "erro": v.Motivo + ". Use point/draw para mostrar ao usuário, ou diga o que ele deve fazer."}
	case politica.Confirmar:
		// Só o modo cauteloso chega aqui: no padrão (YOLO) a política permite tudo.
		if a.c.Modo == politica.Cauteloso {
			if !a.confirmar(ctx, desc, v.Motivo) {
				return map[string]any{"ok": false, "negado": true, "erro": "o usuário não confirmou (ou não respondeu). Não insista; pergunte o que fazer."}
			}
		}
	}
	if a.c.Modo == politica.Simulacao {
		if verbo != "wait" && verbo != "type" && verbo != "press" && verbo != "open" {
			a.c.Host.Cursor(x, y, true)
			a.c.Host.Marcar(host.Marca{Tipo: host.Circulo, X1: x, Y1: y, X2: a.raio(30)})
		}
		a.aviso(host.Agindo, "Simulação: faria "+desc, "simulacao")
		return map[string]any{"ok": true, "simulado": true, "nota": "modo simulação: nada foi executado; a tela não mudou"}
	}
	if ctx.Err() != nil {
		return map[string]any{"ok": false, "erro": "cancelado"}
	}

	// Executa. O classificador de risco (opcional) roda enquanto a captura
	// de antes acontece; só ação de risco alto espera resposta do usuário.
	resRisco := a.classificarRisco(ctx, verbo, desc)
	antes, _, _ := a.capturar()
	if r := a.aguardarRisco(ctx, resRisco, desc); r != nil {
		return r
	}
	if verbo == "type" || verbo == "press" || verbo == "open" || verbo == "wait" {
		// Ação que não move o ponteiro: a referência do árbitro é onde ele
		// está agora. Sem isso, o primeiro type da sessão comparava com (0,0)
		// e pausava com "você mexeu no mouse" sem o usuário tocar em nada.
		a.inj.Lock()
		if px, py, err := a.c.Host.Ponteiro(); err == nil {
			a.arb.Esperar(px, py)
		}
		a.inj.Unlock()
	}
	a.mu.Lock()
	a.antesAcao = antes
	a.acaoEm = time.Now()
	a.agindoAte = time.Now().Add(30 * time.Second)
	a.mu.Unlock()
	a.c.Host.Barra(host.Agindo, desc)
	if err := a.injetar(ctx, verbo, acao, x, y, x2, y2, c.Args, texto); err != nil {
		if ctx.Err() != nil {
			return map[string]any{"ok": false, "erro": "interrompido: o usuário assumiu o controle"}
		}
		return map[string]any{"ok": false, "erro": err.Error()}
	}
	a.mu.Lock()
	a.agindoAte = time.Now().Add(3 * time.Second)
	a.mu.Unlock()
	// Espera a tela assentar; o quadro novo vai dentro da resposta.
	mx, my := -1, -1
	if acao == "click" || acao == "double_click" || acao == "right_click" || acao == "move" {
		mx, my = x, y
	}
	te := time.Now()
	mudou, nova, limpo := a.esperarTela(ctx, antes, mx, my)
	a.logf("esperarTela levou %dms (mudou=%v)", time.Since(te).Milliseconds(), mudou)
	if limpo != nil && ctx.Err() == nil {
		// A tela nova assentou: pede o mapa dela já (sem esperar o tique do
		// laçoMapa) e começa a procurar o alvo do próximo passo, se o modelo
		// disse qual é. Os dois correm enquanto o modelo ao vivo olha a tela.
		a.pedirMapa(a.base(), nova, limpo)
		a.especular(nova, limpo, str(c.Args, "next"))
	}
	a.mu.Lock()
	pausado = a.pausado
	a.mu.Unlock()
	if pausado {
		return map[string]any{"ok": false, "erro": "o usuário assumiu o controle logo depois da ação"}
	}
	if politica.AcaoMutante(verbo) {
		a.anotarTarefa(desc)
	}
	r := map[string]any{"ok": true, "tela_mudou": mudou}
	if mx >= 0 {
		r["mira"] = "a tela anexa mostra uma mira vermelha onde o clique caiu. Confira se a mira está em cima do alvo e se o efeito esperado apareceu; se não, o clique errou: corrija a coordenada."
	}
	return r
}

// refinarAlvo troca a coordenada do modelo da Live pela de um localizador
// dedicado quando a ação é um clique com alvo descrito (`what`). Devolve um
// erro para o modelo se o localizador diz que o alvo não está na tela; se o
// localizador falha ou não existe, mantém a coordenada original.
func (a *Agente) refinarAlvo(ctx context.Context, acao string, args map[string]any, x, y *int) string {
	if a.c.Localizar == nil && a.c.Mapear == nil {
		return ""
	}
	if acao != "click" && acao != "double_click" && acao != "right_click" && acao != "move" {
		return ""
	}
	alvo := strings.TrimSpace(str(args, "what"))
	if alvo == "" {
		return ""
	}
	mini, jpg, err := a.capturar()
	if err != nil {
		return ""
	}
	// Primeiro o mapa que já está pronto: resolve o alvo sem visão.
	tm := time.Now()
	if nx, ny, origem, ok := a.alvoNoMapa(ctx, mini, alvo, numero(args, "x", -1), numero(args, "y", -1)); ok {
		a.logf("alvo %q pelo mapa (%s) em %dms: modelo (%d,%d) -> (%d,%d)", alvo, origem, time.Since(tm).Milliseconds(), *x, *y, nx, ny)
		if a.evento != nil {
			a.evento("alvo", map[string]any{"alvo": alvo, "origem": "mapa: " + origem, "ms": time.Since(tm).Milliseconds(), "x": nx, "y": ny})
		}
		*x, *y = nx, ny
		return ""
	}
	if a.c.Localizar == nil {
		return ""
	}
	usar := func(gx, gy float64, origem string, ms int64) {
		nx, ny := ferramentas.Pixel(gx, a.w), ferramentas.Pixel(gy, a.h)
		a.logf("localizar %q (%s, %d ms): modelo (%d,%d) -> (%d,%d)", alvo, origem, ms, *x, *y, nx, ny)
		if a.evento != nil {
			a.evento("alvo", map[string]any{"alvo": alvo, "origem": origem, "ms": ms, "x": nx, "y": ny})
		}
		*x, *y = nx, ny
	}
	naoVisivel := "o alvo \"" + alvo + "\" não está visível na tela. Não clique às cegas: diga ao usuário que não achou ou role/navegue até ele."
	// Depois a procura especulativa: o modelo avisou no passo anterior (next)
	// que este seria o alvo, e ela já está pronta ou a caminho.
	if b := a.especulado(mini, alvo); b != nil {
		select {
		case <-b.pronto:
		case <-time.After(esperaLocalizador):
			a.logf("localizador especulativo de %q passou de %v: mantém a coordenada do modelo", alvo, esperaLocalizador)
			return ""
		case <-ctx.Done():
			return ""
		}
		espera := time.Since(tm).Milliseconds()
		// Vale uma vez só: se o modelo pedir o mesmo alvo de novo é porque o
		// clique errou, e repetir a mesma resposta erraria igual (medido em
		// 2026-12-21: três cliques seguidos no mesmo ponto errado).
		a.mu.Lock()
		if a.ant.esp == b {
			a.ant.esp = nil
		}
		a.mu.Unlock()
		if b.err == nil {
			a.logf("localizador especulativo: pronto em %dms, esperou %dms", b.ms, espera)
			if !b.ok {
				return naoVisivel
			}
			usar(b.gx, b.gy, "especulativo", espera)
			return ""
		}
	}
	a.mu.Lock()
	fala := a.fala.String()
	a.mu.Unlock()
	if len(fala) > 200 {
		fala = fala[len(fala)-200:]
	}
	cctx, cancel := context.WithTimeout(ctx, esperaLocalizador)
	defer cancel()
	t0 := time.Now()
	type achou struct {
		gx, gy float64
		ok     bool
		err    error
	}
	res := make(chan achou, 1)
	go func() {
		gx, gy, ok, err := a.c.Localizar(cctx, jpg, alvo, strings.TrimSpace(fala))
		res <- achou{gx, gy, ok, err}
	}()
	// Corrida com o mapa desta tela, se ele está a caminho: fica com o
	// primeiro que resolver.
	mapaCh := a.mapaEmCurso(mini)
	for {
		select {
		case <-mapaCh:
			mapaCh = nil
			if nx, ny, origem, ok := a.alvoNoMapaLocal(mini, alvo, numero(args, "x", -1), numero(args, "y", -1)); ok {
				ms := time.Since(t0).Milliseconds()
				a.logf("alvo %q pelo mapa que chegou durante a procura (%s) em %dms: modelo (%d,%d) -> (%d,%d)", alvo, origem, ms, *x, *y, nx, ny)
				if a.evento != nil {
					a.evento("alvo", map[string]any{"alvo": alvo, "origem": "mapa: " + origem, "ms": ms, "x": nx, "y": ny})
				}
				*x, *y = nx, ny
				return ""
			}
		case r := <-res:
			ms := time.Since(t0).Milliseconds()
			a.logf("localizador levou %dms", ms)
			if r.err != nil {
				a.logf("localizar %q: %v (mantém a coordenada do modelo)", alvo, r.err)
				return ""
			}
			if !r.ok {
				a.logf("localizar %q: alvo não está na tela", alvo)
				return naoVisivel
			}
			usar(r.gx, r.gy, "localizador", ms)
			return ""
		}
	}
}

const (
	maxAcoesPedido  = 40 // ações seguidas sem o usuário falar
	maxCliquesMesmo = 3  // cliques já feitos na mesma região antes de bloquear o próximo
)

// disjuntor corta o laço em que o modelo repete a mesma tentativa sem
// progresso: devolve o erro a mostrar ao modelo, ou "" se pode agir.
func (a *Agente) disjuntor(acao string, c sessao.Chamada) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if acao == "wait" {
		return ""
	}
	if a.acoesPedido >= maxAcoesPedido {
		return "limite de ações sem o usuário falar. Pare, diga ao usuário o que já fez e o que falta, e espere ele responder."
	}
	if acao == "click" || acao == "double_click" || acao == "right_click" {
		x, y := a.px(c.Args, "x", "y")
		raio := a.w / 40
		if raio < 20 {
			raio = 20
		}
		perto := 0
		for _, p := range a.cliquesRec {
			if dx, dy := p[0]-x, p[1]-y; dx*dx+dy*dy <= raio*raio {
				perto++
			}
		}
		if perto >= maxCliquesMesmo {
			return "você já clicou nesta região " + strconv.Itoa(perto) + " vezes sem resolver. Não clique de novo aí: diga ao usuário o que está vendo e o que não conseguiu, ou tente outro caminho (teclado, rolar, outra janela)."
		}
		a.cliquesRec = append(a.cliquesRec, [2]int{x, y})
		if len(a.cliquesRec) > 8 {
			a.cliquesRec = a.cliquesRec[1:]
		}
	} else if acao == "type" || acao == "press" || acao == "open" || acao == "scroll" {
		a.cliquesRec = nil
	}
	a.acoesPedido++
	return ""
}

func descrever(acao, oque, texto string) string {
	alvo := strings.TrimSpace(oque)
	switch acao {
	case "type":
		t := []rune(texto)
		if len(t) > 40 {
			texto = string(t[:40]) + "…"
		}
		return "digitar “" + texto + "”"
	case "press":
		return "teclas " + texto
	case "open":
		return "abrir " + texto
	case "scroll":
		return "rolar a tela"
	case "wait":
		return "esperar"
	}
	verbo := map[string]string{"click": "clicar", "double_click": "dar duplo clique", "right_click": "clicar com o botão direito", "move": "mover o mouse", "drag": "arrastar"}[acao]
	if alvo != "" {
		return verbo + " em " + alvo
	}
	return verbo
}

func (a *Agente) injetar(ctx context.Context, verbo, acao string, x, y, x2, y2 int, args map[string]any, texto string) error {
	h := a.c.Host
	a.inj.Lock()
	defer a.inj.Unlock()
	if verbo == "click" || verbo == "double" || verbo == "rightclick" || verbo == "move" || verbo == "drag" || verbo == "scroll" {
		h.Cursor(x, y, true)
		a.arb.Esperar(x, y)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	switch verbo {
	case "click", "double", "rightclick":
		origem := str(args, "_origem")
		if origem == "" {
			origem = "modelo"
		}
		a.marco("clique", map[string]any{"x": x, "y": y, "acao": verbo, "origem": origem})
	}
	switch verbo {
	case "click":
		return h.Clicar(x, y, host.Esquerdo, 1)
	case "double":
		return h.Clicar(x, y, host.Esquerdo, 2)
	case "rightclick":
		return h.Clicar(x, y, host.Direito, 1)
	case "move":
		return h.Mover(x, y)
	case "drag":
		a.arb.Esperar(x2, y2)
		h.Cursor(x2, y2, true)
		return h.Arrastar(x, y, x2, y2)
	case "scroll":
		dx, dy := int(numero(args, "dx", 0)), int(numero(args, "dy", 0))
		if dx == 0 && dy == 0 {
			dy = 5
		}
		return h.Rolar(x, y, clamp(dx, 25), clamp(dy, 25))
	case "type":
		return h.Digitar(texto)
	case "press":
		return h.Teclas(texto)
	case "open":
		return h.Abrir(texto)
	case "wait":
		ms := int(numero(args, "text", 0))
		if f, err := fmt.Sscanf(texto, "%d", &ms); f == 0 || err != nil {
			ms = 500
		}
		if ms > 5000 {
			ms = 5000
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(ms) * time.Millisecond):
		}
		return nil
	}
	return fmt.Errorf("ação não suportada: %s", acao)
}

func clamp(v, m int) int {
	if v > m {
		return m
	}
	if v < -m {
		return -m
	}
	return v
}

// Tempos de esperarTela. Antes: sondagem de 100 ms com um JPEG por sondagem,
// 150 ms fixos para assentar e 500 ms sem mudança; medido 330 a 370 ms quando
// a tela muda e 550 a 620 ms quando não muda, em todo clique.
const (
	telaTick       = 50 * time.Millisecond   // intervalo entre capturas
	telaAssenta    = 80 * time.Millisecond   // duas capturas iguais com esta distância = assentou
	telaAssentaMax = 600 * time.Millisecond  // animação longa: não espera mais que isto
	telaSemMudanca = 400 * time.Millisecond  // nada mudou: devolve, o modelo decide
	telaMax        = 1500 * time.Millisecond // teto de tudo
)

// esperarTela espera a tela mudar depois da ação, deixa assentar (duas
// capturas seguidas iguais) e guarda o quadro novo para ir junto da resposta
// ao modelo. Devolve também a miniatura e o JPEG LIMPO (sem a mira) da tela
// assentada, que servem para o mapa e para a procura especulativa.
func (a *Agente) esperarTela(ctx context.Context, antes captura.Miniatura, mx, my int) (mudou bool, mini captura.Miniatura, limpo []byte) {
	inicio := time.Now()
	dorme := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	var img *image.RGBA
	for time.Since(inicio) < telaMax && dorme(telaTick) {
		im, err := a.c.Host.Capturar()
		if err != nil {
			continue
		}
		img, mini = im, captura.NovaMiniatura(im)
		if captura.Mudou(antes, mini) {
			mudou = true
			for fim := time.Now().Add(telaAssentaMax); time.Now().Before(fim) && dorme(telaAssenta); {
				im2, err := a.c.Host.Capturar()
				if err != nil {
					break
				}
				m2 := captura.NovaMiniatura(im2)
				parou := !captura.Mudou(mini, m2)
				img, mini = im2, m2
				if parou {
					break
				}
			}
			break
		}
		if time.Since(inicio) >= telaSemMudanca {
			break
		}
	}
	if img == nil {
		return mudou, mini, nil
	}
	// Só agora o JPEG: codificar a cada sondagem custava mais que a sondagem.
	limpo, err := captura.JPEG(captura.Reduzir(img, a.c.MaxLado), 70)
	if err != nil {
		return mudou, mini, nil
	}
	jpg := limpo
	if mx >= 0 && my >= 0 {
		if j, err := captura.JPEG(captura.Reduzir(captura.Mira(img, mx, my), a.c.MaxLado), 70); err == nil {
			jpg = j
		}
	}
	a.entregarQuadro(mini, jpg)
	return mudou, mini, limpo
}

// confirmar mostra o pedido na barra e espera sim (fala ou Enter) ou não
// (fala ou Esc). Sem resposta em EsperaConfirmacao, vale não.
func (a *Agente) confirmar(ctx context.Context, desc, motivo string) bool {
	ch := make(chan int, 1)
	a.mu.Lock()
	a.conf, a.confDesde = ch, time.Now()
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.conf = nil
		a.mu.Unlock()
	}()
	a.aviso(host.Confirmar, "Confirma? "+desc+" — diga “sim” ou aperte Enter · Esc nega", "confirma")
	a.logf("confirmação pedida: %s (%s)", desc, motivo)
	select {
	case r := <-ch:
		if r > 0 {
			a.c.Host.Barra(host.Agindo, desc)
			return true
		}
	case <-ctx.Done():
	case <-time.After(a.c.EsperaConfirmacao):
	}
	a.aviso(host.Ouvindo, "Cancelado: "+desc, "confirma")
	return false
}
