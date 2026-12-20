//go:build windows

package plataforma

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// TestPainelWindowsGUI exercita o painel clicável com cliques reais (SendInput)
// sobre a PRÓPRIA janela do painel. Só com BP_WIN_GUI=1 e usuário parado.
func TestPainelWindowsGUI(t *testing.T) {
	if os.Getenv("BP_WIN_GUI") != "1" {
		t.Skip("defina BP_WIN_GUI=1")
	}
	var sess uint32
	windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sess)
	if sess == 0 {
		t.Skip("sessão 0")
	}
	min := uint64(30)
	ult, err := phUltimaEntrada()
	if err != nil {
		t.Fatal(err)
	}
	tick, _, _ := procGetTickCount64.Call()
	if ocioso := (uint64(tick) - uint64(ult)) / 1000; ocioso < min {
		t.Skipf("usuário ativo (parado há %d s)", ocioso)
	}
	h, err := NovoHost()
	if err != nil {
		t.Fatal(err)
	}
	defer h.Fechar()
	hw := h.(*HostWindows)
	p := hw.ov.painel.Load()
	if p == nil {
		t.Fatal("painel não foi criado")
	}
	ctl := hw.Controles()

	centro := func(i int) (int, int) {
		rc, _, _ := p.Posicao()
		r := p.lay.btn[i]
		return int(rc.L) + int(r.L+r.R)/2, int(rc.T) + int(r.T+r.B)/2
	}
	esperarCtl := func() (host.Controle, bool) {
		select {
		case c := <-ctl:
			return c, true
		case <-time.After(2 * time.Second):
			return host.Controle{}, false
		}
	}
	clicarBtn := func(t *testing.T, i int) {
		t.Helper()
		x, y := centro(i)
		if topo := phJanelaEm(x, y); topo != p.hwnd.Load() {
			t.Skipf("o painel não está no topo em (%d,%d): topo=%#x", x, y, topo)
		}
		if err := h.Clicar(x, y, host.Esquerdo, 1); err != nil {
			t.Fatal(err)
		}
	}

	h.Barra(host.Ouvindo, "")
	time.Sleep(500 * time.Millisecond)
	rc, _, vis := p.Posicao()
	if !vis {
		t.Fatal("painel deveria estar visível em Ouvindo")
	}
	w, hh := h.Tamanho()
	t.Logf("painel em %v (tela %dx%d)", rc, w, hh)
	if rc.R-rc.L < 100 || rc.R-rc.L > 800 {
		t.Errorf("largura do painel estranha: %d", rc.R-rc.L)
	}
	if mid := int(rc.L+rc.R) / 2; abs(mid-w/2) > 60 && abs(mid-w/2) > w/4 {
		t.Logf("aviso: painel não está centralizado no topo (centro %d)", mid)
	}

	t.Run("captura-nao-inclui-painel", func(t *testing.T) {
		img, err := h.Capturar()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for y := int(rc.T) + 2; y < int(rc.B)-2; y++ {
			for x := int(rc.L) + 2; x < int(rc.R)-2; x++ {
				o := img.PixOffset(x, y)
				if img.Pix[o] == 0x23 && img.Pix[o+1] == 0x20 && img.Pix[o+2] == 0x1F { // fundo do painel (RGB 23 20 1F)
					n++
				}
			}
		}
		if n > 50 {
			t.Errorf("o painel apareceu na captura enviada ao modelo (%d px)", n)
		}
	})

	t.Run("mic", func(t *testing.T) {
		clicarBtn(t, phBtMic)
		c, ok := esperarCtl()
		if !ok || c.Tipo != host.Silenciar || !c.Ligado {
			t.Fatalf("controle = %+v ok=%v", c, ok)
		}
		clicarBtn(t, phBtMic)
		c, ok = esperarCtl()
		if !ok || c.Tipo != host.Silenciar || c.Ligado {
			t.Fatalf("controle = %+v ok=%v", c, ok)
		}
	})

	t.Run("stop-so-aparece-trabalhando", func(t *testing.T) {
		p.mu.Lock()
		tem := p.lay.tem[phBtParar]
		p.mu.Unlock()
		if tem {
			t.Error("Stop não deve aparecer em Ouvindo")
		}
		h.Barra(host.Agindo, "")
		time.Sleep(400 * time.Millisecond)
		if !p.lay.tem[phBtParar] {
			t.Fatal("Stop deve aparecer em Trabalhando")
		}
		clicarBtn(t, phBtParar)
		c, ok := esperarCtl()
		if !ok || c.Tipo != host.Parar {
			t.Fatalf("controle = %+v ok=%v", c, ok)
		}
		h.Barra(host.Ouvindo, "")
		time.Sleep(300 * time.Millisecond)
	})

	t.Run("digitar", func(t *testing.T) {
		clicarBtn(t, phBtTeclado)
		time.Sleep(400 * time.Millisecond)
		p.mu.Lock()
		aberto := p.entrada
		p.mu.Unlock()
		if !aberto {
			t.Fatal("campo de texto não abriu")
		}
		if !hw.ent.digitando.Load() {
			t.Error("observador de teclado deveria saber que o campo está aberto")
		}
		hwnd := p.hwnd.Load()
		for _, r := range "olá mundo" {
			procPostMessageW.Call(hwnd, phWmChar, uintptr(r), 0)
		}
		procPostMessageW.Call(hwnd, phWmChar, 13, 0)
		c, ok := esperarCtl()
		if !ok || c.Tipo != host.Digitado || c.Texto != "olá mundo" {
			t.Fatalf("controle = %+v ok=%v", c, ok)
		}
		time.Sleep(200 * time.Millisecond)
		if hw.ent.digitando.Load() {
			t.Error("campo fechou: observador deveria voltar ao normal")
		}
	})

	t.Run("minimizar-e-restaurar", func(t *testing.T) {
		clicarBtn(t, phBtMin)
		time.Sleep(400 * time.Millisecond)
		rc2, _, _ := p.Posicao()
		if rc2.R-rc2.L > 60 {
			t.Fatalf("minimizado deveria ser só o orbe (%d px)", rc2.R-rc2.L)
		}
		clicarBtn(t, phBtOrbe)
		time.Sleep(400 * time.Millisecond)
		rc3, _, _ := p.Posicao()
		if rc3.R-rc3.L < 100 {
			t.Fatalf("não restaurou (%d px)", rc3.R-rc3.L)
		}
	})

	t.Run("cursor-do-agente-desvia-do-painel", func(t *testing.T) {
		rc, anc0, _ := p.Posicao()
		x, y := int(rc.L+rc.R)/2, int(rc.T+rc.B)/2
		h.Cursor(x, y, true)
		time.Sleep(400 * time.Millisecond)
		rc2, anc1, _ := p.Posicao()
		if anc0 == anc1 || (int32(x) >= rc2.L && int32(x) < rc2.R && int32(y) >= rc2.T && int32(y) < rc2.B) {
			t.Errorf("painel não saiu de baixo do cursor do agente: %v → %v", rc, rc2)
		}
		h.Cursor(0, 0, false)
	})

	t.Run("arrastar-gruda-no-canto", func(t *testing.T) {
		rc, _, _ := p.Posicao()
		x, y := int(rc.L)+14, int(rc.T+rc.B)/2 // orbe (não é botão)
		if topo := phJanelaEm(x, y); topo != p.hwnd.Load() {
			t.Skipf("painel não está no topo (topo=%#x)", topo)
		}
		if err := h.Arrastar(x, y, w-60, hh-120); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		_, anc, _ := p.Posicao()
		if anc != phAncoraBaixoDir {
			t.Errorf("âncora = %d, queria canto inferior direito (%d)", anc, phAncoraBaixoDir)
		}
	})

	// O observador não pode ter tratado os cliques no painel como o usuário assumindo.
	loop := time.After(150 * time.Millisecond)
	for {
		select {
		case e := <-h.Eventos():
			if e.Tipo == host.BotaoDesceu {
				t.Errorf("clique no painel virou evento de usuário: %+v", e)
			}
			continue
		case <-loop:
		}
		break
	}
}
