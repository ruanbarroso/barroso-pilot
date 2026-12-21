package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/ruanbarroso/barroso-pilot/internal/config"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/gravacao"
)

// resumirSessao gera o resumo.png e o resumo.txt de uma sessão gravada. O
// binário do Windows é de interface gráfica (sem console), então o resultado
// também vai para <pasta>/resumo.log: quem chama por ssh lê de lá.
func resumirSessao(pasta string) int {
	raiz := filepath.Join(config.Home(), "sessoes")
	if pasta == "ultima" || pasta == "última" {
		es, _ := os.ReadDir(raiz)
		var nomes []string
		for _, e := range es {
			if e.IsDir() {
				if _, err := os.Stat(filepath.Join(raiz, e.Name(), "timeline.jsonl")); err == nil {
					nomes = append(nomes, e.Name())
				}
			}
		}
		if len(nomes) == 0 {
			fmt.Fprintf(os.Stderr, "nenhuma sessão gravada em %s\n", raiz)
			return 1
		}
		sort.Strings(nomes)
		pasta = filepath.Join(raiz, nomes[len(nomes)-1])
	} else if _, err := os.Stat(pasta); err != nil {
		// aceita só o nome da pasta (AAAA-MM-DD_HH-MM-SS)
		if _, err2 := os.Stat(filepath.Join(raiz, pasta)); err2 == nil {
			pasta = filepath.Join(raiz, pasta)
		}
	}
	png, txt, err := gravacao.Resumir(pasta, gravacao.OpcoesResumo{})
	msg := fmt.Sprintf("%s\n%s\n", png, txt)
	if err != nil {
		msg = fmt.Sprintf("erro: %v\n", err)
	}
	_ = os.WriteFile(filepath.Join(pasta, "resumo.log"), []byte(msg), 0o600)
	if err != nil {
		fmt.Fprint(os.Stderr, msg)
		return 1
	}
	fmt.Print(msg)
	return 0
}
