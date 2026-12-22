package politica

import "strings"

// Apps é o filtro de em qual aplicativo o Pilot pode agir. Cada entrada casa,
// sem diferenciar maiúsculas, com o id do pacote (macOS: com.apple.Safari), o
// nome do app (Safari) ou o nome do executável (Windows: chrome.exe, com ou
// sem ".exe"). Negados vale sempre; com Permitidos preenchida, só os dela
// valem. Filtro vazio permite tudo.
type Apps struct {
	Permitidos []string
	Negados    []string
}

// Vazio diz se o filtro não restringe nada.
func (f Apps) Vazio() bool { return len(f.Permitidos) == 0 && len(f.Negados) == 0 }

func normalizarApp(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSuffix(s, ".exe")
}

func casaApp(lista []string, ids ...string) bool {
	for _, e := range lista {
		e = normalizarApp(e)
		if e == "" {
			continue
		}
		for _, id := range ids {
			if id != "" && normalizarApp(id) == e {
				return true
			}
		}
	}
	return false
}

// Avaliar decide se o Pilot pode agir no app em primeiro plano. bundle e nome
// podem vir vazios; se nenhum dos dois é conhecido, o filtro não consegue
// decidir e a ação passa (ok=true) a menos que haja lista de permitidos, caso
// em que recusa: quem restringe a uma lista espera que o app seja conhecido.
func (f Apps) Avaliar(bundle, nome string) (ok bool, motivo string) {
	if f.Vazio() {
		return true, ""
	}
	rotulo := bundle
	if rotulo == "" {
		rotulo = nome
	}
	if casaApp(f.Negados, bundle, nome) {
		return false, "o app em primeiro plano (" + rotulo + ") está na lista de apps negados"
	}
	if len(f.Permitidos) > 0 {
		if bundle == "" && nome == "" {
			return false, "não consegui identificar o app em primeiro plano e só há apps permitidos configurados"
		}
		if !casaApp(f.Permitidos, bundle, nome) {
			return false, "o app em primeiro plano (" + rotulo + ") não está na lista de apps permitidos"
		}
	}
	return true, ""
}

// AcaoMutante diz se o verbo do agente (click, type, ...) muda algo no
// computador e portanto passa pelo filtro de apps. Mover o ponteiro, esperar e
// abrir um app (que é como se chega a outro app permitido) ficam livres.
func AcaoMutante(verbo string) bool {
	switch verbo {
	case "click", "double", "rightclick", "drag", "scroll", "type", "press":
		return true
	}
	return false
}
