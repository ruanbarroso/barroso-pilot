package agente

import (
	"strings"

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
