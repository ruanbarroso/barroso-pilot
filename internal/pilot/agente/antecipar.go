package agente

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
)

// Este arquivo é o que faz o Pilot reagir ENQUANTO o usuário fala.
//
// O modelo ao vivo só chama a ferramenta depois que o turno de voz fecha
// (medido: 0,9 a 1,3 s depois do fim da última palavra) e o localizador de
// visão custava mais 1,1 a 1,9 s por clique. Três peças tiram isso do caminho:
//
//  1. laçoMapa pede a lista de elementos da tela (rótulo + caixa) toda vez que
//     a tela assenta, ANTES de o usuário falar. Custa 2 a 3 s, mas fora do
//     caminho crítico.
//  2. AoParcial recebe o texto parcial da fala (pacote ouvido) e casa com o
//     mapa localmente; o cursor do Pilot vai para o alvo no meio da frase.
//     Quando o rótulo não foi dito ao pé da letra, um modelo de texto rápido
//     escolhe o elemento.
//  3. Na hora do clique, alvoNoMapa resolve a descrição do alvo no mesmo mapa,
//     sem chamar o localizador de visão.
//
// O clique antecipado (cliqueantecipado.go) usa o mesmo mapa e o mesmo texto
// parcial para clicar no meio da frase quando o pedido é um clique simples e
// claro; o resto continua sendo decisão do modelo ao vivo.

// Ouvido recebe o áudio da fala em curso. O texto parcial volta por fora, em
// AoParcial (ver ouvido.Config.OnParcial).
type Ouvido interface {
	Inicio()
	Audio(pcm []byte)
	Fim()
}

// antecipacao é o estado do mapa e do cursor antecipado; protegido por Agente.mu.
type antecipacao struct {
	es       []mapa.Elemento
	de       captura.Miniatura // a tela que o mapa descreve
	valido   bool              // a última captura ainda era essa tela
	ultima   captura.Miniatura // última captura vista pelo laçoMapa
	mapeando bool
	mapaFim  time.Time         // quando o último pedido de mapa terminou
	mapaIni  time.Time         // quando o último pedido de mapa saiu
	tentou   captura.Miniatura // tela do último pedido (certo ou não)
	// ger numera os pedidos de mapa: quando a tela troca com um pedido em
	// curso, sai um pedido novo e a resposta do velho não mexe mais no estado.
	ger        int
	mapaPronto chan struct{} // fecha quando o pedido em curso termina
	mapaCancel context.CancelFunc
	// esp é a busca especulativa do alvo do PRÓXIMO passo (parâmetro next de
	// act), disparada assim que a tela nova assenta.
	esp *busca

	seq   int    // muda a cada fala: resposta atrasada de fala antiga é descartada
	texto string // texto parcial da fala em curso
	idx   int    // elemento para onde o cursor antecipado foi nesta fala; -1 = nenhum
	nPal  int    // quantas palavras a fala tinha quando idx foi escolhido
	em    time.Time

	decidindo bool
	decPend   bool // chegou texto novo enquanto a decisão estava em curso
	decN      int  // palavras do último texto mandado para decidir
	decSeq    int

	// Clique antecipado (cliqueantecipado.go).
	cons     int       // palavras da fala em curso já resolvidas por cliques antecipados
	feitos   []feito   // cliques antecipados que o modelo ao vivo ainda pode pedir
	cedeuSeq int       // fala em que o modelo ao vivo assumiu: nela não se antecipa mais
	clqGer   int       // numera os agendamentos: só o mais novo dispara
	clqAtivo bool      // há um clique agendado
	clqSeq   int       // fala, alvo e posição do clique agendado
	clqIdx   int       //
	clqFim   int       //
	clqDesde time.Time // quando o alvo agendado ficou claro
	// intencaoEm é a última vez que uma fala pediu um clique com clareza;
	// herdaAte é até quando a fala em curso, sem verbo, herda esse pedido.
	intencaoEm time.Time
	herdaAte   time.Time
	parcialEm  time.Time // quando chegou o último texto parcial
	falando    bool      // a porta de áudio está aberta: o usuário está falando
	falaIni    time.Time // quando a fala em curso começou
	liveEm     time.Time // fim da última ação real do modelo ao vivo
	avisouSeq  int       // fala em que o modelo ao vivo já foi avisado dos cliques feitos
}

// Intervalos do mapa. Ativo = o usuário falou ou o Pilot agiu há pouco.
const (
	mapaTick         = 300 * time.Millisecond
	mapaAtivoPor     = 20 * time.Second
	mapaFolgaAtivo   = 500 * time.Millisecond
	mapaFolgaOcioso  = 8 * time.Second
	mapaParadoOcioso = 2 * time.Second
	mapaTimeout      = 12 * time.Second
	// mapaReserva: sem resposta neste tempo, um segundo pedido sai em paralelo.
	mapaReserva = 4500 * time.Millisecond
	// mapaTroca é a idade mínima de um pedido em curso para o laçoMapa
	// trocá-lo por outro quando a tela muda sozinha: sem isso uma tela que
	// pisca viraria um pedido por tique. (Tela que muda por ação do Pilot não
	// espera: esperarTela pede na hora.)
	mapaTroca      = 1500 * time.Millisecond
	decisaoTimeout = 4 * time.Second
)

func (a *Agente) base() context.Context {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.raiz != nil {
		return a.raiz
	}
	return context.Background()
}

// falaNova zera o cursor antecipado: o que foi apontado na fala anterior não
// vale para esta.
func (a *Agente) falaNova() {
	a.mu.Lock()
	an := &a.ant
	an.seq++
	an.texto, an.idx, an.nPal, an.decN, an.decPend = "", -1, 0, 0, false
	an.cons = 0
	an.cancelarCliquePendente()
	an.herdaAte = time.Time{}
	if !an.intencaoEm.IsZero() {
		an.herdaAte = an.intencaoEm.Add(herancaIntencao)
	}
	// O modelo ao vivo está no meio de uma tarefa: esta fala é com ele
	// (correção, "para", pedido novo), e o clique antecipado não se mete.
	an.falando, an.falaIni = true, time.Now()
	ocupado := a.ocupa.Load() || len(a.fila) > 0 || (!an.liveEm.IsZero() && time.Since(an.liveEm) < liveAtivo)
	if ocupado {
		an.cedeuSeq = an.seq
	}
	a.mu.Unlock()
	if !ocupado {
		// Pedido novo com o Pilot parado: a tarefa anterior fica pausada.
		a.pausarTarefa()
		a.limparTitulo()
	}
}

// AoParcial recebe o texto da fala em curso (o texto inteiro até agora, que
// pode ser reescrito). Não bloqueia: casa com o mapa localmente e, se não
// casar, dispara a decisão em segundo plano.
func (a *Agente) AoParcial(texto string) {
	a.mu.Lock()
	a.ant.texto, a.ant.parcialEm = texto, time.Now()
	a.mu.Unlock()
	if a.evento != nil {
		a.evento("parcial", map[string]any{"texto": texto})
	}
	a.comandosParciais(texto)
	a.reagir(texto)
}

// reagir aplica o texto da fala em curso ao mapa da tela: leva o cursor ao
// alvo e, se a frase pede um clique simples com clareza, agenda o clique. É
// chamado a cada texto parcial e de novo quando um mapa novo chega ou um
// clique antecipado termina, com o mesmo texto.
func (a *Agente) reagir(texto string) {
	a.mu.Lock()
	an := &a.ant
	es, valido, seq, idx, cons := an.es, an.valido, an.seq, an.idx, an.cons
	a.mu.Unlock()
	// Com uma ferramenta em curso o cursor é dela; e mapa de tela antiga
	// apontaria para onde o alvo não está mais.
	if a.c.Mapear == nil || !valido || len(es) == 0 || a.ocupa.Load() {
		return
	}
	n := len(mapa.Palavras(texto))
	// O que já foi clicado nesta fala não volta a ser alvo: vale o que foi
	// dito depois.
	if ac, ok := mapa.SeguirDe(texto, cons, es); ok {
		a.talvezClicar(seq, texto, ac, es)
		if ac.Indice != idx {
			a.apontar(seq, ac.Indice, n, es, "rótulo", texto)
			return
		}
		// Já está no alvo. Só vale perguntar de novo se o usuário se corrigiu
		// sem dizer um rótulo ("Cancelar. Não, apaga isso aí"); o resto da
		// frase costuma ser o passo seguinte, e o cursor fica no primeiro.
		if !mapa.Corrigiu(texto, ac.Fim) {
			return
		}
	}
	a.mu.Lock()
	a.ant.cancelarCliquePendente()
	a.mu.Unlock()
	if cons > 0 {
		ps := mapa.Palavras(texto)
		if cons >= len(ps) {
			return
		}
		texto = strings.Join(ps[cons:], " ")
	}
	a.pedirDecisao(seq, n, texto, es)
}

// falaFim marca que a porta de áudio fechou: o usuário parou de falar.
func (a *Agente) falaFim() {
	a.mu.Lock()
	a.ant.falando = false
	a.mu.Unlock()
}

// apontar leva o cursor do Pilot ao elemento i, se a fala ainda é a mesma e
// nenhum texto mais novo já escolheu outro alvo.
func (a *Agente) apontar(seq, i, n int, es []mapa.Elemento, origem, texto string) {
	a.mu.Lock()
	an := &a.ant
	if seq != an.seq || n < an.nPal || i == an.idx {
		if seq == an.seq && i == an.idx && n > an.nPal {
			an.nPal = n
		}
		a.mu.Unlock()
		return
	}
	an.idx, an.nPal, an.em = i, n, time.Now()
	a.mu.Unlock()
	cx, cy := es[i].Centro()
	x, y := ferramentas.Pixel(cx, a.w), ferramentas.Pixel(cy, a.h)
	a.c.Host.Cursor(x, y, true)
	a.logf("cursor antecipado (%s): %q -> %q em (%d,%d)", origem, texto, es[i].Rotulo, x, y)
	if a.evento != nil {
		a.evento("cursor_antecipado", map[string]any{"origem": origem, "texto": texto, "alvo": es[i].Rotulo, "x": x, "y": y})
	}
}

func (a *Agente) pedirDecisao(seq, n int, texto string, es []mapa.Elemento) {
	if a.c.Decidir == nil || n < 2 {
		return
	}
	a.mu.Lock()
	an := &a.ant
	if seq != an.seq || (an.decSeq == seq && an.decN == n) {
		a.mu.Unlock()
		return
	}
	if an.decidindo {
		// Uma decisão por vez: a que está em curso refaz o pedido com o texto
		// mais novo quando voltar.
		an.decPend = true
		a.mu.Unlock()
		return
	}
	an.decidindo, an.decN, an.decSeq = true, n, seq
	a.mu.Unlock()
	go a.decidir(seq, n, texto, es)
}

func (a *Agente) decidir(seq, n int, texto string, es []mapa.Elemento) {
	ctx, cancel := context.WithTimeout(a.base(), decisaoTimeout)
	t0 := time.Now()
	i, err := a.c.Decidir(ctx, texto, es)
	cancel()
	ms := time.Since(t0).Milliseconds()
	a.mu.Lock()
	an := &a.ant
	an.decidindo = false
	pend, atual, mesma := an.decPend, an.texto, an.seq == seq
	an.decPend = false
	a.mu.Unlock()
	switch {
	case err != nil:
		a.logf("decisão (%d ms): %v", ms, err)
	case i >= 0 && i < len(es):
		a.apontar(seq, i, n, es, fmt.Sprintf("decisão em %d ms", ms), texto)
	default:
		a.logf("decisão (%d ms): ainda sem alvo em %q", ms, texto)
	}
	if pend && mesma {
		a.reagir(atual)
	}
}

// laçoMapa mantém o mapa de elementos da tela atual. Um pedido por vez e só
// com a tela parada: mapa de tela em transição apontaria para o lugar errado.
func (a *Agente) laçoMapa(ctx context.Context) {
	if a.c.Mapear == nil {
		return
	}
	t := time.NewTicker(mapaTick)
	defer t.Stop()
	var paradaDesde time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		img, err := a.c.Host.Capturar()
		if err != nil {
			continue
		}
		mini := captura.NovaMiniatura(img)
		agora := time.Now()
		a.mu.Lock()
		an := &a.ant
		if captura.Mudou(an.ultima, mini) {
			paradaDesde = agora
		}
		an.ultima = mini
		an.valido = an.es != nil && !captura.Mudou(an.de, mini)
		ativo := agora.Sub(a.falouEm) < mapaAtivoPor || agora.Sub(a.acaoEm) < mapaAtivoPor
		parada, folga := mapaTick, mapaFolgaAtivo
		if !ativo {
			// Ninguém pediu nada há um tempo: o usuário está trabalhando
			// sozinho e cada mapa é uma chamada paga com a tela dele.
			parada, folga = mapaParadoOcioso, mapaFolgaOcioso
		}
		// Tela que já foi pedida (com ou sem sucesso) espera a folga longa:
		// sem isso um erro do gateway viraria um pedido a cada tique.
		if !captura.Mudou(an.tentou, mini) {
			folga = mapaFolgaOcioso
		}
		// Pedido em curso para OUTRA tela não serve mais: troca, se já é velho.
		troca := an.mapeando && captura.Mudou(an.tentou, mini) && agora.Sub(an.mapaIni) >= mapaTroca
		pedir := !an.valido && (!an.mapeando || troca) && agora.Sub(paradaDesde) >= parada-mapaTick/2 && agora.Sub(an.mapaFim) >= folga
		a.mu.Unlock()
		if !pedir {
			continue
		}
		jpg, err := captura.JPEG(captura.Reduzir(img, a.c.MaxLado), 70)
		if err != nil {
			continue
		}
		a.pedirMapa(ctx, mini, jpg)
	}
}

// pedirMapa dispara agora o mapa da tela `mini` (jpg sem mira nem desenhos).
// Não faz nada se já existe mapa ou pedido em curso para essa tela; um pedido
// em curso para outra tela é cancelado, porque a resposta dele não serve mais.
func (a *Agente) pedirMapa(ctx context.Context, mini captura.Miniatura, jpg []byte) {
	if a.c.Mapear == nil || len(jpg) == 0 {
		return
	}
	a.mu.Lock()
	an := &a.ant
	an.ultima = mini
	if an.es != nil && !captura.Mudou(an.de, mini) {
		an.valido = true
		a.mu.Unlock()
		return
	}
	an.valido = false
	if an.mapeando && !captura.Mudou(an.tentou, mini) {
		a.mu.Unlock()
		return
	}
	if an.mapaCancel != nil {
		an.mapaCancel()
	}
	cctx, cancel := context.WithTimeout(ctx, mapaTimeout)
	an.ger++
	g, pronto := an.ger, make(chan struct{})
	an.mapeando, an.tentou, an.mapaIni, an.mapaPronto, an.mapaCancel = true, mini, time.Now(), pronto, cancel
	a.mu.Unlock()
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer cancel()
		defer close(pronto)
		a.mapear(cctx, g, mini, jpg)
	}()
}

// mapearComReserva pede o mapa e, se a resposta demora mais que o normal,
// pede de novo em paralelo: vale a primeira que der certo.
//
// Medido em 2026-12-21 (TestRealVoz composto): o mapa leva 2,3 a 3,5 s, mas 2
// em 10 pedidos levaram 11 s ou estouraram os 12 s, e sem mapa o Pilot fica
// cego para a fala parcial durante esse tempo todo.
func (a *Agente) mapearComReserva(ctx context.Context, jpg []byte) ([]mapa.Elemento, error) {
	type resp struct {
		es  []mapa.Elemento
		err error
	}
	ch := make(chan resp, 2)
	pedir := func() {
		es, err := a.c.Mapear(ctx, jpg)
		ch <- resp{es, err}
	}
	go pedir()
	emCurso, reserva := 1, false
	t := time.NewTimer(mapaReserva)
	defer t.Stop()
	var ultimo error
	for emCurso > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-t.C:
			if !reserva {
				reserva = true
				emCurso++
				a.logf("mapa: sem resposta em %v, pedindo de novo em paralelo", mapaReserva)
				go pedir()
			}
		case r := <-ch:
			emCurso--
			if r.err == nil {
				return r.es, nil
			}
			// Erro não dispara a reserva: quem decide quando pedir de novo é
			// o laçoMapa, com a folga que protege o limite do gateway.
			ultimo = r.err
		}
	}
	return nil, ultimo
}

func (a *Agente) mapear(ctx context.Context, g int, mini captura.Miniatura, jpg []byte) {
	t0 := time.Now()
	es, err := a.mapearComReserva(ctx, jpg)
	ms := time.Since(t0).Milliseconds()
	a.mu.Lock()
	an := &a.ant
	atual := g == an.ger
	if atual {
		an.mapeando, an.mapaFim, an.mapaCancel = false, time.Now(), nil
	}
	// Resposta de pedido trocado só vale se, por acaso, a tela voltou a ser a dele.
	guarda := err == nil && (atual || !captura.Mudou(mini, an.ultima))
	if guarda {
		an.es, an.de = es, mini
		an.valido = !captura.Mudou(mini, an.ultima)
	}
	valido, texto := an.valido, an.texto
	a.mu.Unlock()
	if err != nil {
		if atual && ctx.Err() == nil {
			a.logf("mapa (%d ms): %v", ms, err)
		}
		return
	}
	if !guarda {
		return
	}
	a.logf("mapa: %d elementos em %d ms (tela atual=%v)", len(es), ms, valido)
	if a.evento != nil {
		a.evento("mapa", map[string]any{"elementos": len(es), "ms": ms, "atual": valido})
	}
	// O mapa chegou no meio de uma fala: o que já foi dito vale.
	if valido && texto != "" {
		a.reagir(texto)
	}
}

// mapaEmCurso devolve o canal que fecha quando o pedido de mapa DESTA tela
// terminar, ou nil se não há pedido em curso para ela.
func (a *Agente) mapaEmCurso(mini captura.Miniatura) <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.ant.mapeando || captura.Mudou(a.ant.tentou, mini) {
		return nil
	}
	return a.ant.mapaPronto
}

// mapaDaTela devolve o mapa se ele descreve a tela da miniatura dada.
func (a *Agente) mapaDaTela(mini captura.Miniatura) []mapa.Elemento {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ant.es == nil || captura.Mudou(a.ant.de, mini) {
		return nil
	}
	return a.ant.es
}

// alvoNoMapa resolve a descrição de um alvo de clique no mapa da tela atual,
// sem visão. gx, gy é a coordenada que o modelo ao vivo mandou (grade 0-1000,
// negativa se não mandou). Só responde quando há duas evidências que
// concordam; senão ok=false e quem resolve é o localizador de visão:
//
//   - a descrição inteira é o rótulo (ou ordinal + grupo) de um elemento;
//   - o elemento sob a coordenada do modelo é o mesmo que a fala apontou;
//   - o modelo de texto escolhe, pela descrição, o elemento sob a coordenada.
//
// A coordenada sozinha não basta: o modelo ao vivo erra cards vizinhos.
func (a *Agente) alvoNoMapa(ctx context.Context, mini captura.Miniatura, alvo string, gx, gy float64) (x, y int, origem string, ok bool) {
	if x, y, origem, ok = a.alvoNoMapaLocal(mini, alvo, gx, gy); ok {
		return x, y, origem, true
	}
	es := a.mapaDaTela(mini)
	if es == nil || a.c.Decidir == nil || gx < 0 || gy < 0 {
		return 0, 0, "", false
	}
	sob, temSob := mapa.Em(es, gx, gy, 4)
	if !temSob {
		return 0, 0, "", false
	}
	cctx, cancel := context.WithTimeout(ctx, decisaoTimeout)
	defer cancel()
	t0 := time.Now()
	i, err := a.c.Decidir(cctx, alvo, es)
	if err != nil || i != sob {
		a.logf("mapa: decisão para %q deu %d em %d ms (sob a coordenada: %d; erro: %v)", alvo, i, time.Since(t0).Milliseconds(), sob, err)
		return 0, 0, "", false
	}
	x, y = a.pxElemento(es[sob])
	return x, y, fmt.Sprintf("decisão em %d ms + coordenada", time.Since(t0).Milliseconds()), true
}

// alvoNoMapaLocal é a parte de alvoNoMapa que não chama modelo nenhum
// (microssegundos): as duas primeiras evidências.
func (a *Agente) alvoNoMapaLocal(mini captura.Miniatura, alvo string, gx, gy float64) (x, y int, origem string, ok bool) {
	es := a.mapaDaTela(mini)
	if es == nil {
		return 0, 0, "", false
	}
	if i, ok := mapa.Descreve(alvo, es); ok {
		x, y = a.pxElemento(es[i])
		return x, y, "descrição", true
	}
	if gx < 0 || gy < 0 {
		return 0, 0, "", false
	}
	sob, temSob := mapa.Em(es, gx, gy, 4)
	if !temSob {
		return 0, 0, "", false
	}
	a.mu.Lock()
	falado, recente := a.ant.idx, time.Since(a.ant.em) < 15*time.Second
	a.mu.Unlock()
	if recente && falado == sob {
		x, y = a.pxElemento(es[sob])
		return x, y, "fala + coordenada", true
	}
	return 0, 0, "", false
}

func (a *Agente) pxElemento(e mapa.Elemento) (int, int) {
	cx, cy := e.Centro()
	return ferramentas.Pixel(cx, a.w), ferramentas.Pixel(cy, a.h)
}

// busca é uma procura de alvo pelo localizador de visão disparada ANTES de o
// modelo ao vivo pedir o clique. Os campos de resultado só valem depois que
// `pronto` fecha.
type busca struct {
	alvo   string
	de     captura.Miniatura // a tela em que a procura foi feita
	pronto chan struct{}
	cancel context.CancelFunc
	ini    time.Time

	gx, gy float64 // grade 0-1000
	ok     bool    // false = o localizador diz que o alvo não está na tela
	err    error
	ms     int64
}

const buscaTimeout = 15 * time.Second

// esperaLocalizador é quanto o clique espera pelo localizador antes de usar a
// coordenada que o próprio modelo da Live deu. Medido em 2026-12-21 com um
// quadro real (13 alvos): o modelo da Live (barroso-live) responde em 0,6 s
// com mediana de erro de 4 na grade 0-1000, e o localizador levou 4,5 a 10 s
// (gemini-3.1-flash-lite sob 503). O quadro com a mira que volta na resposta
// deixa o modelo corrigir se errar.
const esperaLocalizador = 2 * time.Second

// especular começa a procurar o alvo do PRÓXIMO passo (parâmetro next de act)
// na tela que acabou de assentar, em paralelo ao raciocínio do modelo ao vivo
// (medido: 1,0 a 1,7 s entre a resposta de uma ação e o pedido da seguinte, o
// mesmo que o localizador leva). Quando o pedido do clique chega, a posição
// já está pronta ou quase. O cursor do Pilot já vai para lá; o clique
// continua esperando o modelo ao vivo pedir.
func (a *Agente) especular(mini captura.Miniatura, jpg []byte, alvo string) {
	alvo = strings.TrimSpace(alvo)
	if alvo == "" || len(jpg) == 0 {
		return
	}
	// O mapa pronto resolve sem visão.
	if x, y, _, ok := a.alvoNoMapaLocal(mini, alvo, -1, -1); ok {
		a.cursorProximo(nil, x, y, alvo, "mapa", 0)
		return
	}
	if a.c.Localizar == nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.base(), buscaTimeout)
	b := &busca{alvo: alvo, de: mini, pronto: make(chan struct{}), cancel: cancel, ini: time.Now()}
	a.mu.Lock()
	if v := a.ant.esp; v != nil {
		v.cancel() // só uma procura especulativa por vez
	}
	a.ant.esp = b
	fala := a.fala.String()
	a.mu.Unlock()
	if len(fala) > 200 {
		fala = fala[len(fala)-200:]
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer cancel()
		b.gx, b.gy, b.ok, b.err = a.c.Localizar(ctx, jpg, alvo, strings.TrimSpace(fala))
		b.ms = time.Since(b.ini).Milliseconds()
		close(b.pronto)
		if b.err != nil {
			if ctx.Err() == nil {
				a.logf("especulativo %q (%d ms): %v", alvo, b.ms, b.err)
			}
			return
		}
		a.logf("especulativo %q em %d ms: achou=%v", alvo, b.ms, b.ok)
		if b.ok {
			a.cursorProximo(b, ferramentas.Pixel(b.gx, a.w), ferramentas.Pixel(b.gy, a.h), alvo, "localizador", b.ms)
		}
	}()
}

// cursorProximo leva o cursor do Pilot ao alvo previsto do próximo passo, se
// nenhuma ferramenta está em curso, o usuário não assumiu o controle e (para
// procura especulativa) ela ainda é a mais nova.
func (a *Agente) cursorProximo(b *busca, x, y int, alvo, origem string, ms int64) {
	a.mu.Lock()
	vale := !a.pausado && (b == nil || a.ant.esp == b)
	a.mu.Unlock()
	if !vale || (b != nil && a.ocupa.Load()) {
		return
	}
	a.c.Host.Cursor(x, y, true)
	if a.evento != nil {
		a.evento("cursor_proximo", map[string]any{"alvo": alvo, "origem": origem, "ms": ms, "x": x, "y": y})
	}
}

// especulado devolve a procura especulativa que serve para este alvo nesta
// tela, ou nil.
func (a *Agente) especulado(mini captura.Miniatura, alvo string) *busca {
	a.mu.Lock()
	b := a.ant.esp
	a.mu.Unlock()
	if b == nil || !mapa.MesmoAlvo(b.alvo, alvo) || captura.Mudou(b.de, mini) {
		return nil
	}
	return b
}
