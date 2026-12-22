package agente

import (
	"context"
	"runtime"
	"strings"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
)

// Comandos de voz tratados aqui mesmo, sem passar pelo modelo: são ordens sobre
// o próprio Pilot, que precisam valer na hora e não podem depender de o modelo
// entender.

// frasesGravacao são as formas faladas de desligar e de ligar a gravação da
// sessão, já em palavras sem acento (mapa.Palavras).
var frasesGravacao = []struct {
	frase string
	ligar bool
}{
	{"para de gravar", false}, {"pare de gravar", false}, {"parar de gravar", false},
	{"para a gravacao", false}, {"pare a gravacao", false}, {"parar a gravacao", false},
	{"desliga a gravacao", false}, {"desligue a gravacao", false}, {"desligar a gravacao", false},
	{"nao grava", false}, {"nao grave", false}, {"sem gravar", false},
	{"volta a gravar", true}, {"volte a gravar", true}, {"voltar a gravar", true},
	{"liga a gravacao", true}, {"ligue a gravacao", true}, {"ligar a gravacao", true},
	{"grava a sessao", true}, {"grave a sessao", true}, {"gravar a sessao", true},
	{"comeca a gravar", true}, {"comece a gravar", true},
}

// comandoGravar acha no texto a última ordem de gravação. ok=false: nenhuma.
func comandoGravar(texto string) (ligar, ok bool) {
	s := " " + strings.Join(mapa.Palavras(texto), " ") + " "
	ult := -1
	for _, f := range frasesGravacao {
		if i := strings.LastIndex(s, " "+f.frase+" "); i > ult {
			ult, ligar, ok = i, f.ligar, true
		}
	}
	return ligar, ok
}

// comandoGravacao procura a ordem no que a sessão ao vivo transcreveu. A
// transcrição chega em pedaços, então a ordem é procurada no fim do texto
// acumulado; achada, o acumulado é esquecido para ela não valer duas vezes.
func (a *Agente) comandoGravacao(t string) {
	if a.c.Gravar == nil {
		return
	}
	a.mu.Lock()
	a.cmdBuf += t
	if r := []rune(a.cmdBuf); len(r) > 120 {
		a.cmdBuf = string(r[len(r)-120:])
	}
	ligar, ok := comandoGravar(a.cmdBuf)
	if ok {
		a.cmdBuf = ""
	}
	a.mu.Unlock()
	if ok {
		a.gravar(ligar, "voz")
	}
}

// comandosParciais procura, no texto parcial da fala em curso, as ordens que
// o Pilot cumpre sozinho.
func (a *Agente) comandosParciais(texto string) {
	a.comandoGravacaoParcial(texto)
	a.comandoLocalParcial(texto)
}

// comandoGravacaoParcial procura a ordem no texto parcial da fala em curso (o
// ouvido entrega antes da sessão ao vivo). Vale uma vez por fala.
func (a *Agente) comandoGravacaoParcial(texto string) {
	if a.c.Gravar == nil {
		return
	}
	ligar, ok := comandoGravar(texto)
	if !ok {
		return
	}
	a.mu.Lock()
	ja := a.cmdSeq == a.ant.seq+1
	a.cmdSeq = a.ant.seq + 1
	a.cmdBuf = ""
	a.mu.Unlock()
	if !ja {
		a.gravar(ligar, "voz")
	}
}

// gravar liga ou desliga a gravação local e avisa no painel.
func (a *Agente) gravar(ligar bool, origem string) {
	if a.c.Gravar == nil {
		return
	}
	a.c.Gravar(ligar)
	a.logf("gravação ligada=%v (%s)", ligar, origem)
	if a.pn != nil {
		if ligar {
			a.pn.Balao("gravacao", "Gravando a sessão (só neste computador).")
		} else {
			a.pn.Balao("gravacao", "Gravação desligada.")
		}
	}
}

// ---------------------------------------------------------------- para, limpa, desfaz

// comandoLocal é uma ordem curta que o Pilot cumpre sozinho, na hora, quando
// ela é a fala inteira: "para", "limpa", "desfaz" e a troca de velocidade.
type comandoLocal int

const (
	cmdNenhum comandoLocal = iota
	cmdParar
	cmdLimpar
	cmdDesfazer
	cmdRapido
	cmdEquilibrado
	cmdDeliberado
)

// enchimento são palavras que não mudam a ordem ("para aí, por favor").
var enchimento = map[string]bool{
	"por": true, "favor": true, "ai": true, "agora": true, "ja": true, "pode": true, "so": true,
	"entao": true, "ok": true, "ta": true, "isso": true, "tudo": true, "pilot": true, "piloto": true,
}

// frasesLocais são as ordens, em palavras sem acento e já sem o enchimento.
var frasesLocais = map[string]comandoLocal{
	"para": cmdParar, "pare": cmdParar, "parar": cmdParar, "stop": cmdParar, "chega": cmdParar,
	"para com": cmdParar, "pare com": cmdParar,

	"limpa": cmdLimpar, "limpe": cmdLimpar, "limpar": cmdLimpar,
	"limpa a tela": cmdLimpar, "limpe a tela": cmdLimpar, "limpar a tela": cmdLimpar,
	"limpa os desenhos": cmdLimpar, "limpe os desenhos": cmdLimpar, "limpar os desenhos": cmdLimpar,
	"apaga os desenhos": cmdLimpar, "apague os desenhos": cmdLimpar, "apagar os desenhos": cmdLimpar,
	"limpa o desenho": cmdLimpar, "apaga o desenho": cmdLimpar, "limpa as marcas": cmdLimpar,

	"desfaz": cmdDesfazer, "desfaca": cmdDesfazer, "desfazer": cmdDesfazer,
	"desfaz a ultima": cmdDesfazer, "desfaz o ultimo": cmdDesfazer, "desfaz a ultima acao": cmdDesfazer,

	"modo rapido": cmdRapido, "mais rapido": cmdRapido, "velocidade rapida": cmdRapido,
	"modo equilibrado": cmdEquilibrado, "modo normal": cmdEquilibrado,
	"velocidade normal": cmdEquilibrado, "velocidade equilibrada": cmdEquilibrado,
	"modo deliberado": cmdDeliberado, "modo devagar": cmdDeliberado, "mais devagar": cmdDeliberado,
	"modo lento": cmdDeliberado, "mais lento": cmdDeliberado, "modo cuidadoso": cmdDeliberado,
	"velocidade deliberada": cmdDeliberado,
}

// comandoDe reconhece a ordem só quando ela é a fala INTEIRA: "para" no meio
// de uma frase ("abre o site para mim", "para de gravar") não é ordem.
func comandoDe(texto string) comandoLocal {
	ps := mapa.Palavras(texto)
	if len(ps) == 0 || len(ps) > 8 {
		return cmdNenhum
	}
	uteis := ps[:0:0]
	for _, p := range ps {
		if !enchimento[p] {
			uteis = append(uteis, p)
		}
	}
	return frasesLocais[strings.Join(uteis, " ")]
}

// assentaComando: quanto a ordem precisa ficar parada no texto parcial antes
// de valer, enquanto o usuário ainda fala ("para" pode virar "para de gravar").
const assentaComando = 400 * time.Millisecond

// comandoLocalParcial olha o texto parcial da fala em curso. Vale uma vez por
// fala; com a fala ainda aberta, espera o texto assentar.
func (a *Agente) comandoLocalParcial(texto string) {
	c := comandoDe(texto)
	a.mu.Lock()
	a.cmdGer++
	g, seq := a.cmdGer, a.ant.seq
	ja := a.cmdLocalSeq == seq+1
	falando := a.ant.falando
	a.mu.Unlock()
	if c == cmdNenhum || ja {
		return
	}
	espera := assentaComando
	if !falando {
		espera = 0
	}
	a.agendarComando(c, g, seq+1, espera)
}

// comandoLocalFim é chamado quando a fala acaba: o que estava esperando
// assentar vale já.
func (a *Agente) comandoLocalFim() {
	a.mu.Lock()
	c := comandoDe(a.ant.texto)
	a.cmdGer++
	g, seq := a.cmdGer, a.ant.seq
	ja := a.cmdLocalSeq == seq+1
	a.mu.Unlock()
	if c != cmdNenhum && !ja {
		a.agendarComando(c, g, seq+1, 0)
	}
}

// comandoLocalOuvi olha o que a sessão ao vivo transcreveu, para quando o
// ouvido não entregou o texto desta fala. Devolve true se a fala é "para":
// essa fala não pode retomar a pausa que ela mesma pediu.
func (a *Agente) comandoLocalOuvi(t string) (parar bool) {
	a.mu.Lock()
	if time.Since(a.ouviEm) > 1500*time.Millisecond {
		a.ouviBuf = ""
	}
	a.ouviBuf += t
	a.ouviEm = time.Now()
	c := comandoDe(a.ouviBuf)
	semParcial := a.c.Ouvido == nil || a.ant.texto == ""
	a.cmdGer++
	g := a.cmdGer
	recente := time.Since(a.paradoVozEm) < 2*time.Second
	a.mu.Unlock()
	if c != cmdNenhum && semParcial {
		a.agendarComando(c, g, 0, assentaComando)
	}
	return c == cmdParar || recente
}

// agendarComando cumpre c depois de `espera`, se nenhum texto novo chegou
// (geração g). marca != 0 registra a fala em que a ordem valeu.
func (a *Agente) agendarComando(c comandoLocal, g, marca int, espera time.Duration) {
	raiz := a.base()
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		if espera > 0 {
			select {
			case <-raiz.Done():
				return
			case <-time.After(espera):
			}
		}
		a.mu.Lock()
		ok := a.cmdGer == g && (marca == 0 || a.cmdLocalSeq != marca)
		if ok {
			if marca != 0 {
				a.cmdLocalSeq = marca
			}
			a.ouviBuf = ""
		}
		a.mu.Unlock()
		if ok {
			a.cumprir(c, "voz")
		}
	}()
}

// cumprir executa a ordem local.
func (a *Agente) cumprir(c comandoLocal, origem string) {
	switch c {
	case cmdParar:
		a.mu.Lock()
		a.paradoVozEm = time.Now()
		a.mu.Unlock()
		a.logf("comando de voz: para")
		a.marco("stop", map[string]any{"origem": origem})
		a.parar("você mandou parar")
	case cmdLimpar:
		a.logf("comando de voz: limpa")
		a.c.Host.Limpar()
		a.c.Host.Cursor(0, 0, false)
		a.marco("limpou", map[string]any{"origem": origem})
	case cmdDesfazer:
		a.desfazer(origem)
	case cmdRapido:
		a.trocarVelocidade(Rapida, origem)
	case cmdEquilibrado:
		a.trocarVelocidade(Equilibrada, origem)
	case cmdDeliberado:
		a.trocarVelocidade(Deliberada, origem)
	}
}

// teclasDesfazer é o atalho de desfazer do sistema.
func teclasDesfazer() string {
	if runtime.GOOS == "darwin" {
		return "cmd+z"
	}
	return "ctrl+z"
}

// desfazer aperta o atalho de desfazer no aplicativo da frente, na vez do
// agente (depois da ação em curso, se houver).
func (a *Agente) desfazer(origem string) {
	if !a.c.Modo.Age() {
		return
	}
	a.vez.Lock()
	defer a.vez.Unlock()
	combo := teclasDesfazer()
	a.inj.Lock()
	if px, py, err := a.c.Host.Ponteiro(); err == nil {
		a.arb.Esperar(px, py)
	}
	a.inj.Unlock()
	ctx, cancel := context.WithTimeout(a.base(), 3*time.Second)
	defer cancel()
	a.c.Host.Barra(host.Agindo, "desfazer")
	err := a.injetar(ctx, "press", "press", 0, 0, 0, 0, nil, combo)
	a.mu.Lock()
	pausado := a.pausado
	if err == nil {
		a.desfezEm, a.desfezAvisado = time.Now(), false
		a.agindoAte = time.Now().Add(3 * time.Second)
	}
	a.mu.Unlock()
	if !pausado {
		a.ouvindo()
	}
	if err != nil {
		a.logf("comando de voz: desfaz: %v", err)
		return
	}
	a.logf("comando de voz: desfaz (%s)", combo)
	a.marco("desfez", map[string]any{"origem": origem, "teclas": combo})
	if a.pn != nil {
		a.pn.Balao("comando", "Desfiz ("+combo+").")
	}
}

// jaDesfez diz se o `press` que o modelo ao vivo pede agora é o desfazer que
// o Pilot acabou de apertar pela ordem de voz: apertar de novo desfaria duas
// coisas. Vale uma vez por ordem.
func (a *Agente) jaDesfez(teclas string) bool {
	t := strings.ToLower(strings.ReplaceAll(teclas, " ", ""))
	if t != "ctrl+z" && t != "cmd+z" && t != "control+z" && t != "command+z" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.desfezAvisado || a.desfezEm.IsZero() || time.Since(a.desfezEm) > 8*time.Second {
		return false
	}
	a.desfezAvisado = true
	return true
}

// ---------------------------------------------------------------- velocidade

// barrasVelocidade é a velocidade em barras para o painel: 1 a 3.
func barrasVelocidade(v Velocidade) int {
	switch v {
	case Deliberada:
		return 1
	case Rapida:
		return 3
	}
	return 2
}

// explicaVelocidade é a frase do balão ao trocar de velocidade.
func explicaVelocidade(v Velocidade) string {
	switch v {
	case Deliberada:
		return "Velocidade: Deliberado. Só clico depois de você terminar de falar."
	case Rapida:
		return "Velocidade: Rápido. Clico assim que entendo o alvo."
	}
	return "Velocidade: Equilibrado. Clico no meio da frase, com uma folga para você se corrigir."
}

// trocarVelocidade muda a velocidade a pedido do usuário (voz ou painel),
// avisa no painel e manda guardar a escolha.
func (a *Agente) trocarVelocidade(v Velocidade, origem string) {
	a.DefinirVelocidade(v)
	a.logf("velocidade: %s (%s)", NomeVelocidade(v), origem)
	if a.pn != nil {
		a.pn.Balao("velocidade", explicaVelocidade(v))
	}
	if a.c.AoMudarVelocidade != nil {
		a.c.AoMudarVelocidade(v)
	}
}

// proximaVelocidade é a ordem do botão do painel.
func proximaVelocidade(v Velocidade) Velocidade {
	switch v {
	case Equilibrada:
		return Rapida
	case Rapida:
		return Deliberada
	}
	return Equilibrada
}

// mostrarRitmo põe a velocidade em uso no painel.
func (a *Agente) mostrarRitmo() {
	if p, ok := a.c.Host.(host.PainelRitmo); ok {
		v := a.Velocidade()
		p.Ritmo(barrasVelocidade(v), NomeVelocidade(v))
	}
}

// ---------------------------------------------------------------- título

// tituloDe apara o título da tarefa: no máximo 4 palavras e 48 letras, sem
// ponto final, com a primeira letra maiúscula.
func tituloDe(t string) string {
	ps := strings.Fields(strings.Trim(strings.TrimSpace(t), ".!…\"'"))
	if len(ps) > 4 {
		ps = ps[:4]
	}
	r := []rune(strings.Join(ps, " "))
	if len(r) > 48 {
		r = r[:48]
	}
	if len(r) > 0 {
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
	}
	return strings.TrimSpace(string(r))
}

// definirTitulo mostra o título da tarefa na pílula. provisorio=true é o
// título que o Pilot dá ao clicar antes do modelo ao vivo; ele não troca um
// título que já existe, e o do modelo o substitui.
func (a *Agente) definirTitulo(t string, provisorio bool) {
	t = tituloDe(t)
	if t == "" {
		return
	}
	a.mu.Lock()
	if t == a.titulo || (provisorio && a.titulo != "") {
		a.mu.Unlock()
		return
	}
	a.titulo = t
	a.mu.Unlock()
	a.atualizarTarefa(t)
	origem := "modelo"
	if provisorio {
		origem = "pilot"
	}
	a.marco("titulo", map[string]any{"texto": t, "origem": origem})
	if p, ok := a.c.Host.(host.PainelTitulo); ok {
		p.Titulo(t)
	}
}

// limparTitulo tira o título: a tarefa acabou ou o usuário mandou parar.
func (a *Agente) limparTitulo() {
	a.mu.Lock()
	tinha := a.titulo != ""
	a.titulo = ""
	a.mu.Unlock()
	if !tinha {
		return
	}
	if p, ok := a.c.Host.(host.PainelTitulo); ok {
		p.Titulo("")
	}
}
