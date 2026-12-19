//go:build linux

package plataforma

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// Roda só com um X de teste: PILOT_X11_TEST=1 DISPLAY=:99 go test ...
func TestHostLinuxXvfb(t *testing.T) {
	if os.Getenv("PILOT_X11_TEST") == "" || os.Getenv("DISPLAY") == "" {
		t.Skip("sem X de teste")
	}
	h, err := NovoHost()
	if err != nil {
		t.Fatal(err)
	}
	defer h.Fechar()
	w, hh := h.Tamanho()
	t.Logf("tela %dx%d", w, hh)

	img, err := h.Capturar()
	if err != nil || img.Bounds().Dx() != w {
		t.Fatal("captura", err)
	}

	// mouse
	if err := h.Mover(321, 222); err != nil {
		t.Fatal(err)
	}
	x, y, _ := h.Ponteiro()
	if x != 321 || y != 222 {
		t.Fatalf("ponteiro %d,%d", x, y)
	}

	// overlay: cursor + círculo + barra aparecem na captura
	antes, _ := h.Capturar()
	h.Cursor(600, 400, true)
	h.Marcar(host.Marca{Tipo: host.Circulo, X1: 600, Y1: 400, X2: 80})
	h.Marcar(host.Marca{Tipo: host.Texto, X1: 700, Y1: 300, Texto: "é aqui"})
	h.Barra(host.Agindo, "clicar em Enviar")
	time.Sleep(600 * time.Millisecond)
	depois, _ := h.Capturar()
	dif := 0
	for i := range antes.Pix {
		if antes.Pix[i] != depois.Pix[i] {
			dif++
		}
	}
	if dif < 2000 {
		t.Fatalf("overlay não apareceu na captura (%d bytes diferentes)", dif)
	}
	if err := exec.Command("sh", "-c", "import -window root /tmp/pilot-overlay.png").Run(); err != nil {
		t.Log("import:", err)
	}
	h.Limpar()
	h.Cursor(0, 0, false)
	h.Barra(host.Ocioso, "")
	time.Sleep(400 * time.Millisecond)
	fim, _ := h.Capturar()
	dif = 0
	for i := range antes.Pix {
		if antes.Pix[i] != fim.Pix[i] {
			dif++
		}
	}
	if dif > 200 {
		t.Fatalf("overlay não sumiu (%d)", dif)
	}
}
