package agente

import (
	"context"
	"fmt"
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
// Nada aqui clica: o clique continua sendo decisão do modelo ao vivo.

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
	tentou   captura.Miniatura // tela do último pedido (certo ou não)

	seq   int    // muda a cada fala: resposta atrasada de fala antiga é descartada
	texto string // texto parcial da fala em curso
	idx   int    // elemento para onde o cursor antecipado foi nesta fala; -1 = nenhum
	nPal  int    // quantas palavras a fala tinha quando idx foi escolhido
	em    time.Time

	decidindo bool
	decPend   bool // chegou texto novo enquanto a decisão estava em curso
	decN      int  // palavras do último texto mandado para decidir
	decSeq    int
}

// Intervalos do mapa. Ativo = o usuário falou ou o Pilot agiu há pouco.
const (
	mapaTick         = 300 * time.Millisecond
	mapaAtivoPor     = 20 * time.Second
	mapaFolgaAtivo   = 500 * time.Millisecond
	mapaFolgaOcioso  = 8 * time.Second
	mapaParadoOcioso = 2 * time.Second
	mapaTimeout      = 12 * time.Second
	decisaoTimeout   = 4 * time.Second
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
	a.ant.seq++
	a.ant.texto, a.ant.idx, a.ant.nPal, a.ant.decN, a.ant.decPend = "", -1, 0, 0, false
	a.mu.Unlock()
}

// AoParcial recebe o texto da fala em curso (o texto inteiro até agora, que
// pode ser reescrito). Não bloqueia: casa com o mapa localmente e, se não
// casar, dispara a decisão em segundo plano.
func (a *Agente) AoParcial(texto string) {
	if a.c.Mapear == nil {
		return
	}
	a.mu.Lock()
	an := &a.ant
	an.texto = texto
	es, valido, seq, idx := an.es, an.valido, an.seq, an.idx
	a.mu.Unlock()
	if a.evento != nil {
		a.evento("parcial", map[string]any{"texto": texto})
	}
	// Com uma ferramenta em curso o cursor é dela; e mapa de tela antiga
	// apontaria para onde o alvo não está mais.
	if !valido || len(es) == 0 || a.ocupa.Load() {
		return
	}
	n := len(mapa.Palavras(texto))
	if ac, ok := mapa.Seguir(texto, es); ok {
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
	a.pedirDecisao(seq, n, texto, es)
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
		a.AoParcial(atual)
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
		pedir := !an.valido && !an.mapeando && agora.Sub(paradaDesde) >= parada-mapaTick/2 && agora.Sub(an.mapaFim) >= folga
		if pedir {
			an.mapeando, an.tentou = true, mini
		}
		a.mu.Unlock()
		if !pedir {
			continue
		}
		jpg, err := captura.JPEG(captura.Reduzir(img, a.c.MaxLado), 70)
		if err != nil {
			a.mu.Lock()
			a.ant.mapeando = false
			a.mu.Unlock()
			continue
		}
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.mapear(ctx, mini, jpg)
		}()
	}
}

func (a *Agente) mapear(ctx context.Context, mini captura.Miniatura, jpg []byte) {
	cctx, cancel := context.WithTimeout(ctx, mapaTimeout)
	t0 := time.Now()
	es, err := a.c.Mapear(cctx, jpg)
	cancel()
	ms := time.Since(t0).Milliseconds()
	a.mu.Lock()
	an := &a.ant
	an.mapeando, an.mapaFim = false, time.Now()
	if err == nil {
		an.es, an.de = es, mini
		an.valido = !captura.Mudou(mini, an.ultima)
	}
	valido, texto := an.valido, an.texto
	a.mu.Unlock()
	if err != nil {
		if ctx.Err() == nil {
			a.logf("mapa (%d ms): %v", ms, err)
		}
		return
	}
	a.logf("mapa: %d elementos em %d ms (tela atual=%v)", len(es), ms, valido)
	if a.evento != nil {
		a.evento("mapa", map[string]any{"elementos": len(es), "ms": ms, "atual": valido})
	}
	// O mapa chegou no meio de uma fala: o que já foi dito vale.
	if valido && texto != "" {
		a.AoParcial(texto)
	}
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
	es := a.mapaDaTela(mini)
	if es == nil {
		return 0, 0, "", false
	}
	px := func(i int) (int, int) {
		cx, cy := es[i].Centro()
		return ferramentas.Pixel(cx, a.w), ferramentas.Pixel(cy, a.h)
	}
	if i, ok := mapa.Descreve(alvo, es); ok {
		x, y = px(i)
		return x, y, "descrição", true
	}
	sob, temSob := -1, false
	if gx >= 0 && gy >= 0 {
		sob, temSob = mapa.Em(es, gx, gy, 4)
	}
	if !temSob {
		return 0, 0, "", false
	}
	a.mu.Lock()
	falado, recente := a.ant.idx, time.Since(a.ant.em) < 15*time.Second
	a.mu.Unlock()
	if recente && falado == sob {
		x, y = px(sob)
		return x, y, "fala + coordenada", true
	}
	if a.c.Decidir == nil {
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
	x, y = px(sob)
	return x, y, fmt.Sprintf("decisão em %d ms + coordenada", time.Since(t0).Milliseconds()), true
}
