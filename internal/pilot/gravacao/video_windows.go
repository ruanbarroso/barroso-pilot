//go:build windows

package gravacao

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// ocultar impede o ffmpeg de abrir uma janela de console.
func ocultar(cmd *exec.Cmd) {
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}
