package agente

import (
	"context"
	"strings"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// Este arquivo é o CLIQUE ANTECIPADO: o Pilot clica assim que o alvo de um
// clique simples fica claro no texto parcial da fala, sem esperar o modelo ao
// vivo.
//
// Causa medida (TestRealVoz, cenário composto, fala de 6,9 s): o modelo ao
// vivo só chama `act` depois que o turno de voz fecha (fim da fala + ~0,9 s
// de VAD). O alvo do 1º passo estava claro em 1,4 s e o cursor chegava nele
// em 1,9 s, mas o clique saía em 7,9 a 8,3 s: 6,6 a 6,9 s depois da palavra.
//
// Regras, todas conservadoras (na dúvida o clique fica com o modelo ao vivo):
//   - só clique simples, em modo Dirige, com o usuário sem as mãos no mouse;
//   - só quando mapa.CliqueClaro aceita a frase e o rótulo foi dito ao pé da
//     letra num mapa que ainda descreve a tela;
//   - alvo de rótulo arriscado (excluir, enviar, pagar, fechar, cancelar...)
//     espera a frase acabar: um clique errado ali não tem volta;
//   - o alvo precisa ficar parado por um tempo de assentamento (velocidade),
//     que é a chance de o usuário se corrigir ("o Cancelar. Não, o Salvar");
//   - quando o modelo ao vivo pede depois o mesmo clique, recebe `ja_feito`
//     em vez de clicar de novo; quando ele age de verdade nesta fala, o
//     clique antecipado sai do caminho.

// Velocidade é o quanto o Pilot espera antes de agir sobre a fala parcial.
type Velocidade int32

const (
	// Equilibrada (padrão): clica 350 ms depois de o alvo ficar claro.
	Equilibrada Velocidade = iota
	// Deliberada: nunca clica antes de o modelo ao vivo pedir.
	Deliberada
	// Rapida: clica 150 ms depois de o alvo ficar claro.
	Rapida
)

// NomeVelocidade devolve o nome mostrado ao usuário.
func NomeVelocidade(v Velocidade) string {
	switch v {
	case Deliberada:
		return "Deliberado"
	case Rapida:
		return "Rápido"
	}
	return "Equilibrado"
}

// ChaveVelocidade é o nome da velocidade no config.json ("speed").
func ChaveVelocidade(v Velocidade) string {
	switch v {
	case Deliberada:
		return "deliberate"
	case Rapida:
		return "fast"
	}
	return "balanced"
}

// VelocidadeDe lê a velocidade de um texto de configuração ("deliberate",
// "balanced", "fast" e os nomes em português). Texto desconhecido dá a padrão.
func VelocidadeDe(s string) Velocidade {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "deliberate", "deliberado", "deliberada", "devagar", "lento":
		return Deliberada
	case "fast", "rapido", "rápido", "rapida", "rápida":
		return Rapida
	}
	return Equilibrada
}

// Velocidade devolve a velocidade em uso.
func (a *Agente) Velocidade() Velocidade { return Velocidade(a.vel.Load()) }

// DefinirVelocidade troca a velocidade; vale a partir da próxima fala parcial.
func (a *Agente) DefinirVelocidade(v Velocidade) {
	a.vel.Store(int32(v))
	a.marco("velocidade", map[string]any{"velocidade": NomeVelocidade(v)})
	a.mostrarRitmo()
}

const (
	// cliqueCresce é o assentamento quando o rótulo dito é o começo de outro
	// mais longo ("Salvar" com "Salvar como" na tela).
	cliqueCresce = 700 * time.Millisecond
	// herancaIntencao: por quanto tempo uma fala sem verbo ("Não, o outro, o
	// Salvar") herda o pedido de clique da fala anterior.
	herancaIntencao = 6 * time.Second
	// feitoVale: por quanto tempo um clique antecipado espera o modelo ao
	// vivo pedir o mesmo clique.
	feitoVale = 20 * time.Second
	// maxAvisos: quantas vezes o mesmo clique antecipado responde `ja_feito`
	// na mesma fala antes de o pedido repetido valer como pedido novo.
	maxAvisos = 3
	// esperaCorrecao: quanto um clique do modelo ao vivo espera pelas
	// primeiras palavras de uma fala que acabou de começar.
	esperaCorrecao = 700 * time.Millisecond
	// liveAtivo: ação real do modelo ao vivo há menos que isto = ele está no
	// meio de uma tarefa.
	liveAtivo = 2500 * time.Millisecond
)

// feito é um clique antecipado que o modelo ao vivo ainda pode pedir de novo.
type feito struct {
	rotulo       string
	idx          int
	es           []mapa.Elemento // o mapa da tela em que o clique foi dado
	x, y         int
	em           time.Time
	reivindicado bool
	// seqAviso é a fala em que o modelo ao vivo foi avisado deste clique e
	// avisos quantas vezes: enquanto o usuário não fala de novo, pedir o
	// mesmo clique outra vez é o modelo confuso, não um pedido novo.
	seqAviso int
	avisos   int
}

// assentamento devolve quanto o alvo precisa ficar parado antes do clique
// antecipado; pode=false quando a velocidade não antecipa cliques.
func (a *Agente) assentamento() (d time.Duration, pode bool) {
	switch a.Velocidade() {
	case Deliberada:
		return 0, false
	case Rapida:
		return 150 * time.Millisecond, true
	}
	return 350 * time.Millisecond, true
}

// cancelarCliquePendente desarma o clique antecipado agendado, se houver.
// Chamar com a.mu preso.
func (an *antecipacao) cancelarCliquePendente() {
	if an.clqAtivo {
		an.clqGer++
		an.clqAtivo = false
	}
}

// talvezClicar agenda o clique antecipado no alvo `ac` se a fala o pede com
// clareza. É chamado a cada texto parcial: o mesmo alvo mantém o agendamento
// (o relógio não recomeça enquanto o usuário continua falando), um alvo
// diferente troca, e uma frase que deixou de ser clara desarma.
func (a *Agente) talvezClicar(seq int, texto string, ac mapa.Achado, es []mapa.Elemento) {
	espera, pode := a.assentamento()
	if !pode || a.c.Modo != politica.Dirige || ac.Indice < 0 || ac.Indice >= len(es) {
		return
	}
	e := es[ac.Indice]
	a.mu.Lock()
	an := &a.ant
	if seq != an.seq {
		a.mu.Unlock()
		return
	}
	claro := mapa.CliqueClaro(texto, an.cons, ac, e, time.Now().Before(an.herdaAte))
	if claro {
		an.intencaoEm = time.Now()
	}
	if !claro || a.pausado || an.cedeuSeq == seq || mapa.Arriscado(e.Rotulo) || mapa.Segura(texto, ac.Fim) {
		an.cancelarCliquePendente()
		a.mu.Unlock()
		return
	}
	if an.clqAtivo && an.clqSeq == seq && an.clqIdx == ac.Indice && an.clqFim == ac.Fim {
		a.mu.Unlock()
		return
	}
	an.clqGer++
	g := an.clqGer
	an.clqAtivo, an.clqSeq, an.clqIdx, an.clqFim, an.clqDesde = true, seq, ac.Indice, ac.Fim, time.Now()
	// O usuário já disse pelo menos duas palavras depois do alvo sem se
	// corrigir (Segura olhou): o assentamento já passou enquanto ele falava.
	// É o caso do passo seguinte, cujo mapa chegou depois de a frase andar.
	if mapa.NPalavras(texto) >= ac.Fim+2 {
		espera = 30 * time.Millisecond
	}
	raiz := a.raiz
	a.mu.Unlock()
	if raiz == nil {
		raiz = context.Background()
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		for espera > 0 {
			select {
			case <-raiz.Done():
				return
			case <-time.After(espera):
			}
			espera = a.dispararClique(raiz, g)
		}
	}()
}

// dispararClique confere de novo, com o texto mais recente, se o clique
// agendado de geração g ainda vale e o executa. Devolve quanto esperar para
// tentar de novo (0 = acabou, clicou ou desistiu).
func (a *Agente) dispararClique(raiz context.Context, g int) time.Duration {
	a.vez.Lock()
	defer a.vez.Unlock()
	a.mu.Lock()
	an := &a.ant
	if g != an.clqGer || !an.clqAtivo {
		a.mu.Unlock()
		return 0
	}
	seq, texto, es, cons := an.seq, an.texto, an.es, an.cons
	herdada := time.Now().Before(an.herdaAte)
	vale := seq == an.clqSeq && an.valido && !a.pausado && an.cedeuSeq != seq
	idx, fim, desde := an.clqIdx, an.clqFim, an.clqDesde
	a.mu.Unlock()
	desistir := func(motivo string) time.Duration {
		a.mu.Lock()
		if g == a.ant.clqGer {
			a.ant.clqAtivo = false
		}
		a.mu.Unlock()
		if motivo != "" {
			a.logf("clique antecipado: desisti (%s)", motivo)
		}
		return 0
	}
	if !vale || a.ocupa.Load() || a.c.Modo != politica.Dirige {
		return desistir("")
	}
	if _, pode := a.assentamento(); !pode {
		return desistir("")
	}
	ac, ok := mapa.SeguirDe(texto, cons, es)
	if !ok || ac.Indice != idx || ac.Fim != fim || idx >= len(es) {
		return desistir("o alvo mudou")
	}
	e := es[idx]
	// A frase é a mesma de quando o clique foi agendado, salvo o que o usuário
	// disse depois: uma correção ou um complemento desarma.
	if !mapa.CliqueClaro(texto, cons, ac, e, herdada) || mapa.Arriscado(e.Rotulo) || mapa.Segura(texto, fim) {
		return desistir("a frase mudou")
	}
	if mapa.PodeCrescer(texto, fim, es, idx) {
		if falta := cliqueCresce - time.Since(desde); falta > 0 {
			return falta
		}
	}
	// A tela ainda é a que o mapa descreve?
	img, err := a.c.Host.Capturar()
	if err != nil {
		return desistir("sem captura")
	}
	antes := captura.NovaMiniatura(img)
	if a.mapaDaTela(antes) == nil {
		return desistir("a tela mudou")
	}
	cx, cy := e.Centro()
	if m := a.disjuntor("click", sessao.Chamada{Args: map[string]any{"x": cx, "y": cy}}); m != "" {
		return desistir("disjuntor")
	}
	x, y := a.pxElemento(e)
	ctx, cancel := context.WithCancel(raiz)
	defer cancel()
	a.mu.Lock()
	a.ant.clqAtivo = false
	a.cancelAcao = cancel
	a.antesAcao, a.acaoEm = antes, time.Now()
	a.agindoAte = time.Now().Add(30 * time.Second)
	a.mu.Unlock()
	a.ocupa.Store(true)
	defer func() {
		a.ocupa.Store(false)
		a.mu.Lock()
		a.cancelAcao = nil
		a.mu.Unlock()
	}()
	// Título provisório: o do modelo ao vivo só chega depois do fim da fala.
	a.definirTitulo("Clicar em "+strings.Join(primeiras(strings.Fields(e.Rotulo), 2), " "), true)
	a.c.Host.Barra(host.Agindo, "clicar em "+e.Rotulo)
	if err := a.injetar(ctx, "click", "click", x, y, 0, 0, map[string]any{"_origem": "ouvido"}, ""); err != nil {
		a.logf("clique antecipado em %q: %v", e.Rotulo, err)
		return 0
	}
	ms := time.Since(desde).Milliseconds()
	a.mu.Lock()
	an = &a.ant
	a.agindoAte = time.Now().Add(3 * time.Second)
	if an.seq == seq {
		// O que foi dito até aqui está feito: o resto da fala é o passo seguinte.
		an.cons, an.idx, an.nPal = fim, -1, 0
	}
	vivos := an.feitos[:0]
	for _, f := range an.feitos {
		if time.Since(f.em) < feitoVale {
			vivos = append(vivos, f)
		}
	}
	an.feitos = append(vivos, feito{rotulo: e.Rotulo, idx: idx, es: es, x: x, y: y, em: time.Now()})
	a.mu.Unlock()
	a.logf("clique antecipado: %q -> %q em (%d,%d), %d ms depois de o alvo ficar claro", texto, e.Rotulo, x, y, ms)
	a.marco("clique_antecipado", map[string]any{"alvo": e.Rotulo, "x": x, "y": y, "texto": texto, "ms": ms})
	_, nova, limpo := a.esperarTela(ctx, antes, x, y)
	a.mu.Lock()
	pausado := a.pausado
	a.mu.Unlock()
	if !pausado {
		a.ouvindo()
	}
	// Nenhuma ferramenta está em curso: o quadro novo vai para o modelo ao
	// vivo como vídeo, para ele ver o que já foi feito.
	a.mu.Lock()
	jpg := a.quadroResp
	a.quadroResp = nil
	a.mu.Unlock()
	if jpg != nil && ctx.Err() == nil {
		a.enviarQuadro(nova, jpg)
	}
	if limpo != nil && ctx.Err() == nil {
		a.pedirMapa(raiz, nova, limpo)
	}
	// O passo seguinte da mesma fala, se o mapa ainda vale (a tela não mudou);
	// se mudou, mapear chama reagir quando o mapa novo chegar.
	a.mu.Lock()
	atual, mesma := a.ant.texto, a.ant.seq == seq
	a.mu.Unlock()
	if mesma && atual != "" {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.reagir(atual)
		}()
	}
	return 0
}

// ceder tira o clique antecipado do caminho nesta fala: o modelo ao vivo
// começou a agir de verdade, e dois motoristas no mesmo pedido se atropelam.
func (a *Agente) ceder() {
	a.mu.Lock()
	a.ant.cedeuSeq = a.ant.seq
	a.ant.cancelarCliquePendente()
	a.mu.Unlock()
}

// corrigindo diz se o usuário está, neste instante, trocando de alvo ("Não,
// o outro...") e o clique que o modelo ao vivo pede agora é do pedido antigo:
// a fala em curso começa com uma correção e ainda não nomeou esse alvo. O
// modelo ao vivo fecha o turno na pausa antes da correção e clicaria no alvo
// que o usuário acabou de desdizer (medido no cenário "correcao").
func (a *Agente) corrigindo(ctx context.Context, what string) bool {
	ler := func() (texto string, es []mapa.Elemento, falando bool, idade time.Duration, cons int) {
		a.mu.Lock()
		defer a.mu.Unlock()
		an := &a.ant
		return an.texto, an.es, an.falando, time.Since(an.falaIni), an.cons
	}
	texto, es, falando, idade, cons := ler()
	// O usuário voltou a falar agora e o ouvido ainda não entregou palavra
	// nenhuma: espera um instante pelo começo da frase antes de clicar.
	for fim := time.Now().Add(esperaCorrecao); falando && texto == "" && idade < 2*esperaCorrecao && time.Now().Before(fim); {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(40 * time.Millisecond):
		}
		texto, es, falando, idade, cons = ler()
	}
	// cons > 0: a correção já foi resolvida por um clique antecipado.
	if texto == "" || !falando || cons > 0 {
		return false
	}
	ps := mapa.Palavras(texto)
	if len(ps) > 3 {
		ps = ps[:3]
	}
	if !mapa.Corrigiu(strings.Join(ps, " "), 0) {
		return false
	}
	// O alvo pedido é o que a correção acabou de nomear: não é pedido antigo.
	if ac, ok := mapa.Casar(texto, es); ok {
		if d, okd := mapa.Casar(what, es); okd && d.Indice == ac.Indice {
			return false
		}
	}
	return true
}

// feitosPendentes lista os cliques antecipados que o modelo ao vivo ainda não
// reconheceu e os dá por avisados. Vazio = nada a avisar.
func (a *Agente) feitosPendentes() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var rs []string
	for i := range a.ant.feitos {
		f := &a.ant.feitos[i]
		if f.reivindicado || time.Since(f.em) > feitoVale {
			continue
		}
		f.reivindicado, f.seqAviso = true, a.ant.seq
		rs = append(rs, "\""+f.rotulo+"\"")
	}
	return strings.Join(rs, ", ")
}

// jaFeito responde ao modelo ao vivo quando ele pede um clique que o Pilot já
// deu enquanto o usuário falava. Devolve nil quando o pedido é novo.
func (a *Agente) jaFeito(c sessao.Chamada) map[string]any {
	what := strings.TrimSpace(str(c.Args, "what"))
	if what == "" {
		return nil
	}
	a.mu.Lock()
	rotulo := ""
	seq := a.ant.seq
	var todos []string
	for i := range a.ant.feitos {
		f := &a.ant.feitos[i]
		if time.Since(f.em) > feitoVale {
			continue
		}
		todos = append(todos, "\""+f.rotulo+"\"")
		if rotulo != "" || (f.reivindicado && (f.seqAviso != seq || f.avisos >= maxAvisos)) {
			continue
		}
		if ac, ok := mapa.Casar(what, f.es); ok && ac.Indice == f.idx {
			// Os cliques anteriores a este também ficam reconhecidos: o
			// modelo já está no passo deste.
			for j := 0; j <= i; j++ {
				if g := &a.ant.feitos[j]; !g.reivindicado {
					g.reivindicado, g.seqAviso = true, seq
				}
			}
			f.seqAviso = seq
			f.avisos++
			rotulo = f.rotulo
		}
	}
	a.mu.Unlock()
	if rotulo == "" {
		return nil
	}
	if mini, jpg, err := a.capturar(); err == nil {
		a.entregarQuadro(mini, jpg)
	}
	a.logf("já feito: o modelo pediu %q, clicado antes em %q", what, rotulo)
	a.marco("ja_feito", map[string]any{"alvo": what, "rotulo": rotulo})
	return map[string]any{
		"ok": true, "ja_feito": true,
		"nota": "já feito enquanto o usuário falava. O Pilot já clicou, nesta ordem, em: " + strings.Join(todos, ", ") + ". Não repita nenhum desses cliques nem volte atrás. A tela anexa é a atual, já depois deles: faça só o passo do pedido que ainda falta; se não falta nenhum, chame done.",
	}
}

// primeiras devolve no máximo n itens do começo de ps.
func primeiras(ps []string, n int) []string {
	if len(ps) > n {
		return ps[:n]
	}
	return ps
}
