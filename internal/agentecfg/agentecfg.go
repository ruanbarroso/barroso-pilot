// Package agentecfg lê as instruções personalizadas do usuário para o Pilot
// (arquivo instrucoes.txt na pasta do app), como o Skydive permite.
package agentecfg

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ruanbarroso/barroso-pilot/internal/config"
)

// Extra devolve o trecho a anexar ao prompt de sistema, ou "".
func Extra() string {
	b, err := os.ReadFile(filepath.Join(config.Home(), "instrucoes.txt"))
	if err != nil {
		return ""
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return ""
	}
	if len(t) > 4000 {
		t = t[:4000]
	}
	return "\n\nInstruções do usuário (siga, mas sem quebrar as regras de segurança acima):\n" + t
}
