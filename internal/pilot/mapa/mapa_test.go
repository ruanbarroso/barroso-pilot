package mapa

import "testing"

func TestParse(t *testing.T) {
	txt := "```json\n[{\"box_2d\":[332,273,395,357],\"label\":\"Salvar\"},\n" +
		`{"box_2d":[100,40,180,300],"label":"Pendente > 2 > Texto com } e \"aspas\""},` +
		`{"box_2d":[1,2,3],"label":"caixa incompleta"},` +
		`{"box_2d":[500,600,400,300],"label":"invertida"},` +
		`{"box_2d":[10,10,20,2000],"label":"fora da grade"},` +
		`{"box_2d":[700,10,7`
	es, err := Parse(txt)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 3 {
		t.Fatalf("esperava 3 elementos, veio %d: %+v", len(es), es)
	}
	if e := es[0]; e.Rotulo != "Salvar" || e.X0 != 273 || e.Y0 != 332 || e.X1 != 357 || e.Y1 != 395 {
		t.Errorf("primeiro elemento errado: %+v", e)
	}
	if x, y := es[0].Centro(); x != 315 || y != 363.5 {
		t.Errorf("centro errado: %v %v", x, y)
	}
	if e := es[1]; e.Rotulo != `Texto com } e "aspas"` || e.Grupo != "Pendente" || e.Ordem != 2 {
		t.Errorf("segundo elemento errado: %+v", e)
	}
	// Caixa invertida é normalizada, não descartada.
	if e := es[2]; e.X0 != 300 || e.X1 != 600 || e.Y0 != 400 || e.Y1 != 500 {
		t.Errorf("caixa invertida não foi normalizada: %+v", e)
	}
	if !es[0].Contem(270, 330, 4) || es[0].Contem(260, 330, 4) {
		t.Error("Contem com folga errado")
	}
	if _, err := Parse("não sei"); err == nil {
		t.Error("resposta sem lista deveria dar erro")
	}
}

// O flash-lite abre um item dentro de outro que nunca fecha; os itens
// seguintes não podem se perder.
func TestParseItemAninhado(t *testing.T) {
	txt := `[{"box_2d":[11, 11, 52, 60], "label": "Inbox"}, {"box_2d": [{"box_2d": [97, 31, 168, 641], "label": "list > 1 > Pedido #4100"}, ` +
		`{"box_2d": [{"box_2d": [181, 31, 251, 641], "label": "list > 2 > Pedido #4107 {urgente}"}, {"box_2d": [832, 546, 898, 665], "label": "Salvar"}]`
	es, err := Parse(txt)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 4 {
		t.Fatalf("esperava 4 elementos, veio %d: %+v", len(es), es)
	}
	if e := es[1]; e.Rotulo != "Pedido #4100" || e.Grupo != "list" || e.Ordem != 1 || e.Y0 != 97 || e.X1 != 641 {
		t.Errorf("item aninhado errado: %+v", e)
	}
	if e := es[2]; e.Rotulo != "Pedido #4107 {urgente}" || e.Ordem != 2 {
		t.Errorf("chave dentro do texto quebrou o item: %+v", e)
	}
	if es[3].Rotulo != "Salvar" {
		t.Errorf("item depois dos aninhados se perdeu: %+v", es[3])
	}
}

func TestCasar(t *testing.T) {
	es := []Elemento{
		{Rotulo: "Salvar"},      // 0
		{Rotulo: "Cancelar"},    // 1
		{Rotulo: "Salvar como"}, // 2
		{Rotulo: "Tickets"},     // 3
		{Rotulo: "E-mail"},      // 4
		{Rotulo: "Não"},         // 5
		{Rotulo: "Pedido #10", Grupo: "Pendente", Ordem: 1}, // 6
		{Rotulo: "Pedido #11", Grupo: "Pendente", Ordem: 2}, // 7
		{Rotulo: "Pedido #12", Grupo: "Pendente", Ordem: 3}, // 8
		{Rotulo: "Pedido #20", Grupo: "Em análise", Ordem: 1},
		{Rotulo: "Observações"}, // 10
		{Rotulo: "Observações"}, // 11: rótulo repetido
	}
	casos := []struct {
		fala string
		quer int // -1 = não casa
	}{
		{"Clica no botão Salvar.", 0},
		{"Clica no botão", -1},
		{"Eu queria que você, por favor,", -1},
		{"clica no botão cancelar. Não, o outro, o salvar", 0},
		{"clica em salvar como", 2},
		{"salvar, quer dizer, cancelar", 1},
		{"Clica na aba TICKETS, depois", 3},
		{"vai no campo de e-mail", 4},
		{"não", -1}, // rótulo feito só de palavra vazia não casa
		{"abre o segundo ticket da coluna pendente", 7},
		{"abre o último da coluna Pendente", 8},
		{"abre o primeiro da coluna em análise", 9},
		{"a coluna pendente", -1},         // grupo sem ordinal não é alvo
		{"clica em observações", -1},      // dois elementos iguais: não chuta
		{"salvaram tudo", -1},             // só palavra inteira
		{"clica no pedido 11", 7},         // rótulo de item
		{"pedido 11 não, o pedido 12", 8}, // correção entre itens
	}
	for _, c := range casos {
		a, ok := Casar(c.fala, es)
		got := -1
		if ok {
			got = a.Indice
		}
		if got != c.quer {
			t.Errorf("Casar(%q) = %d, queria %d", c.fala, got, c.quer)
		}
	}
	// Fim cresce quando um alvo novo é dito depois.
	a1, _ := Casar("clica em cancelar", es)
	a2, _ := Casar("clica em cancelar e depois em salvar", es)
	if a2.Fim <= a1.Fim || a2.Indice != 0 {
		t.Errorf("Fim não avançou: %+v depois %+v", a1, a2)
	}
}

func TestSeguirFicaNoPrimeiroPasso(t *testing.T) {
	es := []Elemento{
		{Rotulo: "Salvar"}, {Rotulo: "Cancelar"}, {Rotulo: "Salvar como"}, {Rotulo: "Editar"}, {Rotulo: "Excluir"},
		{Rotulo: "Pedido #11", Grupo: "Pendente", Ordem: 1}, {Rotulo: "Pedido #12", Grupo: "Pendente", Ordem: 2},
	}
	casos := []struct {
		fala string
		quer int
	}{
		{"Clica no botão Editar e depois no botão Excluir.", 3},
		{"Clica no botão Cancelar. Não, o outro, o Salvar.", 0},
		{"salvar, quer dizer, cancelar", 1},
		{"clica em salvar como", 2},
		{"clica em salvar como e depois em cancelar", 2},
		{"abre o segundo ticket da coluna pendente e depois clica em salvar", 6},
		{"clica em editar, na verdade em excluir, e depois salvar", 4},
		{"Clica no botão", -1},
	}
	for _, c := range casos {
		a, ok := Seguir(c.fala, es)
		got := -1
		if ok {
			got = a.Indice
		}
		if got != c.quer {
			t.Errorf("Seguir(%q) = %d, queria %d", c.fala, got, c.quer)
		}
	}
}

func TestEm(t *testing.T) {
	es := []Elemento{
		{Rotulo: "coluna", X0: 0, Y0: 0, X1: 500, Y1: 1000},
		{Rotulo: "cartão", X0: 20, Y0: 100, X1: 480, Y1: 200},
	}
	if i, ok := Em(es, 100, 150, 0); !ok || i != 1 {
		t.Errorf("queria o cartão (menor caixa), veio %d %v", i, ok)
	}
	if i, ok := Em(es, 100, 500, 0); !ok || i != 0 {
		t.Errorf("queria a coluna, veio %d %v", i, ok)
	}
	if _, ok := Em(es, 900, 500, 0); ok {
		t.Error("ponto fora não deveria casar")
	}
}

func TestDescreveExigeADescricaoInteira(t *testing.T) {
	es := []Elemento{
		{Rotulo: "Salvar", X0: 0, Y0: 0, X1: 10, Y1: 10},
		{Rotulo: "Cancelar", X0: 20, Y0: 0, X1: 30, Y1: 10},
		{Rotulo: "zydon #1", Grupo: "Pendente", Ordem: 1},
		{Rotulo: "zydon #2", Grupo: "Pendente", Ordem: 2},
	}
	casos := []struct {
		desc string
		quer int
	}{
		{"botão Salvar", 0},
		{"o botão Cancelar", 1},
		{"segundo ticket da coluna Pendente", 3},
		{"campo ao lado do botão Salvar", -1},
		{"ícone de engrenagem", -1},
		{"Salvar como rascunho", -1},
	}
	for _, c := range casos {
		i, ok := Descreve(c.desc, es)
		if !ok {
			i = -1
		}
		if i != c.quer {
			t.Errorf("Descreve(%q) = %d, quer %d", c.desc, i, c.quer)
		}
	}
}

func TestChaveReconheceOMesmoAlvoComOutrasPalavras(t *testing.T) {
	iguais := [][2]string{
		{"o 2º ticket da coluna Pendente", "segundo card da coluna Pendente"},
		{"botão Salvar", "o botão Salvar"},
		{"campo Nome", "o campo de entrada Nome"},
		{"a aba Tickets", "aba Tickets"},
	}
	for _, p := range iguais {
		if a, b := Chave(p[0]), Chave(p[1]); a != b || a == "" {
			t.Errorf("%q e %q deviam ter a mesma chave: %q != %q", p[0], p[1], a, b)
		}
	}
	diferentes := [][2]string{
		{"segundo ticket da coluna Pendente", "terceiro ticket da coluna Pendente"},
		{"segundo ticket da coluna Pendente", "segundo ticket da coluna Aberto"},
		{"botão Salvar", "botão Salvar como"},
		{"o Salvar", "o outro Salvar"},
		{"ticket 2", "segundo ticket"},
	}
	for _, p := range diferentes {
		if a, b := Chave(p[0]), Chave(p[1]); a == b {
			t.Errorf("%q e %q não são o mesmo alvo, mas a chave é %q nos dois", p[0], p[1], a)
		}
	}
	// Descrição só com palavras de tipo não vira chave vazia.
	if Chave("o botão") == "" || Chave("o botão") == Chave("o campo") {
		t.Errorf("descrição só de tipo: %q e %q", Chave("o botão"), Chave("o campo"))
	}
}

func TestMesmoAlvo(t *testing.T) {
	casos := []struct {
		procurado, pedido string
		quer              bool
	}{
		{"segundo card da coluna Pendente", "o 2º ticket da coluna Pendente", true},
		{"campo nome dentro do ticket", "campo Nome", true},
		{"botão Salvar no rodapé do formulário", "botão Salvar", true},
		{"botão Salvar", "botão Salvar como", false},
		{"botão Salvar como", "botão Salvar", false},
		{"o outro botão Salvar", "botão Salvar", false},
		{"segundo ticket da coluna Pendente", "ticket da coluna Pendente", false},
		{"segundo ticket da coluna Pendente", "terceiro ticket da coluna Pendente", false},
		{"botão Salvar", "botão Cancelar", false},
		{"", "botão Salvar", false},
	}
	for _, c := range casos {
		if got := MesmoAlvo(c.procurado, c.pedido); got != c.quer {
			t.Errorf("MesmoAlvo(%q, %q) = %v, queria %v", c.procurado, c.pedido, got, c.quer)
		}
	}
}
