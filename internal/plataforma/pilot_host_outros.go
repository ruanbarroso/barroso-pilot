//go:build !linux && !windows && !darwin

package plataforma

import (
	"errors"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// NovoHost: o controle do computador pelo Pilot ainda não existe neste SO.
func NovoHost() (host.Host, error) {
	return nil, errors.New("o Pilot ainda não controla o computador neste sistema (só Linux/X11 por enquanto)")
}
