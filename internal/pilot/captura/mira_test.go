package captura

import (
	"image"
	"image/color"
	"testing"
)

func TestMiraDesenhaSemAlterarOriginal(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 100, 100))
	out := Mira(src, 50, 50)
	if got := out.RGBAAt(50, 50); got != (color.RGBA{255, 0, 0, 255}) {
		t.Fatalf("centro = %v, quer vermelho", got)
	}
	if got := src.RGBAAt(50, 50); got != (color.RGBA{}) {
		t.Fatalf("original foi alterado: %v", got)
	}
	Mira(src, 0, 0) // borda: não pode entrar em pânico
}
