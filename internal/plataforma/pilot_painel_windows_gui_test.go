//go:build windows

package plataforma

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"testing"
	"time"
	"unsafe"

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
	if v := os.Getenv("BP_WIN_IDLE_S"); v != "" {
		fmt.Sscanf(v, "%d", &min)
	}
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

	t.Run("titulo-na-pilula", func(t *testing.T) {
		larg := func() int32 { rc, _, _ := p.Posicao(); return rc.R - rc.L }
		sem := larg()
		hw.Titulo("Abrir ticket pendente")
		time.Sleep(400 * time.Millisecond)
		if com := larg(); com <= sem {
			t.Errorf("a pílula devia crescer com o título: %d -> %d px", sem, com)
		}
		hw.Titulo("")
		time.Sleep(400 * time.Millisecond)
		if d := larg(); d != sem {
			t.Errorf("sem título a pílula devia voltar a %d px: %d", sem, d)
		}
	})

	t.Run("velocidade", func(t *testing.T) {
		if p.lay.tem[phBtRitmo] {
			t.Error("o botão de velocidade só aparece depois de Ritmo")
		}
		hw.Ritmo(2, "Equilibrado")
		time.Sleep(400 * time.Millisecond)
		if !p.lay.tem[phBtRitmo] {
			t.Fatal("o botão de velocidade devia aparecer")
		}
		clicarBtn(t, phBtRitmo)
		c, ok := esperarCtl()
		if !ok || c.Tipo != host.Velocidade {
			t.Fatalf("controle = %+v ok=%v", c, ok)
		}
	})

	t.Run("onda-encerra-a-voz", func(t *testing.T) {
		if !p.lay.tem[phBtOnda] {
			t.Fatal("o botão de onda sonora devia estar no painel")
		}
		clicarBtn(t, phBtOnda)
		c, ok := esperarCtl()
		if !ok || c.Tipo != host.Encerrar {
			t.Fatalf("controle = %+v ok=%v", c, ok)
		}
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
		if err := h.Arrastar(x, y, 60, 120); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		_, anc, _ := p.Posicao()
		if anc != phAncoraTopoEsq {
			t.Errorf("âncora = %d, queria canto superior esquerdo (%d)", anc, phAncoraTopoEsq)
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

var procGetDIBitsT = gdi32.NewProc("GetDIBits")

// TestPainelVisual grava em BP_PAINEL_PNG o bitmap do próprio painel (conteúdo
// sintético, nunca a tela do usuário) em alguns estados, para inspeção visual.
func TestPainelVisual(t *testing.T) {
	dir := os.Getenv("BP_PAINEL_PNG")
	if os.Getenv("BP_WIN_GUI") != "1" || dir == "" {
		t.Skip("defina BP_WIN_GUI=1 e BP_PAINEL_PNG=<pasta>")
	}
	h, err := NovoHost()
	if err != nil {
		t.Fatal(err)
	}
	defer h.Fechar()
	hw := h.(*HostWindows)
	p := hw.ov.painel.Load()
	if p == nil {
		t.Fatal("sem painel")
	}
	salvar := func(nome string) {
		time.Sleep(500 * time.Millisecond)
		l := p.lay
		type bih struct {
			Size            uint32
			W, H            int32
			Planes, Bits    uint16
			Comp, SizeImg   uint32
			XPels, YPels    int32
			ClrUsed, ClrImp uint32
		}
		hd := bih{Size: 40, W: int32(l.w), H: -int32(l.h), Planes: 1, Bits: 32}
		pix := make([]byte, l.w*l.h*4)
		procGetDIBitsT.Call(p.dc, p.bmp, 0, uintptr(l.h), uintptr(unsafe.Pointer(&pix[0])), uintptr(unsafe.Pointer(&hd)), 0)
		img := image.NewRGBA(image.Rect(0, 0, l.w, l.h))
		for i := 0; i+3 < len(pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = pix[i+2], pix[i+1], pix[i], 255
		}
		f, _ := os.Create(dir + `\` + nome + ".png")
		png.Encode(f, img)
		f.Close()
	}
	h.Barra(host.Ouvindo, "")
	salvar("ouvindo")
	p.Gravando(true)
	salvar("gravando")
	p.Gravando(false)
	salvar("gravacao-desligada")
	p.Gravando(true)
	p.Ritmo(2)
	h.Barra(host.Agindo, "Abrindo calculadora")
	salvar("trabalhando")
	p.Titulo("Abrir ticket pendente")
	salvar("trabalhando-titulo")
	p.Ritmo(3)
	h.Barra(host.Ouvindo, "")
	salvar("ouvindo-titulo-rapido")
	p.Ritmo(1)
	p.Titulo("")
	salvar("ouvindo-deliberado")
	h.Barra(host.Agindo, "Abrindo calculadora")
	p.mu.Lock()
	p.entrada = true
	p.buf = []rune("abra a calculadora")
	p.mu.Unlock()
	p.acordar()
	salvar("digitando")
	p.mu.Lock()
	p.entrada, p.mudo, p.mini = false, true, false
	p.mu.Unlock()
	h.Barra(host.Pausado, "")
	salvar("pausado-mudo")
	p.mu.Lock()
	p.mini = true
	p.mu.Unlock()
	p.acordar()
	salvar("minimizado")
	p.mu.Lock()
	p.mini = false
	p.mu.Unlock()
	h.(*HostWindows).Balao("a", "Achei o botão azul no canto direito da janela")
	h.(*HostWindows).Balao("b", "Quer que eu clique nele?")
	h.Barra(host.Ouvindo, "")
	time.Sleep(700 * time.Millisecond)
}
