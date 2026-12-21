package gravacao

import (
	"image"
	"image/color"
	"sort"
	"strings"
)

// Primitivas de desenho em software sobre *image.RGBA. A gravação não usa GDI
// nem bibliotecas externas: os quadros são compostos aqui, do mesmo jeito em
// qualquer sistema, o que também deixa tudo testável no Linux.

var (
	corPreto    = color.RGBA{0, 0, 0, 255}
	corBranco   = color.RGBA{255, 255, 255, 255}
	corMarca    = color.RGBA{0x32, 0xD7, 0xFF, 255} // ciano, a cor das marcas do overlay
	corVermelho = color.RGBA{0xFF, 0x45, 0x3A, 255}
	corPainel   = color.RGBA{0x1F, 0x20, 0x23, 255}
	corTexto    = color.RGBA{0xF5, 0xF5, 0xF7, 255}
	corApagado  = color.RGBA{0x9A, 0x9A, 0xA0, 255}
	corVerde    = color.RGBA{0x30, 0xD1, 0x58, 255}
	corAmarelo  = color.RGBA{0xFF, 0xD6, 0x0A, 255}
	corAzul     = color.RGBA{0x0A, 0x84, 0xFF, 255}
	corCiano    = color.RGBA{0x32, 0xD7, 0xFF, 255}
)

func ponto(img *image.RGBA, x, y int, c color.RGBA) {
	if !(image.Point{x, y}).In(img.Rect) {
		return
	}
	i := img.PixOffset(x, y)
	img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
}

func retangulo(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	r := image.Rect(x0, y0, x1, y1).Intersect(img.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			ponto(img, x, y, c)
		}
	}
}

// capsula é um retângulo de cantos redondos com raio r.
func capsula(img *image.RGBA, x0, y0, x1, y1, r int, c color.RGBA) {
	if 2*r > y1-y0 {
		r = (y1 - y0) / 2
	}
	if 2*r > x1-x0 {
		r = (x1 - x0) / 2
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			cx, cy := x, y
			if x < x0+r {
				cx = x0 + r
			} else if x >= x1-r {
				cx = x1 - r - 1
			}
			if y < y0+r {
				cy = y0 + r
			} else if y >= y1-r {
				cy = y1 - r - 1
			}
			dx, dy := x-cx, y-cy
			if dx*dx+dy*dy <= r*r {
				ponto(img, x, y, c)
			}
		}
	}
}

func disco(img *image.RGBA, cx, cy, r int, c color.RGBA) {
	for y := -r; y <= r; y++ {
		for x := -r; x <= r; x++ {
			if x*x+y*y <= r*r {
				ponto(img, cx+x, cy+y, c)
			}
		}
	}
}

// anel é uma circunferência de raio r com traço esp.
func anel(img *image.RGBA, cx, cy, r, esp int, c color.RGBA) {
	if esp < 1 {
		esp = 1
	}
	ext := r + esp/2
	in := r - (esp+1)/2
	if in < 0 {
		in = 0
	}
	for y := -ext; y <= ext; y++ {
		for x := -ext; x <= ext; x++ {
			d := x*x + y*y
			if d <= ext*ext && d >= in*in {
				ponto(img, cx+x, cy+y, c)
			}
		}
	}
}

// linha traça um segmento com espessura esp (carimbo redondo a cada passo).
func linha(img *image.RGBA, x0, y0, x1, y1, esp int, c color.RGBA) {
	dx, dy := x1-x0, y1-y0
	n := dx
	if n < 0 {
		n = -n
	}
	if m := dy; m > n || -m > n {
		if m < 0 {
			m = -m
		}
		n = m
	}
	r := esp / 2
	if n == 0 {
		disco(img, x0, y0, r, c)
		return
	}
	for i := 0; i <= n; i++ {
		x := x0 + dx*i/n
		y := y0 + dy*i/n
		if r == 0 {
			ponto(img, x, y, c)
		} else {
			disco(img, x, y, r, c)
		}
	}
}

// poligono preenche pela regra par-ímpar.
func poligono(img *image.RGBA, pts []image.Point, c color.RGBA) {
	if len(pts) < 3 {
		return
	}
	minY, maxY := pts[0].Y, pts[0].Y
	for _, p := range pts {
		if p.Y < minY {
			minY = p.Y
		}
		if p.Y > maxY {
			maxY = p.Y
		}
	}
	for y := minY; y <= maxY; y++ {
		var xs []int
		fy := float64(y) + 0.5
		for i := range pts {
			a, b := pts[i], pts[(i+1)%len(pts)]
			if a.Y == b.Y {
				continue
			}
			if a.Y > b.Y {
				a, b = b, a
			}
			if fy < float64(a.Y) || fy >= float64(b.Y) {
				continue
			}
			t := (fy - float64(a.Y)) / float64(b.Y-a.Y)
			xs = append(xs, int(float64(a.X)+t*float64(b.X-a.X)+0.5))
		}
		sort.Ints(xs)
		for i := 0; i+1 < len(xs); i += 2 {
			for x := xs[i]; x <= xs[i+1]; x++ {
				ponto(img, x, y, c)
			}
		}
	}
}

func contorno(img *image.RGBA, pts []image.Point, esp int, c color.RGBA) {
	for i := range pts {
		a, b := pts[i], pts[(i+1)%len(pts)]
		linha(img, a.X, a.Y, b.X, b.Y, esp, c)
	}
}

// semAcento troca as letras acentuadas pela letra base: a fonte embutida só
// cobre o ASCII imprimível.
var semAcento = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ç", "c", "ñ", "n",
	"Á", "A", "À", "A", "Â", "A", "Ã", "A", "Ä", "A",
	"É", "E", "È", "E", "Ê", "E", "Ë", "E",
	"Í", "I", "Ì", "I", "Î", "I", "Ï", "I",
	"Ó", "O", "Ò", "O", "Ô", "O", "Õ", "O", "Ö", "O",
	"Ú", "U", "Ù", "U", "Û", "U", "Ü", "U",
	"Ç", "C", "Ñ", "N",
	"·", "-", "…", "...", "—", "-", "–", "-", "→", "->",
	"“", "\"", "”", "\"", "‘", "'", "’", "'", "º", "o", "ª", "a",
	"\n", " ", "\t", " ", "\r", "",
)

// ascii devolve o texto só com o que a fonte sabe desenhar.
func ascii(s string) string {
	s = semAcento.Replace(s)
	b := make([]byte, 0, len(s))
	for _, r := range s {
		if r < 32 || r > 126 {
			b = append(b, '?')
			continue
		}
		b = append(b, byte(r))
	}
	return string(b)
}

// larguraTexto é a largura em pixels do texto na escala dada.
func larguraTexto(s string, escala int) int {
	return len(ascii(s)) * fonteLarg * escala
}

// texto desenha s com o canto superior esquerdo em (x, y).
func texto(img *image.RGBA, x, y int, s string, c color.RGBA, escala int) {
	if escala < 1 {
		escala = 1
	}
	for i, ch := range []byte(ascii(s)) {
		g := &fonteDados[ch-32]
		ox := x + i*fonteLarg*escala
		for ly := 0; ly < fonteAlt; ly++ {
			bits := g[ly]
			if bits == 0 {
				continue
			}
			for lx := 0; lx < fonteColuna; lx++ {
				if bits&(1<<(fonteColuna-1-lx)) == 0 {
					continue
				}
				if escala == 1 {
					ponto(img, ox+lx, y+ly, c)
				} else {
					retangulo(img, ox+lx*escala, y+ly*escala, ox+(lx+1)*escala, y+(ly+1)*escala, c)
				}
			}
		}
	}
}

// cortar encurta o texto para caber em larg pixels.
func cortar(s string, larg, escala int) string {
	s = ascii(s)
	max := larg / (fonteLarg * escala)
	if max < 1 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

// etiqueta é texto claro sobre uma tarja escura.
func etiqueta(img *image.RGBA, x, y int, s string, frente, fundo color.RGBA, escala int) {
	w := larguraTexto(s, escala) + 8*escala
	h := fonteAlt*escala + 4*escala
	retangulo(img, x, y, x+w, y+h, fundo)
	texto(img, x+4*escala, y+2*escala, s, frente, escala)
}
