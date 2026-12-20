// Package captura prepara frames para o modelo: reduz a tela, codifica em
// JPEG e decide se a tela mudou o bastante para valer um novo envio.
package captura

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
)

// Reduzir devolve a imagem com o maior lado <= max, mantendo a proporção
// (média por caixa). A grade 0-1000 do modelo cobre a imagem inteira, então
// reduzir não muda as coordenadas.
func Reduzir(src *image.RGBA, max int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	maior := w
	if h > maior {
		maior = h
	}
	if maior <= max {
		return src
	}
	nw, nh := w*max/maior, h*max/maior
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, (y+1)*h/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, (x+1)*w/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, n int
			for yy := y0; yy < y1; yy++ {
				i := src.PixOffset(b.Min.X+x0, b.Min.Y+yy)
				for xx := x0; xx < x1; xx++ {
					r += int(src.Pix[i])
					g += int(src.Pix[i+1])
					bl += int(src.Pix[i+2])
					n++
					i += 4
				}
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}

// JPEG codifica com a qualidade dada.
func JPEG(img image.Image, qualidade int) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: qualidade}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Miniatura é a imagem em cinza de 160 px de largura usada para comparar telas.
type Miniatura struct {
	W, H int
	Pix  []uint8
}

// NovaMiniatura calcula a luminância reduzida.
func NovaMiniatura(src *image.RGBA) Miniatura {
	r := Reduzir(src, 160)
	b := r.Bounds()
	m := Miniatura{W: b.Dx(), H: b.Dy(), Pix: make([]uint8, b.Dx()*b.Dy())}
	for y := 0; y < m.H; y++ {
		for x := 0; x < m.W; x++ {
			i := r.PixOffset(b.Min.X+x, b.Min.Y+y)
			m.Pix[y*m.W+x] = uint8((299*int(r.Pix[i]) + 587*int(r.Pix[i+1]) + 114*int(r.Pix[i+2])) / 1000)
		}
	}
	return m
}

// Mudou diz se duas miniaturas diferem de verdade: pixel muda se a
// luminância varia mais de 24; a tela mudou se a média passa de 0,5 ou 0,25%
// dos pixels mudaram. Cursor e ruído de JPEG não passam disso.
func Mudou(a, b Miniatura) bool {
	if a.W != b.W || a.H != b.H || len(a.Pix) == 0 {
		return true
	}
	var soma, mudados int
	for i := range a.Pix {
		d := int(a.Pix[i]) - int(b.Pix[i])
		if d < 0 {
			d = -d
		}
		soma += d
		if d > 24 {
			mudados++
		}
	}
	n := len(a.Pix)
	return float64(soma)/float64(n) >= 0.5 || float64(mudados)/float64(n) >= 0.0025
}

// Mira devolve uma cópia de img com uma mira vermelha (anel e cruz) em (x, y),
// que são pixels de img. Serve para o modelo ver onde o clique caiu.
func Mira(src *image.RGBA, x, y int) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	copy(dst.Pix, src.Pix)
	const r = 16
	pinta := func(px, py int, vermelho bool) {
		if image.Pt(px, py).In(b) {
			c := color.RGBA{255, 0, 0, 255}
			if !vermelho {
				c = color.RGBA{255, 255, 255, 255}
			}
			dst.SetRGBA(px, py, c)
		}
	}
	for d := -r - 6; d <= r+6; d++ {
		for _, w := range []int{-1, 0, 1} {
			pinta(x+d, y+w, w == 0)
			pinta(x+w, y+d, w == 0)
		}
	}
	for a := 0; a < 720; a++ {
		s, c := math.Sincos(float64(a) * math.Pi / 360)
		for _, rr := range []float64{r - 1, r, r + 1} {
			pinta(x+int(math.Round(rr*c)), y+int(math.Round(rr*s)), rr == r)
		}
	}
	return dst
}
