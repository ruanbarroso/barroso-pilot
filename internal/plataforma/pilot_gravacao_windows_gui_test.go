//go:build windows

package plataforma

import (
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/gravacao"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// TestGravacaoWindowsGUI grava uma sessão curta com o host real: confere o
// ponto vermelho do painel (liga e desliga pelo clique), que os quadros saem
// com o painel e o cursor do Pilot compostos (as janelas do Pilot são
// excluídas da captura) e que o resumo é gerado. Só com BP_WIN_GUI=1, numa
// sessão interativa. Os quadros ficam na pasta temporária do teste, apagada no
// fim; com BP_GRAVACAO_DIR=<pasta> a sessão fica lá para conferência.
func TestGravacaoWindowsGUI(t *testing.T) {
	if os.Getenv("BP_WIN_GUI") != "1" {
		t.Skip("defina BP_WIN_GUI=1")
	}
	var sess uint32
	windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sess)
	if sess == 0 {
		t.Skip("sessão 0")
	}
	raiz := os.Getenv("BP_GRAVACAO_DIR")
	if raiz == "" {
		raiz = t.TempDir()
	}
	real, err := NovoHost()
	if err != nil {
		t.Fatal(err)
	}
	defer real.Fechar()
	hw := real.(*HostWindows)
	p := hw.ov.painel.Load()
	if p == nil {
		t.Fatal("painel não foi criado")
	}
	grav := gravacao.Novo(gravacao.Opcoes{Raiz: raiz, Ligado: true, Versao: "teste-gui", Log: t.Logf})
	h, comp := gravacao.Envolver(real, grav)
	if _, ok := h.(host.Painel); !ok {
		t.Fatal("o host envolvido tem de continuar sendo painel")
	}
	grav.AoMudar(hw.Gravando)
	hw.Gravando(grav.Ligado())

	h.Barra(host.Ouvindo, "")
	time.Sleep(500 * time.Millisecond)
	p.mu.Lock()
	grava, tem := p.grava, p.lay.tem[phBtGravar]
	p.mu.Unlock()
	if !grava || !tem {
		t.Fatalf("ponto vermelho: aceso=%v botão=%v", grava, tem)
	}
	px, py, pw, ph, ok := hw.PosicaoPainel()
	if !ok || pw < 100 || ph < 20 {
		t.Fatalf("PosicaoPainel = %d,%d %dx%d ok=%v", px, py, pw, ph, ok)
	}

	quadro := func() {
		t.Helper()
		img, chave, tw, th, err := comp.Quadro(1280)
		if err != nil {
			t.Fatal(err)
		}
		grav.Quadro(img, chave, tw, th)
	}

	t.Run("quadro-tem-painel-e-cursor", func(t *testing.T) {
		tw, th := real.Tamanho()
		cx, cy := tw/3, th/2
		h.Cursor(cx, cy, true)
		time.Sleep(200 * time.Millisecond)
		img, _, _, _, err := comp.Quadro(1280)
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		k := float64(b.Dx()) / float64(tw)
		// a captura crua não tem o painel (excluído de propósito); o quadro tem
		// a pílula escura desenhada no lugar dele
		fx, fy := int(float64(px+pw/2)*k), int(float64(py+ph/2)*k)
		escuros := 0
		for x := fx - 40; x < fx+40; x++ {
			if c := img.RGBAAt(x, fy-8); c == (color.RGBA{0x1F, 0x20, 0x23, 255}) {
				escuros++
			}
		}
		if escuros < 20 {
			t.Errorf("a pílula do painel não foi composta no quadro (%d pixels)", escuros)
		}
		// cursor do Pilot: miolo preto logo abaixo da ponta
		kc := k
		if kc < 0.6 {
			kc = 0.6
		}
		qx, qy := int(float64(cx)*k+0.5)+int(4*kc), int(float64(cy)*k+0.5)+int(14*kc)
		if c := img.RGBAAt(qx, qy); c != (color.RGBA{0, 0, 0, 255}) {
			t.Errorf("cursor do Pilot não foi composto em (%d,%d): %v", qx, qy, c)
		}
		// ponto vermelho de gravação na ponta direita da pílula
		verm := 0
		rx := int(float64(px+pw) * k)
		for x := rx - 30; x < rx; x++ {
			for y := fy - 12; y < fy+12; y++ {
				if img.RGBAAt(x, y) == (color.RGBA{0xFF, 0x45, 0x3A, 255}) {
					verm++
				}
			}
		}
		if verm < 20 {
			t.Errorf("ponto vermelho não foi composto no quadro (%d pixels)", verm)
		}
		grav.Quadro(img, "a", tw, th)
		grav.Evento("clique", map[string]any{"x": cx, "y": cy, "acao": "click", "origem": "teste"})
		h.Cursor(cx+200, cy, true)
		quadro()
	})

	t.Run("clique-no-ponto-desliga-e-liga", func(t *testing.T) {
		min := uint64(30)
		ult, err := phUltimaEntrada()
		if err != nil {
			t.Fatal(err)
		}
		tick, _, _ := procGetTickCount64.Call()
		if ocioso := (uint64(tick) - uint64(ult)) / 1000; ocioso < min {
			t.Skipf("usuário ativo (parado há %d s): sem clique real", ocioso)
		}
		ctl := hw.Controles()
		clicar := func(quer bool) {
			t.Helper()
			rc, _, _ := p.Posicao()
			r := p.lay.btn[phBtGravar]
			x, y := int(rc.L)+int(r.L+r.R)/2, int(rc.T)+int(r.T+r.B)/2
			if topo := phJanelaEm(x, y); topo != p.hwnd.Load() {
				t.Skipf("o painel não está no topo em (%d,%d)", x, y)
			}
			if err := real.Clicar(x, y, host.Esquerdo, 1); err != nil {
				t.Fatal(err)
			}
			select {
			case c := <-ctl:
				if c.Tipo != host.Gravar || c.Ligado != quer {
					t.Fatalf("controle = %+v, queria Gravar ligado=%v", c, quer)
				}
				grav.Ligar(c.Ligado) // o que o agente faz
			case <-time.After(2 * time.Second):
				t.Fatal("o clique no ponto vermelho não gerou controle")
			}
			time.Sleep(300 * time.Millisecond)
			p.mu.Lock()
			aceso := p.grava
			p.mu.Unlock()
			if aceso != quer || grav.Ligado() != quer {
				t.Fatalf("depois do clique: painel=%v gravador=%v, queria %v", aceso, grav.Ligado(), quer)
			}
		}
		clicar(false)
		clicar(true)
	})

	h.Cursor(0, 0, false)
	grav.Fechar()
	dir := grav.Pasta()
	for _, arq := range []string{"timeline.jsonl", "meta.json", "frames/000001.jpg"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(arq))); err != nil {
			t.Errorf("falta %s: %v", arq, err)
		}
	}
	png, txt, err := gravacao.Resumir(dir, gravacao.OpcoesResumo{})
	if err != nil {
		t.Fatal(err)
	}
	if i, err := os.Stat(png); err != nil || i.Size() < 2000 {
		t.Errorf("resumo.png: %v", err)
	}
	b, _ := os.ReadFile(txt)
	if !strings.Contains(string(b), "clique click") {
		t.Errorf("resumo.txt sem o clique:\n%s", b)
	}
	t.Logf("sessão gravada em %s", dir)
}
