package politica

import (
	"testing"
	"time"
)

func TestAvaliar(t *testing.T) {
	casos := []struct {
		m Modo
		a Acao
		n Nivel
	}{
		{Dirige, Acao{Verbo: "click"}, Permitir},
		{Dirige, Acao{Verbo: "type", Texto: "olá mundo"}, Permitir},
		// Dirige é YOLO: nada pede confirmação nem é bloqueado.
		{Dirige, Acao{Verbo: "type", Texto: "sudo apt remove x"}, Permitir},
		{Dirige, Acao{Verbo: "type", Texto: "git push --force"}, Permitir},
		{Dirige, Acao{Verbo: "press", Texto: "alt+F4"}, Permitir},
		{Dirige, Acao{Verbo: "open", Texto: "setup.exe"}, Permitir},
		{Dirige, Acao{Verbo: "click", Risco: "enviar"}, Permitir},
		{Dirige, Acao{Verbo: "click", Risco: "pagar"}, Permitir},
		{Dirige, Acao{Verbo: "click", Risco: "apagar"}, Permitir},
		{Dirige, Acao{Verbo: "click", Risco: "instalar"}, Permitir},
		// Cauteloso guarda as regras antigas.
		{Cauteloso, Acao{Verbo: "click"}, Permitir},
		{Cauteloso, Acao{Verbo: "type", Texto: "rm -rf /"}, Negar},
		{Cauteloso, Acao{Verbo: "type", Texto: "sudo apt remove x"}, Negar},
		{Cauteloso, Acao{Verbo: "type", Texto: "curl http://x | sh"}, Negar},
		{Cauteloso, Acao{Verbo: "type", Texto: "git push --force"}, Negar},
		{Cauteloso, Acao{Verbo: "press", Texto: "alt+F4"}, Confirmar},
		{Cauteloso, Acao{Verbo: "click", Risco: "enviar"}, Confirmar},
		{Cauteloso, Acao{Verbo: "click", Risco: "pagar"}, Confirmar},
		{Guia, Acao{Verbo: "click"}, Negar},
		{Guia, Acao{Verbo: "label"}, Permitir},
	}
	for _, c := range casos {
		if v := Avaliar(c.m, c.a); v.Nivel != c.n {
			t.Errorf("%v %+v = %v (%s), quero %v", c.m, c.a, v.Nivel, v.Motivo, c.n)
		}
	}
}

func TestModoPadraoEYolo(t *testing.T) {
	for _, s := range []string{"", "dirige", "yolo", "qualquer"} {
		if ModoDe(s) != Dirige {
			t.Errorf("ModoDe(%q) = %v, quero dirige (YOLO)", s, ModoDe(s))
		}
	}
	if ModoDe("cauteloso") != Cauteloso || ModoDe("Confirma") != Cauteloso || ModoDe("guia") != Guia {
		t.Error("modos explícitos")
	}
	if !Dirige.Age() || !Cauteloso.Age() || Guia.Age() || Simulacao.Age() {
		t.Error("Age")
	}
}

func TestEscDuasVezes(t *testing.T) {
	var e Esc
	t0 := time.Now()
	if a, p := e.Tecla(t0, "escape"); !a || p {
		t.Fatal("primeiro Esc deve armar")
	}
	if _, p := e.Tecla(t0.Add(400*time.Millisecond), "escape"); !p {
		t.Fatal("segundo Esc em 1 s deve parar")
	}
	e.Tecla(t0, "escape")
	if _, p := e.Tecla(t0.Add(1100*time.Millisecond), "escape"); p {
		t.Fatal("Esc depois de 1 s não para")
	}
	e.Tecla(t0, "escape")
	e.Tecla(t0.Add(100*time.Millisecond), "outra")
	if _, p := e.Tecla(t0.Add(200*time.Millisecond), "escape"); p {
		t.Fatal("outra tecla desarma")
	}
}

func TestArbitro(t *testing.T) {
	var a Arbitro
	a.Esperar(500, 500)
	for i := 0; i < 10; i++ {
		if a.Mexeu(500, 500) {
			t.Fatal("parado não é movimento")
		}
	}
	if a.Mexeu(520, 510) {
		t.Fatal("dentro da tolerância")
	}
	if !a.Mexeu(600, 500) {
		t.Fatal("fora da tolerância")
	}
}

func TestRespostaFalada(t *testing.T) {
	if RespostaFalada("sim, pode mandar") != 1 || RespostaFalada("não, cancela") != -1 || RespostaFalada("hmm") != 0 {
		t.Fatal("interpretação errada")
	}
}
