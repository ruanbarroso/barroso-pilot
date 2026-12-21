package mapa

import "testing"

func elementosTeste() []Elemento {
	return []Elemento{
		{Rotulo: "Salvar"}, {Rotulo: "Cancelar"}, {Rotulo: "Excluir"}, {Rotulo: "Editar"},
		{Rotulo: "Salvar como"}, {Rotulo: "Tickets"}, {Rotulo: "Nome"},
		{Rotulo: "zydon #1", Grupo: "Pendente", Ordem: 1},
		{Rotulo: "zydon #2", Grupo: "Pendente", Ordem: 2},
	}
}

func TestCliqueClaro(t *testing.T) {
	es := elementosTeste()
	casos := []struct {
		fala    string
		de      int
		herdada bool
		rotulo  string // "" = não acha alvo
		quer    bool
	}{
		{"Clica no botão Salvar", 0, false, "Salvar", true},
		{"clica na aba Tickets, depois abre", 0, false, "Tickets", true},
		{"por favor abre o segundo ticket da coluna Pendente", 0, false, "zydon #2", true},
		{"Clica no botão Cancelar. Não, o outro, o Salvar", 0, false, "Salvar", true},
		// Sem verbo de clique não há pedido.
		{"o botão Salvar", 0, false, "Salvar", false},
		{"onde fica o botão Salvar", 0, false, "Salvar", false},
		{"me mostra o botão Salvar", 0, false, "Salvar", false},
		{"digita no campo Nome", 0, false, "Nome", false},
		// Negado, condicional ou fora de ordem.
		{"não clica no Salvar", 0, false, "Salvar", false},
		{"antes de clicar em Salvar", 0, false, "Salvar", false},
		{"se der erro clica em Salvar", 0, false, "Salvar", false},
		{"você pode clicar em Salvar", 0, false, "Salvar", false},
		// Palavra a mais entre o verbo e o alvo: quem decide é o modelo.
		{"clica no campo ao lado do Salvar", 0, false, "Salvar", false},
		{"clica no segundo botão Salvar", 0, false, "Salvar", false},
		{"clica com o botão direito no Salvar", 0, false, "Salvar", false},
		// Continuação: o passo anterior (4 palavras) já foi clicado.
		{"clica na aba Tickets e por fim no botão Salvar", 4, false, "Salvar", true},
		{"clica na aba Tickets depois digita no campo Nome", 4, false, "Nome", false},
		{"clica na aba Tickets depois clica no campo Nome", 4, false, "Nome", true},
		// Passo do meio ainda não feito (o alvo dele não está nesta tela): não pula.
		{"clica na aba Tickets depois abre o segundo card da lista clica no campo Nome", 4, false, "Nome", false},
		{"clica na aba Tickets depois no segundo card e por fim no botão Salvar", 4, false, "Salvar", false},
		// Fala nova que continua um pedido de clique de poucos segundos atrás.
		{"Não, o outro, o Salvar", 0, true, "Salvar", true},
		{"Não, o outro, o Salvar", 0, false, "Salvar", false},
		{"e depois o Editar", 0, true, "Editar", true},
		{"o Editar é bonito", 0, true, "Editar", false},
	}
	for _, c := range casos {
		ac, ok := SeguirDe(c.fala, c.de, es)
		if !ok {
			t.Errorf("%q: não achou alvo", c.fala)
			continue
		}
		if es[ac.Indice].Rotulo != c.rotulo {
			t.Errorf("%q: alvo %q, queria %q", c.fala, es[ac.Indice].Rotulo, c.rotulo)
			continue
		}
		if got := CliqueClaro(c.fala, c.de, ac, es[ac.Indice], c.herdada); got != c.quer {
			t.Errorf("%q (de=%d, herdada=%v): CliqueClaro=%v, queria %v", c.fala, c.de, c.herdada, got, c.quer)
		}
	}
}

func TestSeguirDeIgnoraOQueJaFoiTratado(t *testing.T) {
	es := elementosTeste()
	fala := "clica na aba Tickets depois abre o segundo ticket da coluna Pendente"
	ac, ok := SeguirDe(fala, 0, es)
	if !ok || es[ac.Indice].Rotulo != "Tickets" || ac.Fim != 4 {
		t.Fatalf("primeiro passo: %+v ok=%v", ac, ok)
	}
	ac, ok = SeguirDe(fala, ac.Fim, es)
	if !ok || es[ac.Indice].Rotulo != "zydon #2" || ac.Fim != 12 {
		t.Fatalf("segundo passo: %+v ok=%v", ac, ok)
	}
	if _, ok = SeguirDe(fala, ac.Fim, es); ok {
		t.Fatal("depois do último alvo não há mais nada")
	}
}

func TestSeguraEArriscadoEPodeCrescer(t *testing.T) {
	es := elementosTeste()
	if !Segura("clica no Cancelar não", 3) || !Segura("clica no Salvar duas vezes", 3) {
		t.Error("correção ou clique duplo logo depois do alvo devem segurar")
	}
	if Segura("clica no Salvar e depois no Editar", 3) || Segura("clica no Salvar", 3) {
		t.Error("o passo seguinte não segura o clique")
	}
	if !Segura("clica no Salvar do segundo ticket", 3) || !Segura("clica em Tickets na barra de cima", 3) {
		t.Error("complemento logo depois do alvo ainda está dizendo qual é o alvo")
	}
	if Segura("clica no campo Nome e por fim no botão Salvar", 4) {
		t.Error("o complemento só conta na primeira palavra depois do alvo")
	}
	if !Arriscado("Excluir conta") || !Arriscado("Enviar") || Arriscado("Salvar") || Arriscado("Tickets") {
		t.Error("Arriscado errou")
	}
	if !PodeCrescer("clica em Salvar", 3, es, 0) {
		t.Error("Salvar pode virar Salvar como")
	}
	if PodeCrescer("clica em Salvar e", 3, es, 0) || PodeCrescer("clica em Editar", 3, es, 3) {
		t.Error("não há rótulo mais longo que a fala ainda possa completar")
	}
}
