package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestResolverGoogleComChaveSemPrefixoBK(t *testing.T) {
	t.Setenv(EnvAPIKey, "AIza-test")
	d, err := Resolver(Preferencias{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Provider != ProviderGoogle || d.APIKey != "AIza-test" || d.BaseURL != "" {
		t.Fatalf("got %+v", d)
	}
	if d.Modelo != ModeloVozGoogle || d.Modelo == "" {
		t.Fatalf("voz não fixada no melhor modelo live free-tier: %q", d.Modelo)
	}
	if d.QuickModel != ModeloQuickGoogle {
		t.Fatalf("quick model %q", d.QuickModel)
	}
}

func TestResolverBarrosoPeloPrefixoDash(t *testing.T) {
	t.Setenv(EnvAPIKey, "bk-livekey")
	d, err := Resolver(Preferencias{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Provider != ProviderBarroso || d.APIKey != "bk-livekey" || d.BaseURL != DefaultBaseURL {
		t.Fatalf("got %+v", d)
	}
	if d.Modelo != ModeloVozBarroso || d.QuickModel != ModeloQuickBarroso {
		t.Fatalf("models %+v", d)
	}
}

func TestResolverBKUnderscoreIsNotBarroso(t *testing.T) {
	t.Setenv(EnvAPIKey, "bk_legacy")
	d, err := Resolver(Preferencias{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Provider != ProviderGoogle || d.BaseURL != "" {
		t.Fatalf("`bk_` must not select Barroso Keys: %+v", d)
	}
}

func TestResolverBarrosoPeloPrefixoDashAtual(t *testing.T) {
	t.Setenv(EnvAPIKey, "bk-livekey")
	d, err := Resolver(Preferencias{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Provider != ProviderBarroso || d.APIKey != "bk-livekey" || d.BaseURL != DefaultBaseURL {
		t.Fatalf("chave Barroso Keys não roteada pelo prefixo emitido: %+v", d)
	}
}

func TestResolverExigeUmaChave(t *testing.T) {
	t.Setenv(EnvAPIKey, "")
	if _, err := Resolver(Preferencias{}); err == nil {
		t.Fatal("esperava erro quando PILOT_API_KEY está ausente")
	}
}

func TestDicionarioIgnoraBrancosEComentarios(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dicionario.txt")
	if err := os.WriteFile(p, []byte("# empresa\r\nBarroso\r\n\nMariana\n KIS \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Dicionario(p)
	want := []string{"Barroso", "Mariana", "KIS"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestCarregarLeModoDoDisco(t *testing.T) {
	d := t.TempDir()
	t.Setenv("BARROSO_PILOT_HOME", d)
	if err := os.WriteFile(filepath.Join(d, "config.json"), []byte(`{"pilot_mode":"guia","dictionary":"x.txt"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Carregar()
	if p.Modo != "guia" || p.Dicionario != "x.txt" {
		t.Fatalf("got %+v", p)
	}
}

func TestGravacaoLigadaPorPadraoEDesligavel(t *testing.T) {
	d := t.TempDir()
	t.Setenv("BARROSO_PILOT_HOME", d)
	if !Carregar().GravarSessao() {
		t.Fatal("sem config.json a gravação da sessão fica ligada")
	}
	arq := filepath.Join(d, "config.json")
	if err := os.WriteFile(arq, []byte(`{"pilot_mode":"dirige"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Carregar().GravarSessao() {
		t.Fatal("config sem o campo: gravação ligada")
	}
	if err := os.WriteFile(arq, []byte(`{"session_recording":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if Carregar().GravarSessao() {
		t.Fatal("session_recording=false desliga a gravação")
	}
	if err := os.WriteFile(arq, []byte(`{"session_recording":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Carregar().GravarSessao() {
		t.Fatal("session_recording=true liga a gravação")
	}
}

func TestDefinirCampoPreservaOResto(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BARROSO_PILOT_HOME", dir)
	caminho := filepath.Join(dir, "config.json")
	// sem arquivo: cria
	if err := DefinirCampo("speed", "fast"); err != nil {
		t.Fatal(err)
	}
	if p := Carregar(); p.Velocidade != "fast" {
		t.Fatalf("speed = %q", p.Velocidade)
	}
	// campos que já estavam (inclusive desconhecidos) ficam
	if err := os.WriteFile(caminho, []byte(`{"pilot_mode":"guia","session_recording":false,"futuro":{"a":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DefinirCampo("speed", "deliberate"); err != nil {
		t.Fatal(err)
	}
	p := Carregar()
	if p.Velocidade != "deliberate" || p.Modo != "guia" || p.GravarSessao() {
		t.Fatalf("config depois de DefinirCampo: %+v", p)
	}
	b, _ := os.ReadFile(caminho)
	if !strings.Contains(string(b), `"futuro"`) {
		t.Fatalf("o campo desconhecido sumiu: %s", b)
	}
	// arquivo inválido não é sobrescrito
	if err := os.WriteFile(caminho, []byte(`{quebrado`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DefinirCampo("speed", "fast"); err == nil {
		t.Fatal("config.json inválido devia dar erro")
	}
	if b, _ := os.ReadFile(caminho); string(b) != `{quebrado` {
		t.Fatalf("o arquivo inválido foi alterado: %s", b)
	}
}

func TestCarregarLeOpcoesAvancadasDoPilot(t *testing.T) {
	d := t.TempDir()
	t.Setenv("BARROSO_PILOT_HOME", d)
	js := `{"pointer_quiet_ms":2000,"keyboard_quiet_ms":7000,"click_quiet_ms":4000,
"app_allow":["com.apple.Safari"],"app_deny":["com.apple.keychainaccess"],
"frame_rate":2,"risk_classifier":"on","persist_tasks":false}`
	if err := os.WriteFile(filepath.Join(d, "config.json"), []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}
	p := Carregar()
	if p.QuietudePonteiroMs != 2000 || p.QuietudeTecladoMs != 7000 || p.QuietudeCliqueMs != 4000 {
		t.Fatalf("quietude: %+v", p)
	}
	if !reflect.DeepEqual(p.AppsPermitidos, []string{"com.apple.Safari"}) || !reflect.DeepEqual(p.AppsNegados, []string{"com.apple.keychainaccess"}) {
		t.Fatalf("apps: %+v", p)
	}
	if p.QuadrosPorSegundo != 2 || p.ClassificadorRisco != "on" {
		t.Fatalf("fps/classificador: %+v", p)
	}
	if p.GuardarTarefas() {
		t.Fatal("persist_tasks=false deve desligar")
	}
	if !(Preferencias{}).GuardarTarefas() {
		t.Fatal("padrão: guarda tarefas")
	}
}
