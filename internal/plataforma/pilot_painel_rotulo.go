package plataforma

import (
	"strings"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// phTrabalhando diz se o estado é o Pilot fazendo algo (e não esperando).
func phTrabalhando(e host.Estado) bool {
	return e == host.Pensando || e == host.Verificando || e == host.Agindo || e == host.Confirmar
}

// phRotuloEstado é o texto da pílula sem título de tarefa: o texto do agente,
// se houver, ou o nome do estado.
func phRotuloEstado(e host.Estado, t string) string {
	if t = strings.TrimSpace(t); t != "" {
		return t
	}
	switch e {
	case host.Ouvindo:
		return "Ouvindo"
	case host.Pensando, host.Verificando, host.Agindo:
		return "Trabalhando"
	case host.Pausado:
		return "Pausado"
	case host.Confirmar:
		return "Confirmar?"
	case host.Erro:
		return "Erro"
	}
	return "Barroso Pilot"
}

// phRotulo é o texto da pílula. Com título de tarefa, é "Ouvindo · título"
// enquanto o Pilot espera e "Trabalhando · título" enquanto ele age, como no
// Skydive ("Listening"/"Working" + título): o detalhe de cada passo não entra.
// Pausa, confirmação e erro mostram o próprio aviso.
func phRotulo(e host.Estado, t, titulo string) string {
	titulo = strings.TrimSpace(titulo)
	if titulo == "" {
		return phRotuloEstado(e, t)
	}
	switch e {
	case host.Ouvindo:
		return "Ouvindo · " + titulo
	case host.Pensando, host.Verificando, host.Agindo:
		return "Trabalhando · " + titulo
	}
	return phRotuloEstado(e, t)
}
