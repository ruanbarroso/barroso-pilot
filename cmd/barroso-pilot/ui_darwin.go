//go:build darwin

package main

import (
	"os"
	"os/exec"
	"runtime"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"golang.org/x/sys/unix"

	"github.com/ruanbarroso/barroso-pilot/internal/plataforma"
)

// O AppKit só aceita a run loop e as janelas na thread principal; main()
// roda nela enquanto esta trava estiver ativa.
func init() { runtime.LockOSThread() }

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}

func mostrarMensagem(titulo, mensagem string) {
	// No Terminal (ex.: --install) o erro já saiu no stderr; um alerta modal
	// só deixaria o comando parado esperando um clique.
	if _, err := unix.IoctlGetTermios(int(os.Stderr.Fd()), unix.TIOCGETA); err == nil {
		return
	}
	// O AppKit aborta o processo (NSInternalInconsistencyException) se um
	// NSAlert for criado fora da thread principal, e o Pilot roda a sessão em
	// outra goroutine. Ali o alerta sai por osascript, que não toca o AppKit
	// deste processo; argumentos vão por argv, sem interpolar texto no script.
	if !plataforma.ThreadPrincipal() {
		_ = exec.Command("/usr/bin/osascript",
			"-e", "on run argv",
			"-e", "display alert (item 1 of argv) message (item 2 of argv)",
			"-e", "end run",
			titulo, mensagem).Run()
		return
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return
	}
	app := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	app.Send(objc.RegisterName("activateIgnoringOtherApps:"), true)
	alert := objc.ID(objc.GetClass("NSAlert")).Send(objc.RegisterName("new"))
	alert.Send(objc.RegisterName("setMessageText:"), nsString(titulo))
	alert.Send(objc.RegisterName("setInformativeText:"), nsString(mensagem))
	alert.Send(objc.RegisterName("runModal"))
	alert.Send(objc.RegisterName("release"))
}
