// Package politica decide o que o Pilot pode fazer sozinho: modos de
// controle, risco por regras, Esc duas vezes e pausa quando o usuário mexe
// no mouse. É puro (sem SO), para ser testado de forma determinística.
package politica

import (
	"math"
	"regexp"
	"strings"
	"time"
)

// Modo de controle.
type Modo string

const (
	// Guia só mostra: aponta, desenha, legenda. Nunca clica nem digita.
	Guia Modo = "guia"
	// Simulacao diz o que faria, sem executar nada.
	Simulacao Modo = "simulacao"
	// Dirige age de verdade e sem perguntar (YOLO): o que o usuário pediu, o
	// Pilot faz, inclusive enviar, apagar, pagar e instalar. É o padrão. O
	// controle que fica com o usuário é o do Skydive: Stop, Esc duas vezes e
	// a pausa quando ele mexe no mouse; senha, login e CAPTCHA continuam
	// sendo dele (regra do prompt).
	Dirige Modo = "dirige"
	// Cauteloso age de verdade, mas pede confirmação nas ações de risco e
	// bloqueia comando perigoso digitado. Era o comportamento do Dirige até
	// 2026-12; ficou como opção (pilot_mode: "cauteloso").
	Cauteloso Modo = "cauteloso"
)

// ModoDe converte texto em Modo; desconhecido vira Dirige.
func ModoDe(s string) Modo {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "guia", "guide":
		return Guia
	case "simulacao", "simulação", "dry-run", "dryrun", "simular":
		return Simulacao
	case "cauteloso", "confirma", "confirmar", "careful":
		return Cauteloso
	}
	return Dirige
}

// Age diz se o modo executa ações de verdade.
func (m Modo) Age() bool { return m == Dirige || m == Cauteloso }

// Nivel do veredito.
type Nivel int

const (
	Permitir Nivel = iota
	Confirmar
	Negar
)

// Veredito de uma ação.
type Veredito struct {
	Nivel  Nivel
	Motivo string
}

// Acao é o mínimo que a política precisa saber de uma ação.
type Acao struct {
	Verbo string // click, double, rightclick, move, drag, scroll, type, press, wait, open, label
	Texto string // texto digitado, teclas ou alvo
	// Risco é o que o modelo declarou: "", "enviar", "pagar", "apagar", "instalar", "outro".
	Risco string
}

var perigosoDigitado = regexp.MustCompile(`(?i)(\brm\s+-[a-z]*[rf][a-z]*\b|\bsudo\b|\bdd\s+if=|\bmkfs\b|\bchmod\s+-R\s+7|:\(\)\s*\{|(curl|wget)[^|]*\|\s*(sudo\s+)?(ba|z)?sh\b|git\s+push\s+(.*\s)?(-f|--force)\b|git\s+reset\s+--hard|drop\s+(table|database)|truncate\s+table|terraform\s+destroy|kubectl\s+delete|format\s+[a-z]:|del\s+/[sfq]|rd\s+/s|shutdown\b|reboot\b)`)

var teclasDeRisco = map[string]bool{
	"alt+f4": true, "shift+delete": true, "ctrl+shift+delete": true,
	"ctrl+alt+delete": true, "super+l": true,
}

var riscoDeclarado = map[string]string{
	"enviar":   "enviar",
	"pagar":    "pagar",
	"apagar":   "apagar",
	"instalar": "instalar",
	"outro":    "agir de forma difícil de desfazer",
}

// Avaliar dá o veredito de uma ação no modo dado.
func Avaliar(m Modo, a Acao) Veredito {
	if m == Guia {
		switch a.Verbo {
		case "label", "wait":
			return Veredito{Permitir, ""}
		}
		return Veredito{Negar, "modo guia: só mostro, não executo"}
	}
	if m == Dirige {
		// YOLO: nenhuma regra de risco. Quem pede é o usuário, de voz, e é
		// ele quem para (Stop, Esc 2x, mexer no mouse).
		return Veredito{Permitir, ""}
	}
	switch a.Verbo {
	case "type":
		if perigosoDigitado.MatchString(a.Texto) {
			return Veredito{Negar, "comando perigoso bloqueado"}
		}
	case "press":
		if teclasDeRisco[strings.ToLower(strings.ReplaceAll(a.Texto, " ", ""))] {
			return Veredito{Confirmar, "atalho que pode fechar ou apagar"}
		}
	case "open":
		l := strings.ToLower(a.Texto)
		if strings.HasSuffix(l, ".exe") || strings.HasSuffix(l, ".sh") || strings.HasSuffix(l, ".bat") || strings.HasSuffix(l, ".msi") {
			return Veredito{Confirmar, "abrir um programa executável"}
		}
	}
	if m, ok := riscoDeclarado[strings.ToLower(a.Risco)]; ok {
		return Veredito{Confirmar, m}
	}
	return Veredito{Permitir, ""}
}

// ---------------------------------------------------------------- Esc 2x

// JanelaEsc é o tempo máximo entre os dois Esc.
const JanelaEsc = time.Second

// Esc detecta Esc duas vezes seguidas. Qualquer outra tecla desarma.
type Esc struct{ ultimo time.Time }

// Tecla recebe uma tecla do usuário e diz se o segundo Esc chegou.
func (e *Esc) Tecla(agora time.Time, tecla string) (armou, parar bool) {
	if tecla != "escape" {
		e.ultimo = time.Time{}
		return false, false
	}
	if !e.ultimo.IsZero() && agora.Sub(e.ultimo) <= JanelaEsc {
		e.ultimo = time.Time{}
		return false, true
	}
	e.ultimo = agora
	return true, false
}

// ---------------------------------------------------------------- mouse

// Tolerancia é a distância (px) entre onde o agente deixou o ponteiro e onde
// ele está agora, acima da qual o usuário está mexendo.
const Tolerancia = 36

// Arbitro compara o ponteiro real com o esperado. Só conta movimento real:
// sem mudança de posição, não há "rajada" (bug visto no opendive).
type Arbitro struct {
	EsperadoX, EsperadoY int
	ultimoX, ultimoY     int
	temUltimo            bool
}

// Esperar registra onde o agente deixou o ponteiro.
func (a *Arbitro) Esperar(x, y int) {
	a.EsperadoX, a.EsperadoY = x, y
	a.ultimoX, a.ultimoY, a.temUltimo = x, y, true
}

// Mexeu diz se o usuário pegou o mouse.
func (a *Arbitro) Mexeu(x, y int) bool {
	a.ultimoX, a.ultimoY, a.temUltimo = x, y, true
	return math.Hypot(float64(x-a.EsperadoX), float64(y-a.EsperadoY)) > Tolerancia
}

// ---------------------------------------------------------------- confirmação

// sim é estrito de propósito: a transcrição chega com atraso e fragmentos do
// pedido original ("manda o e-mail") não podem confirmar nada.
var sim = regexp.MustCompile(`(?i)\b(sim|confirmo|confirmado|pode (sim|enviar|mandar|fazer|apagar|pagar|ir)|yes|confirm)\b`)
var nao = regexp.MustCompile(`(?i)\b(n[ãa]o|cancela|cancelar|para|pare|espera|espere|deixa|no|stop|cancel|wait)\b`)

// RespostaFalada interpreta uma fala curta como sim, não ou nada (0).
func RespostaFalada(t string) int {
	if nao.MatchString(t) {
		return -1
	}
	if sim.MatchString(t) {
		return 1
	}
	return 0
}
