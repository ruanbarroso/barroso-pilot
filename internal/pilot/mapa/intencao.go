package mapa

// Este arquivo decide, só pelas palavras da fala, se o trecho que termina num
// alvo é um pedido de CLIQUE SIMPLES claro o bastante para o Pilot clicar sem
// esperar o modelo ao vivo. É de propósito conservador: na dúvida responde
// não, e o clique fica com o modelo, que ouve a frase inteira.

func conjunto(ps ...string) map[string]bool {
	m := make(map[string]bool, len(ps))
	for _, p := range ps {
		m[p] = true
	}
	return m
}

// verbosClique pedem um clique simples no alvo que vem depois.
var verbosClique = conjunto(
	"clica", "clique", "clicar", "abre", "abra", "abrir", "aperta", "aperte", "apertar",
	"pressiona", "pressione", "pressionar", "seleciona", "selecione", "selecionar",
	"escolhe", "escolha", "escolher", "marca", "marque", "marcar", "entra", "entrar",
	"acessa", "acesse", "acessar", "toca", "toque", "tocar", "vai", "va",
	"click", "open", "select", "press", "tap",
)

// verbosOutros pedem outra coisa que não um clique simples (digitar, arrastar,
// apagar, explicar, mostrar) ou fazem da frase uma pergunta.
var verbosOutros = conjunto(
	"digita", "digite", "digitar", "escreve", "escreva", "escrever", "preenche", "preencha",
	"preencher", "apaga", "apague", "apagar", "arrasta", "arraste", "arrastar", "rola", "role",
	"rolar", "copia", "copie", "copiar", "cola", "cole", "colar", "move", "mova", "mover",
	"passa", "passe", "fecha", "feche", "fechar", "exclui", "exclua", "excluir", "deleta",
	"delete", "deletar", "remove", "remova", "remover", "envia", "envie", "enviar", "manda",
	"mande", "mandar", "le", "leia", "ler", "procura", "procure", "procurar", "busca", "busque",
	"buscar", "pesquisa", "pesquise", "pesquisar", "mostra", "mostre", "mostrar", "explica",
	"explique", "explicar", "aponta", "aponte", "apontar", "circula", "circule", "circular",
	"desenha", "desenhe", "desenhar", "sublinha", "sublinhe", "destaca", "destaque",
	"onde", "qual", "quais", "como", "quanto", "quem", "porque", "fica", "serve", "significa",
	"type", "write", "drag", "scroll", "show", "where", "what", "which", "how",
)

// condicionam tornam o pedido condicional, hipotético ou fora de ordem
// ("antes de clicar em Salvar, ...", "se aparecer o aviso, clica em OK").
var condicionam = conjunto(
	"antes", "se", "quando", "caso", "enquanto", "talvez", "acho", "sera", "pode", "poderia",
	"podia", "consegue", "conseguiria", "devo", "deveria", "preciso", "precisa", "ate",
	"if", "when", "before", "should", "can", "could",
)

var negam = conjunto("nao", "nem", "nunca", "sem", "jamais", "not", "never", "dont")

// conectam ligam um passo ao seguinte ("e depois", "por fim", "em seguida").
var conectam = conjunto(
	"e", "depois", "entao", "ai", "agora", "por", "fim", "ultimo", "seguida", "tambem",
	"la", "ali", "aqui", "logo", "favor", "then", "and", "finally", "now",
)

// seguram são as palavras que, ditas logo DEPOIS do alvo, mudam o pedido: uma
// correção ("não, o outro") ou um clique que não é o simples ("duas vezes",
// "com o botão direito").
var seguram = conjunto("mas", "duas", "vezes", "duplo", "direito", "com", "segurando", "twice", "double", "right")

// qualificam são as palavras que, ditas LOGO depois do alvo, ainda estão
// dizendo qual é o alvo ("o Salvar do segundo ticket", "Tickets na barra de
// cima"): o rótulo sozinho não basta, e quem escolhe é o modelo.
var qualificam = conjunto(
	"de", "da", "do", "das", "dos", "dentro", "que", "ao", "no", "na", "nos", "nas", "em",
	"embaixo", "abaixo", "acima", "perto", "junto", "sob", "sobre", "of", "in", "inside", "under",
)

// arriscadas são palavras de rótulo cujo clique errado perde trabalho ou não
// tem volta. Alvo assim nunca é clicado antes de a frase acabar.
var arriscadas = conjunto(
	"excluir", "exclui", "exclua", "apagar", "apaga", "deletar", "deleta", "remover", "remove",
	"enviar", "envia", "envie", "mandar", "pagar", "pague", "comprar", "compre", "finalizar",
	"confirmar", "confirma", "instalar", "desinstalar", "sair", "fechar", "encerrar",
	"descartar", "cancelar", "publicar", "postar", "transferir", "assinar", "formatar",
	"resetar", "redefinir", "desligar", "reiniciar", "limpar", "esvaziar", "bloquear",
	"delete", "remove", "send", "pay", "buy", "submit", "close", "discard", "cancel",
	"logout", "quit", "exit", "uninstall", "install", "erase", "reset", "purchase", "checkout",
)

// Arriscado diz se o rótulo de um elemento sugere ação destrutiva ou sem
// volta (excluir, enviar, pagar, fechar, cancelar...).
func Arriscado(rotulo string) bool {
	for _, p := range Palavras(rotulo) {
		if arriscadas[p] {
			return true
		}
	}
	return false
}

// CliqueClaro diz se a fala, até o alvo `ac`, pede um clique simples nele.
// `de` é a posição da primeira palavra ainda não tratada (0 no começo da
// fala; depois de um clique antecipado, o Fim do alvo clicado). `e` é o
// elemento achado. `herdada` diz que a fala anterior, há poucos segundos, já
// era um pedido de clique: aí uma continuação sem verbo vale ("Não, o outro,
// o Salvar"; "e depois o Editar").
//
// Vale quando o último verbo antes do alvo é de clique e não está negado, ou
// quando não há verbo e a fala continua um pedido de clique; e quando todas
// as palavras entre o verbo (ou a última correção) e o alvo só ligam a frase
// ou dizem o tipo do elemento. Qualquer outra palavra ali ("o segundo botão
// Salvar", "o campo ao lado do Salvar") deixa a decisão com o modelo.
func CliqueClaro(fala string, de int, ac Achado, e Elemento, herdada bool) bool {
	f := Palavras(fala)
	if de < 0 {
		de = 0
	}
	if ac.Ini < de || ac.Ini > len(f) {
		return false
	}
	antes := f[de:ac.Ini]
	v, nv := -1, 0
	for i, p := range antes {
		if condicionam[p] {
			return false
		}
		if verbosClique[p] || verbosOutros[p] {
			v = i
			nv++
		}
	}
	// Dois verbos antes do alvo: há um passo no meio que ainda não foi feito
	// ("depois abre o segundo ticket, clica no campo Nome" com o ticket ainda
	// fechado). Pular para o passo de depois faria a tarefa fora de ordem.
	if nv > 1 {
		return false
	}
	seg := antes
	switch {
	case v >= 0:
		if !verbosClique[antes[v]] {
			return false
		}
		for k := de + v - 1; k >= 0 && k >= de+v-2; k-- {
			if negam[f[k]] {
				return false
			}
		}
		seg = antes[v+1:]
	case de > 0:
		// Continuação de uma fala em que o passo anterior já foi clicado.
	case herdada:
		if len(seg) == 0 || !(corrigem[seg[0]] || conectam[seg[0]]) {
			return false
		}
	default:
		return false
	}
	// Depois de uma correção vale só o que vem depois dela.
	for i := len(seg) - 1; i >= 0; i-- {
		if corrigem[seg[i]] {
			seg = seg[i+1:]
			break
		}
	}
	grupo := map[string]bool{}
	for _, p := range Palavras(e.Grupo) {
		grupo[p] = true
	}
	for _, p := range seg {
		if !ligam[p] && !conectam[p] && !genericas[p] && !grupo[p] {
			return false
		}
	}
	return true
}

// Segura diz se o que foi dito depois do alvo (a partir da posição `fim`)
// pede para esperar: uma correção em curso, um clique que não é o simples ou
// um complemento que ainda está dizendo qual é o alvo (só a primeira palavra).
// Só as três primeiras palavras contam; o resto já é o passo seguinte.
func Segura(fala string, fim int) bool {
	f := Palavras(fala)
	if fim >= 0 && fim < len(f) && qualificam[f[fim]] {
		return true
	}
	for i := fim; i >= 0 && i < len(f) && i < fim+3; i++ {
		if corrigem[f[i]] || seguram[f[i]] {
			return true
		}
	}
	return false
}

// PodeCrescer diz se o rótulo do elemento idx é o começo de outro rótulo mais
// longo que a fala ainda pode completar ("Salvar" quando existe "Salvar
// como"): o que foi dito depois do alvo (a partir de `fim`) não contradiz a
// continuação. Aí vale esperar mais um pouco antes de clicar.
func PodeCrescer(fala string, fim int, es []Elemento, idx int) bool {
	if idx < 0 || idx >= len(es) {
		return false
	}
	f := Palavras(fala)
	var cauda []string
	if fim >= 0 && fim < len(f) {
		cauda = f[fim:]
	}
	r := Palavras(es[idx].Rotulo)
	for j, o := range es {
		if j == idx {
			continue
		}
		ro := Palavras(o.Rotulo)
		if len(ro) <= len(r) {
			continue
		}
		igual := true
		for k := range r {
			if ro[k] != r[k] {
				igual = false
				break
			}
		}
		if !igual {
			continue
		}
		resto := ro[len(r):]
		cabe := true
		for k := 0; k < len(cauda) && k < len(resto); k++ {
			if cauda[k] != resto[k] {
				cabe = false
				break
			}
		}
		if cabe && len(cauda) < len(resto) {
			return true
		}
	}
	return false
}

// NPalavras conta as palavras da fala como Casar e Seguir contam.
func NPalavras(fala string) int { return len(Palavras(fala)) }
