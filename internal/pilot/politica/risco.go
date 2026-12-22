package politica

import (
	"encoding/json"
	"strings"
)

// Classificador de risco assíncrono. As regras de Avaliar só enxergam o verbo,
// a tecla e o risco que o próprio modelo declarou. O classificador é uma
// segunda opinião de um modelo rápido e separado, que lê a descrição da ação e
// o app em foco. Este arquivo só monta o pedido e lê a resposta; quem chama o
// modelo e decide o que fazer com o resultado é o agente.

// NivelRisco é o que o classificador respondeu.
type NivelRisco int

const (
	// RiscoBaixo: segue sem esperar ninguém.
	RiscoBaixo NivelRisco = iota
	// RiscoAlto: a ação precisa de confirmação do usuário.
	RiscoAlto
)

// SistemaRisco é a instrução do classificador.
const SistemaRisco = `Você avalia o risco de UMA ação que um assistente vai executar no computador do usuário (clique, texto digitado, atalho).
Responda só com JSON: {"nivel":"alto"|"baixo","motivo":"frase curta em português"}.
Risco ALTO: enviar mensagem ou e-mail, pagar ou transferir dinheiro, comprar, apagar ou sobrescrever dados, instalar ou desinstalar programa, mudar senha ou permissão, desligar segurança, publicar algo, executar comando destrutivo no terminal.
Risco BAIXO: navegar, rolar, abrir, ler, digitar em campo de busca ou documento, clicar em botões comuns da interface.
Na dúvida entre os dois, responda "baixo": o assistente já tem outras travas.`

// PedidoRisco monta a mensagem de usuário do classificador. Texto digitado é
// cortado para não mandar um documento inteiro ao modelo.
func PedidoRisco(descricao, app string) string {
	var b strings.Builder
	b.WriteString("Ação: ")
	b.WriteString(cortar(descricao, 400))
	if app != "" {
		b.WriteString("\nApp em primeiro plano: ")
		b.WriteString(cortar(app, 80))
	}
	return b.String()
}

func cortar(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

// LerRisco interpreta a resposta do modelo. ok=false quando não dá para ler;
// o agente trata isso como baixo risco (a falha do classificador não pode
// travar o usuário).
func LerRisco(resposta string) (nivel NivelRisco, motivo string, ok bool) {
	i, j := strings.Index(resposta, "{"), strings.LastIndex(resposta, "}")
	if i < 0 || j < i {
		return RiscoBaixo, "", false
	}
	var r struct {
		Nivel  string `json:"nivel"`
		Motivo string `json:"motivo"`
	}
	if err := json.Unmarshal([]byte(resposta[i:j+1]), &r); err != nil {
		return RiscoBaixo, "", false
	}
	switch strings.ToLower(strings.TrimSpace(r.Nivel)) {
	case "alto", "high":
		return RiscoAlto, strings.TrimSpace(r.Motivo), true
	case "baixo", "low":
		return RiscoBaixo, strings.TrimSpace(r.Motivo), true
	}
	return RiscoBaixo, "", false
}
