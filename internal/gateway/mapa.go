package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"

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
