package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
)

// ModeloMapear é o modelo que lista os elementos da tela. Medido em
// 2026-12-20 nas 6 cenas sintéticas: gemini-3.1-flash-lite p50 3,0 s contra
// 3,9 s do gemini-3.5-flash-lite e mais de 10 s do barroso-image-see e do
// gemini-robotics-er-2-preview, com a mesma cobertura.
const ModeloMapear = "gemini-3.1-flash-lite"

// Mapear pede a um modelo de visão todos os elementos clicáveis da imagem.
// É o que tira o localizador do caminho crítico: o mapa é pedido quando a tela
// assenta, antes de o usuário falar, e o alvo é resolvido nele localmente, sem
// outra chamada.
//
// Sem stream de propósito: o gateway entrega os eventos todos juntos no fim
// (medido em 2026-12-20), então o stream não adianta nenhum elemento.
func (c *Cliente) Mapear(ctx context.Context, model string, jpeg []byte) ([]mapa.Elemento, error) {
	resp, err := c.post(ctx, "/chat/completions", map[string]any{
		"model": model,
		"messages": []map[string]any{{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": mapa.Prompt},
				{"type": "image_url", "image_url": map[string]string{"url": "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpeg)}},
			},
		}},
		"temperature": 0,
		"max_tokens":  6000,
		"stream":      false,
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, resumoErro(resp.StatusCode, b)
	}
	var j struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, err
	}
	if len(j.Choices) == 0 {
		return nil, errors.New("resposta sem choices")
	}
	return mapa.Parse(j.Choices[0].Message.Content)
}

// ModeloDecidir escolhe, só com texto, qual elemento do mapa o usuário quer.
// Medido em 2026-12-20 (12 casos com sinônimo, ordinal, correção e frase
// incompleta): gemini-3.1-flash-lite 12/12 com p50 0,67 s; barroso-extract
// 12/12 em 1,21 s; barroso-quick 1,48 s; barroso-decision 1,84 s; toolcall
// 10/12 e toolcall-fast 11/12 com cauda de 5 a 15 s.
const ModeloDecidir = "gemini-3.1-flash-lite"

const promptDecidir = `Você decide para qual elemento da tela o usuário quer que o cursor vá. Recebe a lista numerada dos elementos visíveis e o que o usuário disse ATÉ AGORA (a frase pode estar incompleta e a transcrição pode ter erros). Responda SOMENTE um JSON: {"i":número do elemento} quando já der para saber o alvo, ou {"i":-1} quando ainda não der. Se o usuário se corrigir, vale o alvo corrigido. Se o pedido tiver vários passos, responda o alvo do PRIMEIRO passo.`

// Decidir devolve o índice do elemento que a fala (possivelmente incompleta)
// nomeia, ou -1 quando ainda não dá para saber. É o caminho de quem não diz o
// rótulo ao pé da letra ("apaga isso aí", "manda pra impressora").
func (c *Cliente) Decidir(ctx context.Context, model, fala string, es []mapa.Elemento) (int, error) {
	resp, err := c.post(ctx, "/chat/completions", map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": promptDecidir},
			{"role": "user", "content": "Elementos:\n" + mapa.Lista(es) + "\nO usuário disse até agora: " + fala},
		},
		"temperature": 0,
		"max_tokens":  400,
		"stream":      false,
	})
	if err != nil {
		return -1, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return -1, resumoErro(resp.StatusCode, b)
	}
	var j struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return -1, err
	}
	if len(j.Choices) == 0 {
		return -1, errors.New("resposta sem choices")
	}
	txt := j.Choices[0].Message.Content
	ini, fim := strings.Index(txt, "{"), strings.LastIndex(txt, "}")
	if ini < 0 || fim < ini {
		return -1, fmt.Errorf("decisão sem JSON: %.80q", txt)
	}
	var r struct {
		I *int `json:"i"`
	}
	if err := json.Unmarshal([]byte(txt[ini:fim+1]), &r); err != nil || r.I == nil {
		return -1, fmt.Errorf("decisão inválida: %.80q", txt)
	}
	if *r.I < 0 || *r.I >= len(es) {
		return -1, nil
	}
	return *r.I, nil
}
