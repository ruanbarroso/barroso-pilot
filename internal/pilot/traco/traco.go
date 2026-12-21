// Package traco transforma as marcas do Pilot (círculo, seta, sublinhado,
// tique, caixa) em traços com cara de feitos à mão: linhas de pontos, sempre
// as mesmas para a mesma marca, que cada sistema só precisa ligar. Também diz
// onde fica o X que dispensa os desenhos. Não desenha nada: é só geometria,
// igual no Windows, no Linux, no macOS e nos quadros da gravação.
package traco

import (
	"math"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// P é um ponto da tela, em pixels.
type P struct{ X, Y int }

// Ret é um retângulo da tela, em pixels (X1,Y1 incluso; X2,Y2 excluso).
type Ret struct{ X0, Y0, X1, Y1 int }

// Vazio diz se o retângulo não tem área.
func (r Ret) Vazio() bool { return r.X1 <= r.X0 || r.Y1 <= r.Y0 }

// Contem diz se (x,y) está no retângulo aumentado de folga pixels.
func (r Ret) Contem(x, y, folga int) bool {
	return !r.Vazio() && x >= r.X0-folga && x < r.X1+folga && y >= r.Y0-folga && y < r.Y1+folga
}

// fase é um número entre 0 e 2π que depende só da marca: o tremido de cada
// desenho é diferente, mas o mesmo desenho sai sempre igual.
func fase(m host.Marca) float64 {
	h := uint32(2166136261)
	for _, v := range []int{int(m.Tipo), m.X1, m.Y1, m.X2, m.Y2} {
		h = (h ^ uint32(v)) * 16777619
	}
	return float64(h%6283) / 1000
}

func pt(x, y float64) P { return P{int(math.Round(x)), int(math.Round(y))} }

// Linhas devolve os traços da marca: cada item é uma linha de pontos a ligar
// em ordem. A legenda (Texto) não tem traço.
func Linhas(m host.Marca) [][]P {
	f := fase(m)
	switch m.Tipo {
	case host.Circulo:
		return [][]P{circulo(float64(m.X1), float64(m.Y1), float64(max(m.X2, 6)), f)}
	case host.Caixa:
		x0, y0, x1, y1 := min(m.X1, m.X2), min(m.Y1, m.Y2), max(m.X1, m.X2), max(m.Y1, m.Y2)
		return [][]P{{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}, {x0, y0}}}
	case host.Seta:
		return seta(float64(m.X1), float64(m.Y1), float64(m.X2), float64(m.Y2), f)
	case host.Sublinhado:
		return [][]P{sublinhado(float64(m.X1), float64(m.Y1), float64(m.X2), float64(m.Y2), f)}
	case host.Tique:
		return [][]P{tique(float64(m.X1), float64(m.Y1), float64(TamanhoTique))}
	}
	return nil
}

// TamanhoTique é o lado do tique, em pixels.
const TamanhoTique = 26

// circulo é uma volta e um pouco mais, com o raio variando de leve: a ponta
// passa do começo, como quem fecha um círculo à caneta.
func circulo(cx, cy, r, f float64) []P {
	n := int(min(max(r*0.9, 28), 96))
	ini := -2.0 + math.Mod(f, 0.6) // começa perto do alto, à esquerda
	volta := 2*math.Pi + 0.5       // sobra de ~30 graus
	out := make([]P, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		a := ini + volta*t
		// espiral leve (fecha por fora) + ondulação
		rr := r * (0.965 + 0.07*t + 0.025*math.Sin(2*a+f))
		// um pouco mais largo que alto
		out = append(out, pt(cx+rr*1.04*math.Cos(a), cy+rr*0.97*math.Sin(a)))
	}
	return out
}

// seta é uma haste levemente arqueada e uma cabeça de dois riscos.
func seta(x1, y1, x2, y2, f float64) [][]P {
	dx, dy := x2-x1, y2-y1
	l := math.Hypot(dx, dy)
	if l < 1 {
		return nil
	}
	ux, uy := dx/l, dy/l
	nx, ny := -uy, ux
	arco := min(l*0.07, 22)
	if math.Sin(f) < 0 {
		arco = -arco
	}
	n := int(min(max(l/14, 8), 48))
	haste := make([]P, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		// arco de parábola: zero nas duas pontas, a ponta chega exata no alvo
		d := arco*4*t*(1-t) + 1.2*math.Sin(t*9+f)*(1-t)
		haste = append(haste, pt(x1+dx*t+nx*d, y1+dy*t+ny*d))
	}
	// a cabeça segue a direção em que a haste chega
	ang := math.Atan2(dy, dx) + math.Atan(-arco*4/l)
	c := min(max(l*0.22, 14), 34)
	ponta := []P{
		pt(x2-c*math.Cos(ang-0.50), y2-c*math.Sin(ang-0.50)),
		pt(x2, y2),
		pt(x2-c*0.92*math.Cos(ang+0.42), y2-c*0.92*math.Sin(ang+0.42)),
	}
	return [][]P{haste, ponta}
}

// sublinhado é um risco quase reto, com uma onda baixa.
func sublinhado(x1, y1, x2, y2, f float64) []P {
	dx, dy := x2-x1, y2-y1
	l := math.Hypot(dx, dy)
	if l < 1 {
		return nil
	}
	nx, ny := -dy/l, dx/l
	amp := min(l*0.012, 3)
	n := int(min(max(l/12, 6), 64))
	out := make([]P, 0, n+1)
	for i := 0; i <= n; i++ {
		t := float64(i) / float64(n)
		d := amp * math.Sin(t*2*math.Pi*1.3+f)
		out = append(out, pt(x1+dx*t+nx*d, y1+dy*t+ny*d))
	}
	return out
}

// tique é o "certo" de checklist com o centro em (x,y).
func tique(x, y, s float64) []P {
	return []P{
		pt(x-0.46*s, y+0.02*s),
		pt(x-0.30*s, y+0.20*s),
		pt(x-0.14*s, y+0.40*s),
		pt(x+0.10*s, y+0.05*s),
		pt(x+0.48*s, y-0.44*s),
	}
}

// larguraLegenda estima a largura da legenda em pixels (letra de ~9 px).
func larguraLegenda(t string) int { return 9*len([]rune(t)) + 14 }

// Legenda diz onde vai o texto da marca (canto superior esquerdo), ou ok=false
// se ela não tem texto. A legenda do tique vai à direita dele, como item de
// checklist; a das outras formas, acima.
func Legenda(m host.Marca) (x, y int, ok bool) {
	if m.Texto == "" {
		return 0, 0, false
	}
	switch m.Tipo {
	case host.Texto:
		return m.X1, m.Y1, true
	case host.Tique:
		return m.X1 + TamanhoTique/2 + 8, m.Y1 - 12, true
	case host.Circulo:
		r := max(m.X2, 6)
		return m.X1 - r + 4, m.Y1 - r - 32, true
	}
	return min(m.X1, m.X2) + 4, min(m.Y1, m.Y2) - 32, true
}

// Limites é o retângulo que envolve todos os desenhos (traços e legendas).
// Sem desenho, devolve um retângulo vazio.
func Limites(ms []host.Marca) Ret {
	var r Ret
	primeiro := true
	junta := func(x0, y0, x1, y1 int) {
		if primeiro {
			r, primeiro = Ret{x0, y0, x1, y1}, false
			return
		}
		r.X0, r.Y0, r.X1, r.Y1 = min(r.X0, x0), min(r.Y0, y0), max(r.X1, x1), max(r.Y1, y1)
	}
	for _, m := range ms {
		for _, l := range Linhas(m) {
			for _, p := range l {
				junta(p.X, p.Y, p.X+1, p.Y+1)
			}
		}
		if x, y, ok := Legenda(m); ok {
			junta(x, y, x+larguraLegenda(m.Texto), y+24)
		}
	}
	return r
}

// RaioX é o raio do botão redondo que dispensa os desenhos.
const RaioX = 13

// FolgaX é o quanto o mouse pode estar fora dos desenhos e o X ainda aparecer.
const FolgaX = 28

// Dispensar diz onde fica o centro do X que apaga os desenhos: no canto
// superior esquerdo deles, dentro da tela (w x h). ok=false sem desenhos.
func Dispensar(ms []host.Marca, w, h int) (x, y int, ok bool) {
	r := Limites(ms)
	if r.Vazio() {
		return 0, 0, false
	}
	x = min(max(r.X0-RaioX/2, RaioX+2), max(w-RaioX-2, RaioX+2))
	y = min(max(r.Y0-RaioX/2, RaioX+2), max(h-RaioX-2, RaioX+2))
	return x, y, true
}

// NoX diz se (px,py) está em cima do X (com 3 px de folga para o clique).
func NoX(ms []host.Marca, w, h, px, py int) bool {
	x, y, ok := Dispensar(ms, w, h)
	if !ok {
		return false
	}
	dx, dy := px-x, py-y
	return dx*dx+dy*dy <= (RaioX+3)*(RaioX+3)
}

// Perto diz se o mouse está sobre os desenhos ou junto deles: é quando o X
// aparece.
func Perto(ms []host.Marca, w, h, px, py int) bool {
	return Limites(ms).Contem(px, py, FolgaX) || NoX(ms, w, h, px, py)
}
