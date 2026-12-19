package captura

import (
	"image"
	"image/color"
	"testing"
)

func tela(w, h int, c color.RGBA) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(m.Pix); i += 4 {
		m.Pix[i], m.Pix[i+1], m.Pix[i+2], m.Pix[i+3] = c.R, c.G, c.B, 255
	}
	return m
}

func TestReduzirEJPEG(t *testing.T) {
	r := Reduzir(tela(1920, 1080, color.RGBA{200, 10, 10, 255}), 1280)
	if r.Bounds().Dx() != 1280 || r.Bounds().Dy() != 720 {
		t.Fatalf("tamanho %v", r.Bounds())
	}
	b, err := JPEG(r, 70)
	if err != nil || len(b) < 100 {
		t.Fatal(err, len(b))
	}
}

func TestMudou(t *testing.T) {
	a := tela(1000, 600, color.RGBA{230, 230, 230, 255})
	b := tela(1000, 600, color.RGBA{230, 230, 230, 255})
	if Mudou(NovaMiniatura(a), NovaMiniatura(b)) {
		t.Fatal("iguais")
	}
	for y := 100; y < 140; y++ { // botão novo: ~0,7% da tela
		for x := 100; x < 220; x++ {
			b.SetRGBA(x, y, color.RGBA{20, 20, 20, 255})
		}
	}
	if !Mudou(NovaMiniatura(a), NovaMiniatura(b)) {
		t.Fatal("botão novo deve contar")
	}
	c := tela(1000, 600, color.RGBA{230, 230, 230, 255})
	for y := 300; y < 312; y++ { // cursor: pequeno
		for x := 300; x < 306; x++ {
			c.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
		}
	}
	if Mudou(NovaMiniatura(a), NovaMiniatura(c)) {
		t.Fatal("cursor não deve contar")
	}
}
