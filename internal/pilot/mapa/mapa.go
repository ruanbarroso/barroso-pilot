// Package mapa guarda o "mapa de elementos" de uma captura de tela: a lista
// dos itens clicáveis com as caixas, pedida a um modelo de visão quando a tela
// assenta. Com o mapa pronto, achar o alvo que o usuário acabou de dizer é uma
// busca local de texto (microssegundos), e não outra chamada de visão de 1 a
// 2 s no caminho crítico.
package mapa

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Elemento é um item clicável, na grade 0-1000 (origem no canto superior
// esquerdo), a mesma das coordenadas do modelo ao vivo.
type Elemento struct {
	// Rotulo é o texto visível do elemento ("Salvar", "Pedido #4107").
	Rotulo string
	// Grupo é a coluna, lista ou seção a que o elemento pertence ("Pendente");
	// vazio quando não há.
	Grupo string
	// Ordem é a posição dentro do grupo, a partir de 1; 0 sem grupo.
	Ordem int
	// X0, Y0, X1, Y1 é a caixa do elemento.
	X0, Y0, X1, Y1 float64
}

// Centro devolve o ponto de clique do elemento.
func (e Elemento) Centro() (x, y float64) {
	return (e.X0 + e.X1) / 2, (e.Y0 + e.Y1) / 2
}

// Contem diz se o ponto cai dentro da caixa, com folga na mesma grade.
func (e Elemento) Contem(x, y, folga float64) bool {
	return x >= e.X0-folga && x <= e.X1+folga && y >= e.Y0-folga && y <= e.Y1+folga
}

// Prompt pede a lista inteira numa resposta só. O formato box_2d
// [ymin,xmin,ymax,xmax] com label é o que os modelos Gemini já devolvem em
// detecção; pedir campos a mais (tipo, grupo, n) fez o gemini-3.1-flash-lite
// inventar abas em grade regular (medido em 2026-12-20: 15/21 contra 21/21
// neste formato), por isso o grupo e a posição vão dentro do label.
const Prompt = `Detecte todos os elementos clicáveis ou editáveis desta captura de tela (botões, abas, campos de texto, caixas de seleção, links, ícones, cada linha ou cartão de listas e colunas).
Responda SOMENTE um JSON: [{"box_2d":[ymin,xmin,ymax,xmax],"label":"texto"}] com coordenadas de 0 a 1000. Em campos de formulário, label é o nome do campo e a caixa é a área onde se digita. Em itens de coluna ou lista, label é "nome da coluna > posição > texto do item".`

// Parse extrai os elementos da resposta do modelo. Aceita a lista cortada no
// meio (resposta truncada por limite de tokens): fica com os itens completos.
func Parse(txt string) ([]Elemento, error) {
	var es []Elemento
	de := 0
	for {
		obj, fim := proximoObjeto(txt, de)
		if obj == "" {
			break
		}
		de = fim
		if e, ok := parseElemento(obj); ok {
			es = append(es, e)
		}
	}
	if len(es) == 0 {
		return nil, fmt.Errorf("mapa vazio: %.80q", txt)
	}
	return es, nil
}

// proximoObjeto acha, a partir de `de`, o próximo objeto JSON completo e sem
// objeto dentro ("{...}", ignorando chaves que estão dentro de strings) e
// devolve o objeto e a posição logo depois dele. Vazio se não há objeto
// inteiro.
//
// Recomeça a cada "{" de propósito: o gemini-3.1-flash-lite às vezes escreve
// `{"box_2d": [{"box_2d": [97,31,168,641], "label": "..."}` (abre um item
// dentro de outro que nunca fecha). Contando chaves balanceadas, o nível não
// voltava a zero e todos os itens dali em diante se perdiam (lista de pedidos:
// 8 elementos em vez de 18, medido em 2026-12-20). Um elemento do mapa nunca
// tem objeto dentro, então o objeto mais interno é sempre o item certo.
func proximoObjeto(s string, de int) (string, int) {
	ini, emTexto, escape := -1, false, false
	for i := de; i < len(s); i++ {
		ch := s[i]
		switch {
		case ini < 0:
			if ch == '{' {
				ini = i
			}
		case escape:
			escape = false
		case emTexto:
			if ch == '\\' {
				escape = true
			} else if ch == '"' {
				emTexto = false
			}
		case ch == '"':
			emTexto = true
		case ch == '{':
			ini = i
		case ch == '}':
			return s[ini : i+1], i + 1
		}
	}
	return "", de
}

// parseElemento lê um item do mapa; ok=false se a caixa falta ou sai da grade.
func parseElemento(obj string) (Elemento, bool) {
	var r struct {
		Box   []float64 `json:"box_2d"`
		Label string    `json:"label"`
	}
	if json.Unmarshal([]byte(obj), &r) != nil || len(r.Box) != 4 {
		return Elemento{}, false
	}
	y0, x0, y1, x1 := r.Box[0], r.Box[1], r.Box[2], r.Box[3]
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if x0 < 0 || y0 < 0 || x1 > 1000 || y1 > 1000 {
		return Elemento{}, false
	}
	e := Elemento{Rotulo: strings.TrimSpace(r.Label), X0: x0, Y0: y0, X1: x1, Y1: y1}
	// "Pendente > 2 > zydon-tickets #3901": grupo, posição e texto.
	if p := strings.SplitN(r.Label, ">", 3); len(p) == 3 {
		if n, err := strconv.Atoi(strings.TrimSpace(p[1])); err == nil && n > 0 {
			e.Grupo, e.Ordem, e.Rotulo = strings.TrimSpace(p[0]), n, strings.TrimSpace(p[2])
		}
	}
	return e, true
}

// Palavras quebra o texto em palavras minúsculas sem acento nem pontuação, que
// é como a fala transcrita e os rótulos da tela são comparados.
func Palavras(s string) []string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if t, ok := semAcento[r]; ok {
			r = t
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Fields(b.String())
}

var semAcento = map[rune]rune{
	'á': 'a', 'à': 'a', 'â': 'a', 'ã': 'a', 'ä': 'a', 'é': 'e', 'ê': 'e', 'è': 'e', 'ë': 'e',
	'í': 'i', 'ì': 'i', 'î': 'i', 'ï': 'i', 'ó': 'o', 'ô': 'o', 'õ': 'o', 'ò': 'o', 'ö': 'o',
	'ú': 'u', 'ù': 'u', 'û': 'u', 'ü': 'u', 'ç': 'c', 'ñ': 'n',
}

// vazias são palavras que não identificam um elemento sozinhas: um rótulo
// feito só delas ("Não", "E", "Ok") casaria com qualquer frase.
var vazias = map[string]bool{
	"a": true, "o": true, "e": true, "as": true, "os": true, "de": true, "da": true, "do": true,
	"em": true, "no": true, "na": true, "um": true, "uma": true, "que": true, "por": true,
	"para": true, "pra": true, "com": true, "nao": true, "sim": true, "ok": true, "ai": true,
	"ali": true, "la": true, "isso": true, "esse": true, "essa": true, "este": true, "esta": true,
	"me": true, "eu": true, "voce": true, "depois": true, "mais": true, "outro": true, "outra": true,
}

var ordinais = map[string]int{
	"primeiro": 1, "primeira": 1, "segundo": 2, "segunda": 2, "terceiro": 3, "terceira": 3,
	"quarto": 4, "quarta": 4, "quinto": 5, "quinta": 5, "sexto": 6, "sexta": 6,
	"setimo": 7, "setima": 7, "oitavo": 8, "oitava": 8, "nono": 9, "nona": 9,
	"decimo": 10, "decima": 10, "ultimo": -1, "ultima": -1,
}

// Achado é o resultado de Casar.
type Achado struct {
	// Indice é a posição do elemento na lista.
	Indice int
	// Fim é a posição, na fala, da palavra logo depois do alvo: serve para o
	// chamador saber se um alvo novo foi dito depois do que ele já tratou.
	Fim int
}

// Casar procura na fala (possivelmente incompleta) o elemento que o usuário
// nomeou. Vale o ÚLTIMO alvo dito ("o Cancelar. Não, o Salvar" dá Salvar); na
// mesma posição, o rótulo mais longo. Só casa palavras inteiras e em ordem, e
// desiste (ok=false) quando dois elementos têm o mesmo rótulo: aí quem decide
// é um modelo, não um palpite.
func Casar(fala string, es []Elemento) (Achado, bool) {
	f := Palavras(fala)
	if len(f) == 0 {
		return Achado{}, false
	}
	melhor, fimMelhor, tamMelhor, empate := -1, -1, 0, false
	oferecer := func(i, fim, tam int) {
		switch {
		case fim > fimMelhor || (fim == fimMelhor && tam > tamMelhor):
			melhor, fimMelhor, tamMelhor, empate = i, fim, tam, false
		case fim == fimMelhor && tam == tamMelhor && i != melhor:
			empate = true
		}
	}
	for i, e := range es {
		r := Palavras(e.Rotulo)
		if !identifica(r) {
			continue
		}
		if fim := ultimaOcorrencia(f, r); fim >= 0 {
			oferecer(i, fim, len(r))
		}
	}
	// "o segundo ticket da coluna Pendente": ordinal + nome do grupo.
	grupos := map[string][]int{}
	for i, e := range es {
		if e.Grupo != "" && e.Ordem > 0 {
			k := strings.Join(Palavras(e.Grupo), " ")
			grupos[k] = append(grupos[k], i)
		}
	}
	for k, membros := range grupos {
		g := strings.Fields(k)
		if !identifica(g) {
			continue
		}
		fimG := ultimaOcorrencia(f, g)
		if fimG < 0 {
			continue
		}
		// O ordinal vale se foi dito pouco antes do grupo.
		ini := fimG - len(g)
		for p := ini - 1; p >= 0 && p >= ini-6; p-- {
			n, ok := ordinais[f[p]]
			if !ok {
				continue
			}
			if n < 0 {
				for _, i := range membros {
					if es[i].Ordem > n {
						n = es[i].Ordem
					}
				}
			}
			for _, i := range membros {
				if es[i].Ordem == n {
					// Conta as palavras do ordinal até o grupo: ganha do nome
					// do grupo sozinho e de um rótulo curto no mesmo ponto.
					oferecer(i, fimG, fimG-p)
				}
			}
			break
		}
	}
	if melhor < 0 || empate {
		return Achado{}, false
	}
	return Achado{Indice: melhor, Fim: fimMelhor}, true
}

// identifica diz se as palavras bastam para nomear um elemento.
func identifica(r []string) bool {
	for _, p := range r {
		if !vazias[p] && len(p) >= 3 {
			return true
		}
	}
	return false
}

// ultimaOcorrencia devolve a posição logo depois da última vez em que `r`
// aparece inteiro e em ordem dentro de `f`, ou -1.
func ultimaOcorrencia(f, r []string) int {
	if len(r) == 0 || len(r) > len(f) {
		return -1
	}
	for i := len(f) - len(r); i >= 0; i-- {
		igual := true
		for k := range r {
			if f[i+k] != r[k] {
				igual = false
				break
			}
		}
		if igual {
			return i + len(r)
		}
	}
	return -1
}

// Em devolve o elemento mais específico (menor caixa) que contém o ponto.
func Em(es []Elemento, x, y, folga float64) (int, bool) {
	melhor, area := -1, 0.0
	for i, e := range es {
		if !e.Contem(x, y, folga) {
			continue
		}
		if s := (e.X1 - e.X0) * (e.Y1 - e.Y0); melhor < 0 || s < area {
			melhor, area = i, s
		}
	}
	return melhor, melhor >= 0
}
