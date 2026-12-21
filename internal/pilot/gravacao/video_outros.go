//go:build !windows

package gravacao

import "os/exec"

func ocultar(*exec.Cmd) {}
