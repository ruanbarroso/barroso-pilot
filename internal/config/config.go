// Package config lê uma única chave PILOT_API_KEY e decide o backend pelo
// prefixo `bk-`: Barroso Keys; demais chaves: Google AI Studio. Guarda também
// preferências sem segredos em ~/.barroso-pilot/config.json.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// Única credencial. Apenas `bk-` seleciona Barroso Keys; qualquer outra
	// chave é tratada como Google AI Studio.
	EnvAPIKey = "PILOT_API_KEY"

	// DefaultBaseURL é fixo; o usuário não configura URL.
	DefaultBaseURL   = "https://keys.barroso.tec.br/v1"
	BarrosoKeyPrefix = "bk-"
)

// Provider é um endpoint Chat Completions: base URL + chave.
type Provider struct {
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key,omitempty"`
}

// Credenciais é a única chave informada pelo usuário. O backend é derivado
// do prefixo em Resolver, sem outra URL ou opção de provider.
type Credenciais struct {
	APIKey string
}

// Preferencias é o config do pilot (~/.barroso-pilot/config.json).
type Preferencias struct {
	Dicionario string `json:"dictionary"` // palavras-chave, uma por linha
	ModoTrava  bool   `json:"latch_mode"` // true depois de dois toques rápidos
	Modo       string `json:"pilot_mode"` // dirige (padrão, YOLO), cauteloso, guia ou simulacao
	// Gravacao liga a gravação local da sessão do Pilot (linha do tempo,
	// quadros e áudio em <home>/sessoes). Ausente = ligada; false desliga.
	Gravacao *bool `json:"session_recording,omitempty"`
	// Velocidade do Pilot: "deliberate", "balanced" (padrão) ou "fast". O
	// botão de velocidade do painel e a voz ("modo rápido") gravam aqui.
	Velocidade string `json:"speed,omitempty"`

	// Quietude (ms) que o usuário precisa ficar parado, por tipo de entrada,
	// para uma pausa suave do Pilot acabar. 0 = padrão (5 s).
	QuietudePonteiroMs int `json:"pointer_quiet_ms,omitempty"`
	QuietudeTecladoMs  int `json:"keyboard_quiet_ms,omitempty"`
	QuietudeCliqueMs   int `json:"click_quiet_ms,omitempty"`

	// AppsPermitidos e AppsNegados filtram em qual aplicativo o Pilot pode agir
	// (id do pacote no macOS, ex. com.apple.Safari; nome do .exe no Windows).
	// Negados vale sempre; com Permitidos preenchida, só os dela valem.
	AppsPermitidos []string `json:"app_allow,omitempty"`
	AppsNegados    []string `json:"app_deny,omitempty"`

	// QuadrosPorSegundo é o ritmo máximo do vídeo da tela enviado ao modelo
	// enquanto o Pilot age (0 = padrão do agente; limitado a 1..4).
	QuadrosPorSegundo float64 `json:"frame_rate,omitempty"`

	// ClassificadorRisco liga o classificador assíncrono de risco das ações
	// ("on"); vazio ou "off" = desligado.
	ClassificadorRisco string `json:"risk_classifier,omitempty"`

	// PersistirTarefas guarda a tarefa em curso em <home>/tarefas para retomar
	// depois de fechar o Pilot. Ausente = ligado; false desliga.
	PersistirTarefas *bool `json:"persist_tasks,omitempty"`
}

// GuardarTarefas diz se as tarefas do Pilot ficam em disco (padrão: sim).
func (p Preferencias) GuardarTarefas() bool {
	return p.PersistirTarefas == nil || *p.PersistirTarefas
}

// GravarSessao diz se a sessão do Pilot deve ser gravada em disco (padrão: sim).
func (p Preferencias) GravarSessao() bool {
	return p.Gravacao == nil || *p.Gravacao
}

// Modelos fixos por backend. O free tier e a qualidade do Live Google foram
// conferidos no pricing e na sonda de 2026-10-22.
const (
	ModeloVozBarroso   = "barroso-stt-stream"
	ModeloQuickBarroso = "barroso-quick"
	ModeloVozGoogle    = "gemini-3.5-transcribe-live"
	ModeloQuickGoogle  = "gemini-3.5-flash-lite"
	// Transcrição de reserva (áudio inteiro) quando a Live não devolve nada.
	ModeloSTTBarroso = "barroso-stt"
	ModeloSTTGoogle  = "gemini-3.5-flash-lite"

	ProviderBarroso = "barroso"
	ProviderGoogle  = "google"
)

// Home é o diretório de dados do pilot.
func Home() string {
	if h := os.Getenv("BARROSO_PILOT_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".barroso-pilot")
}

// DirHarness é o diretório de dados do Barroso Harness.
func DirHarness() string {
	if h := os.Getenv("BARROSO_HARNESS_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".barroso-harness")
}

// Chave lê a única variável de credencial do app. A chave não é salva em
// config.json; pode ser passada em runtime pelo ambiente do processo.
func Chave() (Credenciais, error) {
	key := strings.TrimSpace(os.Getenv(EnvAPIKey))
	if key == "" {
		return Credenciais{}, fmt.Errorf("defina %s com uma chave do Google AI Studio ou do Barroso Keys", EnvAPIKey)
	}
	return Credenciais{APIKey: key}, nil
}

// Carregar lê preferências sem segredos; as opções de modelo/provider não são
// configuráveis para manter a seleção determinística por formato de chave.
func Carregar() Preferencias {
	p := Preferencias{Dicionario: filepath.Join(Home(), "dicionario.txt")}
	b, err := os.ReadFile(filepath.Join(Home(), "config.json"))
	if err != nil {
		return p
	}
	var disk Preferencias
	if json.Unmarshal(b, &disk) != nil {
		return p
	}
	if disk.Dicionario != "" {
		p.Dicionario = disk.Dicionario
	}
	p.Modo = disk.Modo
	p.ModoTrava = disk.ModoTrava
	p.Gravacao = disk.Gravacao
	p.Velocidade = disk.Velocidade
	p.QuietudePonteiroMs = disk.QuietudePonteiroMs
	p.QuietudeTecladoMs = disk.QuietudeTecladoMs
	p.QuietudeCliqueMs = disk.QuietudeCliqueMs
	p.AppsPermitidos = disk.AppsPermitidos
	p.AppsNegados = disk.AppsNegados
	p.QuadrosPorSegundo = disk.QuadrosPorSegundo
	p.ClassificadorRisco = disk.ClassificadorRisco
	p.PersistirTarefas = disk.PersistirTarefas
	return p
}

// Destino é o backend e os modelos fixos selecionados pela chave.
type Destino struct {
	Provider   string
	BaseURL    string
	APIKey     string
	Modelo     string
	QuickModel string
	STTModel   string
}

// Resolver usa só o prefixo da chave: `bk-` é Barroso Keys; qualquer outro
// formato é uma chave Google AI Studio. Não há provider, URL ou modelo manual.
func Resolver(_ Preferencias) (Destino, error) {
	c, err := Chave()
	if err != nil {
		return Destino{}, err
	}
	if strings.HasPrefix(c.APIKey, BarrosoKeyPrefix) {
		return Destino{
			Provider: ProviderBarroso, BaseURL: DefaultBaseURL, APIKey: c.APIKey,
			Modelo: ModeloVozBarroso, QuickModel: ModeloQuickBarroso, STTModel: ModeloSTTBarroso,
		}, nil
	}
	return Destino{
		Provider: ProviderGoogle, APIKey: c.APIKey,
		Modelo: ModeloVozGoogle, QuickModel: ModeloQuickGoogle, STTModel: ModeloSTTGoogle,
	}, nil
}

// Salvar grava o config do pilot (best effort).
func Salvar(p Preferencias) {
	_ = os.MkdirAll(Home(), 0o700)
	b, _ := json.MarshalIndent(p, "", "  ")
	_ = os.WriteFile(filepath.Join(Home(), "config.json"), b, 0o600)
}

// DefinirCampo grava um campo do config.json sem tocar nos outros (inclusive
// os que esta versão não conhece). Cria o arquivo se não existir.
func DefinirCampo(nome string, valor any) error {
	caminho := filepath.Join(Home(), "config.json")
	campos := map[string]json.RawMessage{}
	if b, err := os.ReadFile(caminho); err == nil {
		if err := json.Unmarshal(b, &campos); err != nil {
			return fmt.Errorf("config.json inválido, não alterei: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	v, err := json.Marshal(valor)
	if err != nil {
		return err
	}
	campos[nome] = v
	b, err := json.MarshalIndent(campos, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Home(), 0o700); err != nil {
		return err
	}
	tmp := caminho + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, caminho)
}

// Dicionario lê as palavras-chave, uma por linha, ignorando comentários (#).
func Dicionario(caminho string) []string {
	b, err := os.ReadFile(caminho)
	if err != nil {
		return nil
	}
	var out []string
	for _, ln := range strings.Split(string(b), "\n") {
		ln = strings.TrimSpace(strings.TrimSuffix(ln, "\r"))
		if ln == "" || strings.HasPrefix(ln, "#") {
			continue
		}
		out = append(out, ln)
	}
	return out
}
