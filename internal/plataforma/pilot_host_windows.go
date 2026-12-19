//go:build windows

package plataforma

import (
	"errors"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// NovoHost: em construção neste SO.
func NovoHost() (host.Host, error) {
	return nil, errors.New("o Pilot ainda não controla o computador neste sistema")
}
