package plataforma

import (
	"testing"
)

func TestMacInterpretarCombo(t *testing.T) {
	c, err := macInterpretarCombo("ctrl + a")
	if err != nil || len(c.Modificadores) != 1 || c.Tecla != 0x00 || !c.TemTecla || c.Flags != macFlagControl {
		t.Fatalf("ctrl+a: %+v %v", c, err)
	}
	c, err = macInterpretarCombo("Right")
	if err != nil || c.Tecla != 0x7C || c.Flags != macFlagFn|macFlagNumPad {
		t.Fatalf("right: %+v %v", c, err)
	}
	for _, ruim := range []string{"", "ctrl+a+b", "ctrl+çç", "foo"} {
		if _, err := macInterpretarCombo(ruim); err == nil {
			t.Errorf("%q devia falhar", ruim)
		}
	}
	if _, err := macInterpretarCombo("shift"); err != nil {
		t.Errorf("modificador sozinho é válido: %v", err)
	}
}

func TestMacAdaptarAtalhoPC(t *testing.T) {
	c, _ := macInterpretarCombo("ctrl+c")
	a := macAdaptarAtalhoPC(c)
	if len(a.Modificadores) != 1 || a.Modificadores[0] != 0x37 || a.Flags != macFlagCommand || a.Tecla != 0x08 {
		t.Fatalf("ctrl+c -> %+v", a)
	}
	c, _ = macInterpretarCombo("ctrl+y")
	a = macAdaptarAtalhoPC(c)
	if a.Tecla != 0x06 || a.Flags != macFlagCommand|macFlagShift {
		t.Fatalf("ctrl+y -> %+v", a)
	}
	for _, lit := range []string{"ctrl+alt+c", "ctrl+shift+a", "ctrl+Tab", "ctrl+w", "alt+a", "cmd+c"} {
		c, _ := macInterpretarCombo(lit)
		if a := macAdaptarAtalhoPC(c); a.Flags != c.Flags || a.Tecla != c.Tecla {
			t.Errorf("%s não devia ser traduzido: %+v", lit, a)
		}
	}
}

func TestMacConversoes(t *testing.T) {
	if _, err := macEscalaOk(0, 10); err == nil {
		t.Error("escala 0")
	}
	e, _ := macEscalaOk(3024, 1512)
	if e != 2 || macParaPontos(5000, e, 3024) != 1511.5 || macParaPontos(-3, e, 3024) != 0 || macParaPixels(10.4, 2) != 21 {
		t.Errorf("conversões erradas")
	}
	cam := macCaminho(0, 0, 600, 0)
	if cam[len(cam)-1] != [2]int{600, 0} || len(cam) != 10 {
		t.Errorf("caminho: %v", cam)
	}
	if got := macCaminho(5, 5, 5, 5); len(got) != 1 || got[0] != [2]int{5, 5} {
		t.Errorf("sem movimento: %v", got)
	}
}

func TestMacPixels(t *testing.T) {
	if f, err := macFormatoDeBitmapInfo(2|2<<12, 32); err != nil || f != macBGRA {
		t.Errorf("BGRA: %v %v", f, err)
	}
	if _, err := macFormatoDeBitmapInfo(2|2<<12, 64); err == nil {
		t.Error("64 bpp devia falhar")
	}
	if _, err := macFormatoDeBitmapInfo(0, 32); err == nil {
		t.Error("none devia falhar")
	}
	src := []byte{10, 20, 30, 0, 1, 2, 3, 0, 99, 99, 99, 99, 99, 99, 99, 99}
	img, err := macConverterPixels(src, 2, 1, 8, macBGRA)
	if err != nil || img.Pix[0] != 30 || img.Pix[2] != 10 || img.Pix[3] != 255 || img.Pix[4] != 3 {
		t.Errorf("conv: %v %v", img, err)
	}
	if _, err := macConverterPixels(src[:6], 2, 1, 8, macBGRA); err == nil {
		t.Error("dados curtos")
	}
	r := macRedimensionar(img, 4, 2)
	if r.Bounds().Dx() != 4 || r.Bounds().Dy() != 2 {
		t.Error("redimensionar")
	}
}

func TestMacTextoEEventos(t *testing.T) {
	if macNomeTecla(0x35) != "escape" || macNomeTecla(0x4C) != "enter" || macNomeTecla(0) != "outra" {
		t.Error("nomes")
	}
	if macTruncar("abcdef", 4) != "abc…" || macTruncar("ab", 4) != "ab" {
		t.Error("truncar")
	}
}
