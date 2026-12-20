// Package sessao é o cliente da Gemini Live API (dialeto Google) usado pelo
// Pilot: áudio PCM e frames JPEG de entrada, chamadas de ferramenta e legenda
// de saída. Fala com o relay do Barroso Keys (modelo virtual barroso-live) ou
// direto com o Google AI Studio.
package sessao

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// RotaLive é a rota BidiGenerateContent, igual no relay do BK e no Google.
	RotaLive = "/ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent"
	HostBK   = "wss://keys.barroso.tec.br"
	HostGoog = "wss://generativelanguage.googleapis.com"

	MimePCM  = "audio/pcm;rate=16000"
	MimeJPEG = "image/jpeg"
)

// Config descreve a sessão.
type Config struct {
	// Base é o host wss (HostBK ou HostGoog). Vazio = HostBK.
	Base string
	// Chave bk- (header Authorization) ou chave do Google (query key=).
	Chave  string
	Modelo string // "barroso-live" no BK
	// Instrucao é o prompt de sistema.
	Instrucao string
	// Ferramentas são as functionDeclarations.
	Ferramentas []map[string]any
	// Handle retoma uma sessão anterior (sessionResumption).
	Handle string
}

// Chamada é uma ferramenta pedida pelo modelo.
type Chamada struct {
	ID   string
	Nome string
	Args map[string]any
}

// Eventos recebidos. Todos os callbacks são opcionais e rodam na goroutine de
// leitura: não bloqueie neles.
type Eventos struct {
	OnChamada      func(Chamada)
	OnCancelar     func(ids []string)
	OnInterrompido func()
	OnFala         func(texto string) // transcrição do que o usuário disse
	OnLegenda      func(texto string) // transcrição do que o modelo falou
	OnAudio        func(pcm24k []byte)
	OnFimTurno     func()
	OnHandle       func(handle string)
	OnFim          func(err error) // a conexão caiu ou foi fechada
}

// Sessao é uma conexão aberta.
type Sessao struct {
	conn *websocket.Conn
	ev   Eventos
	mu   sync.Mutex // serializa escritas
	fim  chan struct{}

	Servido string // header x-served-model, se houver

	// imagemNaResposta anexa a tela à resposta da ferramenta (functionResponse.parts)
	// em vez de mandá-la como vídeo à parte: vídeo e toolResponse são fluxos
	// concorrentes e o modelo pode responder antes de processar o quadro.
	imagemNaResposta bool
}

// URL monta o endereço sem expor a chave do BK na query.
func URL(c Config) string {
	base := c.Base
	if base == "" {
		base = HostBK
	}
	u := base + RotaLive
	q := url.Values{}
	if base == HostGoog {
		q.Set("key", c.Chave)
	} else {
		q.Set("model", c.Modelo)
	}
	return u + "?" + q.Encode()
}

// Setup é o primeiro quadro.
func Setup(c Config) map[string]any {
	s := map[string]any{
		"model": "models/" + strings.TrimPrefix(c.Modelo, "models/"),
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig":       map[string]any{"languageCode": "pt-BR"},
		},
		"inputAudioTranscription":  map[string]any{},
		"outputAudioTranscription": map[string]any{},
		"contextWindowCompression": map[string]any{"slidingWindow": map[string]any{}},
		"realtimeInputConfig": map[string]any{
			"automaticActivityDetection": map[string]any{"silenceDurationMs": 450},
		},
	}
	if c.Instrucao != "" {
		s["systemInstruction"] = map[string]any{"parts": []map[string]string{{"text": c.Instrucao}}}
	}
	if len(c.Ferramentas) > 0 {
		s["tools"] = []map[string]any{{"functionDeclarations": c.Ferramentas}}
	}
	if c.Handle != "" {
		s["sessionResumption"] = map[string]any{"handle": c.Handle}
	} else {
		s["sessionResumption"] = map[string]any{}
	}
	return map[string]any{"setup": s}
}

type quadro struct {
	SetupComplete *struct{} `json:"setupComplete"`
	ServerContent *struct {
		ModelTurn *struct {
			Parts []struct {
				InlineData *struct {
					Data     string `json:"data"`
					MimeType string `json:"mimeType"`
				} `json:"inlineData"`
			} `json:"parts"`
		} `json:"modelTurn"`
		InputTranscription  *struct{ Text string } `json:"inputTranscription"`
		OutputTranscription *struct{ Text string } `json:"outputTranscription"`
		Interrupted         bool                   `json:"interrupted"`
		TurnComplete        bool                   `json:"turnComplete"`
	} `json:"serverContent"`
	ToolCall *struct {
		FunctionCalls []struct {
			ID   string         `json:"id"`
			Name string         `json:"name"`
			Args map[string]any `json:"args"`
		} `json:"functionCalls"`
	} `json:"toolCall"`
	ToolCallCancellation *struct {
		IDs []string `json:"ids"`
	} `json:"toolCallCancellation"`
	SessionResumptionUpdate *struct {
		NewHandle string `json:"newHandle"`
		Resumable bool   `json:"resumable"`
	} `json:"sessionResumptionUpdate"`
	GoAway *struct{} `json:"goAway"`
}

// Abrir conecta, manda o setup e espera o setupComplete (até 20 s).
func Abrir(ctx context.Context, c Config, ev Eventos) (*Sessao, error) {
	hdr := http.Header{"User-Agent": {"barroso-pilot"}}
	if c.Base != HostGoog && c.Chave != "" {
		hdr.Set("Authorization", "Bearer "+c.Chave)
	}
	dctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(dctx, URL(c), &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("sessão Live recusada (HTTP %d): %w", resp.StatusCode, err)
		}
		return nil, err
	}
	conn.SetReadLimit(16 << 20)
	s := &Sessao{conn: conn, ev: ev, fim: make(chan struct{}), imagemNaResposta: c.Base != HostGoog}
	if resp != nil {
		s.Servido = resp.Header.Get("x-served-model")
	}
	b, _ := json.Marshal(Setup(c))
	if err := conn.Write(dctx, websocket.MessageText, b); err != nil {
		conn.CloseNow()
		return nil, err
	}
	_, raw, err := conn.Read(dctx)
	if err != nil {
		conn.CloseNow()
		return nil, fmt.Errorf("esperando setupComplete: %w", err)
	}
	var q quadro
	if json.Unmarshal(raw, &q) != nil || q.SetupComplete == nil {
		conn.CloseNow()
		return nil, errors.New("sessão Live sem setupComplete: " + resumo(raw))
	}
	go s.ler()
	return s, nil
}

func resumo(b []byte) string {
	t := strings.TrimSpace(string(b))
	if len(t) > 300 {
		t = t[:300]
	}
	return t
}

func (s *Sessao) ler() {
	defer close(s.fim)
	for {
		_, raw, err := s.conn.Read(context.Background())
		if err != nil {
			if s.ev.OnFim != nil {
				if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
					err = nil
				}
				s.ev.OnFim(err)
			}
			return
		}
		var q quadro
		if json.Unmarshal(raw, &q) != nil {
			continue
		}
		s.tratar(&q)
	}
}

func (s *Sessao) tratar(q *quadro) {
	e := s.ev
	if sc := q.ServerContent; sc != nil {
		if sc.Interrupted && e.OnInterrompido != nil {
			e.OnInterrompido()
		}
		if sc.InputTranscription != nil && sc.InputTranscription.Text != "" && e.OnFala != nil {
			e.OnFala(sc.InputTranscription.Text)
		}
		if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" && e.OnLegenda != nil {
			e.OnLegenda(sc.OutputTranscription.Text)
		}
		if sc.ModelTurn != nil && e.OnAudio != nil {
			for _, p := range sc.ModelTurn.Parts {
				if p.InlineData != nil && strings.HasPrefix(p.InlineData.MimeType, "audio/") {
					if pcm, err := base64.StdEncoding.DecodeString(p.InlineData.Data); err == nil {
						e.OnAudio(pcm)
					}
				}
			}
		}
		if sc.TurnComplete && e.OnFimTurno != nil {
			e.OnFimTurno()
		}
	}
	if tc := q.ToolCall; tc != nil && e.OnChamada != nil {
		for _, f := range tc.FunctionCalls {
			e.OnChamada(Chamada{ID: f.ID, Nome: f.Name, Args: f.Args})
		}
	}
	if c := q.ToolCallCancellation; c != nil && e.OnCancelar != nil {
		e.OnCancelar(c.IDs)
	}
	if u := q.SessionResumptionUpdate; u != nil && u.Resumable && u.NewHandle != "" && e.OnHandle != nil {
		e.OnHandle(u.NewHandle)
	}
}

func (s *Sessao) enviar(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn.Write(ctx, websocket.MessageText, b)
}

// Audio manda PCM s16le 16 kHz mono.
func (s *Sessao) Audio(ctx context.Context, pcm []byte) error {
	return s.enviar(ctx, map[string]any{"realtimeInput": map[string]any{"audio": map[string]string{
		"data": base64.StdEncoding.EncodeToString(pcm), "mimeType": MimePCM}}})
}

// Quadro manda um frame JPEG da tela.
func (s *Sessao) Quadro(ctx context.Context, jpeg []byte) error {
	return s.enviar(ctx, map[string]any{"realtimeInput": map[string]any{"video": map[string]string{
		"data": base64.StdEncoding.EncodeToString(jpeg), "mimeType": MimeJPEG}}})
}

// Texto manda uma fala digitada como entrada em tempo real.
func (s *Sessao) Texto(ctx context.Context, t string) error {
	return s.enviar(ctx, map[string]any{"realtimeInput": map[string]any{"text": t}})
}

// FimDeAudio avisa que o microfone parou (fecha o fluxo de áudio).
func (s *Sessao) FimDeAudio(ctx context.Context) error {
	return s.enviar(ctx, map[string]any{"realtimeInput": map[string]any{"audioStreamEnd": true}})
}

// Resposta devolve o resultado de uma ferramenta. Com jpeg, a imagem vai junto
// da resposta, então o modelo só continua depois de ver exatamente essa tela.
func (s *Sessao) Resposta(ctx context.Context, c Chamada, resultado map[string]any, jpeg []byte) error {
	fr := map[string]any{"id": c.ID, "name": c.Nome, "response": resultado}
	if len(jpeg) > 0 {
		if s.imagemNaResposta {
			fr["parts"] = []map[string]any{{"inlineData": map[string]any{
				"mimeType": MimeJPEG, "data": base64.StdEncoding.EncodeToString(jpeg)}}}
		} else if err := s.Quadro(ctx, jpeg); err != nil {
			return err
		}
	}
	return s.enviar(ctx, map[string]any{"toolResponse": map[string]any{"functionResponses": []map[string]any{fr}}})
}

// Fechar encerra a conexão.
func (s *Sessao) Fechar() { _ = s.conn.Close(websocket.StatusNormalClosure, "") }

// Fim fecha quando a leitura termina.
func (s *Sessao) Fim() <-chan struct{} { return s.fim }
