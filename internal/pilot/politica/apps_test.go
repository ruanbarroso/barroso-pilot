package politica

import "testing"

func TestAppsVazioPermiteTudo(t *testing.T) {
	if ok, _ := (Apps{}).Avaliar("com.x", "X"); !ok {
		t.Fatal("filtro vazio permite tudo")
	}
	if ok, _ := (Apps{}).Avaliar("", ""); !ok {
		t.Fatal("filtro vazio permite até app desconhecido")
	}
}

func TestAppsNegados(t *testing.T) {
	f := Apps{Negados: []string{"com.apple.keychainaccess", "KeePass.exe"}}
	if ok, m := f.Avaliar("com.apple.KeychainAccess", "Acesso às Chaves"); ok || m == "" {
		t.Fatalf("keychain deve ser negado: %v %q", ok, m)
	}
	if ok, _ := f.Avaliar("", "keepass.exe"); ok {
		t.Fatal("negado por nome de executável")
	}
	if ok, _ := f.Avaliar("", "keepass"); ok {
		t.Fatal(".exe é opcional")
	}
	if ok, _ := f.Avaliar("com.apple.Safari", "Safari"); !ok {
		t.Fatal("outros apps passam")
	}
}

func TestAppsPermitidos(t *testing.T) {
	f := Apps{Permitidos: []string{"com.apple.Safari", "Notes"}}
	if ok, _ := f.Avaliar("com.apple.Safari", "Safari"); !ok {
		t.Fatal("Safari está na lista")
	}
	if ok, _ := f.Avaliar("com.apple.notes", "Notes"); !ok {
		t.Fatal("casa pelo nome do app")
	}
	if ok, m := f.Avaliar("com.apple.Terminal", "Terminal"); ok || m == "" {
		t.Fatal("Terminal fora da lista deve ser recusado")
	}
	if ok, _ := f.Avaliar("", ""); ok {
		t.Fatal("app desconhecido com lista de permitidos deve ser recusado")
	}
}

func TestAppsNegadosVenceSobrePermitidos(t *testing.T) {
	f := Apps{Permitidos: []string{"com.apple.Safari"}, Negados: []string{"com.apple.Safari"}}
	if ok, _ := f.Avaliar("com.apple.Safari", "Safari"); ok {
		t.Fatal("negados vale sempre")
	}
}

func TestAcaoMutante(t *testing.T) {
	for _, v := range []string{"click", "double", "rightclick", "drag", "scroll", "type", "press"} {
		if !AcaoMutante(v) {
			t.Errorf("%s muda algo", v)
		}
	}
	for _, v := range []string{"move", "wait", "open", ""} {
		if AcaoMutante(v) {
			t.Errorf("%s não passa pelo filtro", v)
		}
	}
}
