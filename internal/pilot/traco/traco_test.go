package traco

import (
	"math"
	"reflect"
	"testing"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

func TestCirculoFechaEFicaNoRaio(t *testing.T) {
	m := host.Marca{Tipo: host.Circulo, X1: 500, Y1: 400, X2: 80}
	ls := Linhas(m)
	if len(ls) != 1 || len(ls[0]) < 28 {
		t.Fatalf("círculo: %d linhas", len(ls))
	}
	var angs float64
	ant := math.NaN()
	for _, p := range ls[0] {
		d := math.Hypot(float64(p.X-500), float64(p.Y-400))
		if d < 80*0.9 || d > 80*1.12 {
			t.Fatalf("ponto %v a %.1f px do centro: fora de 80 ± 12%%", p, d)
		}
		a := math.Atan2(float64(p.Y-400), float64(p.X-500))
		if !math.IsNaN(ant) {
			da := a - ant
			for da < -math.Pi {
				da += 2 * math.Pi
			}
			for da > math.Pi {
				da -= 2 * math.Pi
			}
			angs += da
		}
		ant = a
	}
	// dá a volta inteira e passa do começo (traço de caneta), sem dar duas voltas
	if angs < 2*math.Pi+0.2 || angs > 2*math.Pi+0.9 {
		t.Fatalf("o círculo devia dar uma volta e um pouco: %.2f rad", angs)
	}
	if !reflect.DeepEqual(ls, Linhas(m)) {
		t.Fatal("o mesmo círculo tem de sair sempre igual")
	}
	// o centro fica livre: nenhum ponto perto dele
	for _, p := range ls[0] {
		if math.Hypot(float64(p.X-500), float64(p.Y-400)) < 40 {
			t.Fatalf("ponto %v dentro do círculo", p)
		}
	}
}

func TestSetaChegaExataNoAlvo(t *testing.T) {
	for _, m := range []host.Marca{
		{Tipo: host.Seta, X1: 100, Y1: 100, X2: 400, Y2: 300},
		{Tipo: host.Seta, X1: 800, Y1: 600, X2: 300, Y2: 620},
		{Tipo: host.Seta, X1: 300, Y1: 500, X2: 300, Y2: 100},
	} {
		ls := Linhas(m)
		if len(ls) != 2 {
			t.Fatalf("seta = haste + cabeça: %d linhas", len(ls))
		}
		haste, ponta := ls[0], ls[1]
		if haste[0] != (P{m.X1, m.Y1}) || haste[len(haste)-1] != (P{m.X2, m.Y2}) {
			t.Errorf("a haste vai de %v a %v; queria de (%d,%d) a (%d,%d)", haste[0], haste[len(haste)-1], m.X1, m.Y1, m.X2, m.Y2)
		}
		if len(ponta) != 3 || ponta[1] != (P{m.X2, m.Y2}) {
			t.Errorf("a cabeça tem o bico no alvo: %v", ponta)
		}
		// os dois riscos da cabeça ficam atrás do bico, um de cada lado
		ux, uy := float64(m.X2-m.X1), float64(m.Y2-m.Y1)
		lado := func(p P) float64 { return ux*float64(p.Y-m.Y2) - uy*float64(p.X-m.X2) }
		atras := func(p P) float64 { return ux*float64(p.X-m.X2) + uy*float64(p.Y-m.Y2) }
		if lado(ponta[0])*lado(ponta[2]) >= 0 || atras(ponta[0]) >= 0 || atras(ponta[2]) >= 0 {
			t.Errorf("cabeça da seta torta: %v", ponta)
		}
		// a haste não foge da reta mais que o arco
		l := math.Hypot(ux, uy)
		for _, p := range haste {
			if d := math.Abs(lado(p)) / l; d > 25 {
				t.Errorf("haste a %.1f px da reta em %v", d, p)
			}
		}
	}
	if ls := Linhas(host.Marca{Tipo: host.Seta, X1: 5, Y1: 5, X2: 5, Y2: 5}); ls != nil {
		t.Errorf("seta sem comprimento não tem traço: %v", ls)
	}
}

func TestSublinhadoETique(t *testing.T) {
	ls := Linhas(host.Marca{Tipo: host.Sublinhado, X1: 200, Y1: 300, X2: 500, Y2: 300})
	if len(ls) != 1 {
		t.Fatalf("sublinhado: %d linhas", len(ls))
	}
	for i, p := range ls[0] {
		if p.Y < 296 || p.Y > 304 {
			t.Errorf("sublinhado sai da linha em %v", p)
		}
		if i > 0 && p.X <= ls[0][i-1].X {
			t.Errorf("sublinhado volta para trás em %v", p)
		}
	}
	if a, b := ls[0][0], ls[0][len(ls[0])-1]; a.X != 200 || b.X != 500 {
		t.Errorf("sublinhado de %v a %v", a, b)
	}
	tq := Linhas(host.Marca{Tipo: host.Tique, X1: 100, Y1: 100})
	if len(tq) != 1 || len(tq[0]) < 3 {
		t.Fatalf("tique: %v", tq)
	}
	p := tq[0]
	baixo := p[0]
	for _, q := range p {
		if q.Y > baixo.Y {
			baixo = q
		}
	}
	// desce até o vértice e sobe mais alto e mais longe do que começou
	if !(p[0].Y < baixo.Y && p[len(p)-1].Y < p[0].Y && p[len(p)-1].X > baixo.X && p[0].X < baixo.X) {
		t.Errorf("isto não é um tique: %v", p)
	}
	if Linhas(host.Marca{Tipo: host.Texto, X1: 1, Y1: 1, Texto: "oi"}) != nil {
		t.Error("legenda não tem traço")
	}
}

func TestLimitesEDispensar(t *testing.T) {
	if !Limites(nil).Vazio() {
		t.Fatal("sem desenho o limite é vazio")
	}
	if _, _, ok := Dispensar(nil, 1920, 1080); ok {
		t.Fatal("sem desenho não há X")
	}
	if Perto(nil, 1920, 1080, 10, 10) {
		t.Fatal("sem desenho o mouse nunca está perto")
	}
	ms := []host.Marca{
		{Tipo: host.Circulo, X1: 600, Y1: 400, X2: 50},
		{Tipo: host.Seta, X1: 900, Y1: 700, X2: 700, Y2: 450},
		{Tipo: host.Tique, X1: 300, Y1: 800, Texto: "Abrir o menu"},
	}
	r := Limites(ms)
	if r.X0 > 290 || r.Y0 > 352 || r.X1 < 900 || r.Y1 < 800 {
		t.Fatalf("limites pequenos demais: %+v", r)
	}
	if r.X0 < 250 || r.Y0 < 320 || r.X1 > 960 || r.Y1 > 840 {
		t.Fatalf("limites grandes demais: %+v", r)
	}
	x, y, ok := Dispensar(ms, 1920, 1080)
	if !ok || math.Abs(float64(x-r.X0)) > RaioX || math.Abs(float64(y-r.Y0)) > RaioX {
		t.Fatalf("o X fica no canto superior esquerdo dos desenhos: (%d,%d) limites %+v", x, y, r)
	}
	if !NoX(ms, 1920, 1080, x, y) || !NoX(ms, 1920, 1080, x+RaioX, y) || NoX(ms, 1920, 1080, x+RaioX+8, y) {
		t.Fatal("NoX devia valer só em cima do botão")
	}
	if !Perto(ms, 1920, 1080, 600, 400) || !Perto(ms, 1920, 1080, x, y) || Perto(ms, 1920, 1080, 1500, 100) {
		t.Fatal("Perto devia valer sobre os desenhos e o X, não longe deles")
	}
	// desenho colado no canto da tela: o X não sai da tela
	x, y, ok = Dispensar([]host.Marca{{Tipo: host.Circulo, X1: 5, Y1: 5, X2: 40}}, 1920, 1080)
	if !ok || x < RaioX || y < RaioX {
		t.Fatalf("o X saiu da tela: (%d,%d)", x, y)
	}
	x, y, _ = Dispensar([]host.Marca{{Tipo: host.Texto, X1: 1915, Y1: 1078, Texto: "x"}}, 1920, 1080)
	if x > 1920-RaioX || y > 1080-RaioX {
		t.Fatalf("o X saiu da tela: (%d,%d)", x, y)
	}
}
