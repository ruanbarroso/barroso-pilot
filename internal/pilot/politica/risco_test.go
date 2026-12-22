package politica

import (
	"strings"
	"testing"
)

func TestLerRisco(t *testing.T) {
	casos := []struct {
		in     string
		nivel  NivelRisco
		motivo string
		ok     bool
	}{
		{`{"nivel":"alto","motivo":"envia e-mail"}`, RiscoAlto, "envia e-mail", true},
		{"```json\n{\"nivel\":\"Baixo\",\"motivo\":\"busca\"}\n```", RiscoBaixo, "busca", true},
		{`texto antes {"nivel":"high","motivo":"paga"} depois`, RiscoAlto, "paga", true},
		{`{"nivel":"talvez"}`, RiscoBaixo, "", false},
		{`sem json`, RiscoBaixo, "", false},
		{`{quebrado`, RiscoBaixo, "", false},
		{``, RiscoBaixo, "", false},
	}
	for _, c := range casos {
		n, m, ok := LerRisco(c.in)
		if n != c.nivel || m != c.motivo || ok != c.ok {
			t.Errorf("LerRisco(%q) = %v %q %v; quer %v %q %v", c.in, n, m, ok, c.nivel, c.motivo, c.ok)
		}
	}
}

func TestPedidoRiscoCortaTextoLongo(t *testing.T) {
	p := PedidoRisco(strings.Repeat("a", 1000), "Mail")
	if len([]rune(p)) > 600 {
		t.Fatalf("pedido grande demais: %d", len([]rune(p)))
	}
	if !strings.Contains(p, "Mail") {
		t.Fatal("falta o app")
	}
	if strings.Contains(PedidoRisco("x", ""), "App em primeiro plano") {
		t.Fatal("sem app não deve citar app")
	}
}
