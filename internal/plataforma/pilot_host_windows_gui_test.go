//go:build windows

package plataforma

import (
	"fmt"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// Teste gráfico. Só roda com BP_WIN_GUI=1, dentro da sessão interativa, com o
// usuário parado há pelo menos BP_WIN_IDLE_S segundos (padrão 30). Cobre a
// tela com uma janela PRÓPRIA, opaca e em primeiro plano, e só injeta entrada
// quando a janela do topo no ponto é essa janela. A captura é analisada em
// memória (contagem de pixels) e nunca é gravada nem enviada.

var (
	procGetTickCount64 = kernel32.NewProc("GetTickCount64")
	procSetForeground  = user32.NewProc("SetForegroundWindow")
	procLoadCursorW    = user32.NewProc("LoadCursorW")
)

const guiCor = 0x00FF00FF // COLORREF magenta: R=255,G=0,B=255

type guiEv struct {
	msg   uint32
	x, y  int
	dado  int
	tecla rune
	tempo time.Time
}

var gui struct {
	mu   sync.Mutex
	evs  []guiEv
	hwnd uintptr
	fim  chan struct{}
}

func guiEventos() []guiEv {
	gui.mu.Lock()
	defer gui.mu.Unlock()
	return append([]guiEv(nil), gui.evs...)
}

func guiLimpar() {
	gui.mu.Lock()
	gui.evs = nil
	gui.mu.Unlock()
}

var guiProc = windows.NewCallback(func(hwnd, m, wp, lp uintptr) uintptr {
	e := guiEv{msg: uint32(m), tempo: time.Now()}
	switch uint32(m) {
	case 0x0201, 0x0202, 0x0204, 0x0205, 0x0207, 0x0208:
		e.x, e.y = int(int16(lp&0xFFFF)), int(int16(lp>>16&0xFFFF))
	case 0x020A, 0x020E: // roda: coordenadas de tela
		e.x, e.y = int(int16(lp&0xFFFF)), int(int16(lp>>16&0xFFFF))
		e.dado = int(int16(wp >> 16 & 0xFFFF))
	case 0x0102:
		e.tecla = rune(wp)
	case 0x0100:
		e.dado = int(wp)
	default:
		r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
		return r
	}
	gui.mu.Lock()
	gui.evs = append(gui.evs, e)
	gui.mu.Unlock()
	r, _, _ := procDefWindowProcW.Call(hwnd, m, wp, lp)
	return r
})

func guiAbrirJanela(t *testing.T, w, h int) {
	gui.fim = make(chan struct{})
	pronto := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(gui.fim)
		nome, _ := windows.UTF16PtrFromString("BarrosoPilotTesteGUI")
		br, _, _ := procCreateSolidBrush.Call(guiCor)
		cur, _, _ := procLoadCursorW.Call(0, 32512)
		wc := wndClassEx{Size: uint32(unsafe.Sizeof(wndClassEx{})), WndProc: guiProc, Instance: moduleHandle(), Cursor: cur, Background: br, ClassName: nome}
		if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
			pronto <- fmt.Errorf("RegisterClassExW: %v", err)
			return
		}
		hw, _, err := procCreateWindowExW.Call(wsExTopmost, uintptr(unsafe.Pointer(nome)), 0, wsPopup|0x10000000, 0, 0, uintptr(w), uintptr(h), 0, 0, moduleHandle(), 0)
		if hw == 0 {
			pronto <- fmt.Errorf("CreateWindowExW: %v", err)
			return
		}
		gui.hwnd = hw
		procSetForeground.Call(hw)
		pronto <- nil
		var m msg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
	if err := <-pronto; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		procPostMessageW.Call(gui.hwnd, 0x0010, 0, 0) // WM_CLOSE
		procPostMessageW.Call(gui.hwnd, phWmFechar, 0, 0)
		procDestroyWindow.Call(gui.hwnd)
		select {
		case <-gui.fim:
		case <-time.After(time.Second):
		}
	})
}

func guiEsperar(cond func([]guiEv) bool) []guiEv {
	for i := 0; i < 100; i++ {
		if evs := guiEventos(); cond(evs) {
			return evs
		}
		time.Sleep(20 * time.Millisecond)
	}
	return guiEventos()
}

func guiContar(evs []guiEv, msg uint32) (n int) {
	for _, e := range evs {
		if e.msg == msg {
			n++
		}
	}
	return
}

func TestHostWindowsGUI(t *testing.T) {
	if os.Getenv("BP_WIN_GUI") != "1" {
		t.Skip("defina BP_WIN_GUI=1 (teste gráfico, mexe no mouse dentro da janela de teste)")
	}
	var sess uint32
	windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sess)
	t.Logf("sessão=%d integridade=%v", sess, func() any {
		v, e := phIntegridadeToken(windows.GetCurrentProcessToken())
		return fmt.Sprintf("%#x %v", v, e)
	}())
	if sess == 0 {
		t.Skip("sessão 0: sem tela")
	}
	min := uint64(30)
	if s := os.Getenv("BP_WIN_IDLE_S"); s != "" {
		fmt.Sscanf(s, "%d", &min)
	}
	ult, err := phUltimaEntrada()
	if err != nil {
		t.Fatal(err)
	}
	tick, _, _ := procGetTickCount64.Call()
	ocioso := (uint64(tick) - uint64(ult)) / 1000
	t.Logf("usuário parado há ~%d s", ocioso)
	if ocioso < min {
		t.Skipf("usuário ativo (parado há %d s < %d s): não toco no mouse nem no teclado", ocioso, min)
	}

	h, err := NovoHost()
	if err != nil {
		t.Fatalf("NovoHost: %v", err)
	}
	defer h.Fechar()
	w, hh := h.Tamanho()
	t.Logf("tela principal %dx%d", w, hh)
	hw := h.(*HostWindows)

	guiAbrirJanela(t, w, hh)
	time.Sleep(400 * time.Millisecond)
	cx, cy := w/2, hh/2
	if topo := phJanelaEm(cx, cy); topo != gui.hwnd {
		t.Skipf("a janela de teste não está no topo em (%d,%d) (topo=%#x): abstenho-me de injetar", cx, cy, topo)
	}

	t.Run("captura", func(t *testing.T) {
		img, err := h.Capturar()
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != w || img.Bounds().Dy() != hh {
			t.Fatalf("tamanho %v", img.Bounds())
		}
		var igual int
		for i := 0; i+3 < len(img.Pix); i += 4 {
			if img.Pix[i] == 255 && img.Pix[i+1] == 0 && img.Pix[i+2] == 255 {
				igual++
			}
		}
		frac := float64(igual) / float64(w*hh)
		t.Logf("pixels da janela de teste na captura: %.1f%%", frac*100)
		if frac < 0.9 {
			t.Errorf("a captura não reflete a janela de teste (%.1f%%)", frac*100)
		}
	})

	t.Run("overlay", func(t *testing.T) {
		h.Barra(host.Agindo, "Barroso Pilot · teste do host Windows")
		h.Cursor(300, 300, true)
		h.Marcar(host.Marca{Tipo: host.Circulo, X1: 600, Y1: 500, X2: 40})
		h.Marcar(host.Marca{Tipo: host.Texto, X1: 100, Y1: 700, Texto: "marca sintética"})
		time.Sleep(500 * time.Millisecond)
		img, err := h.Capturar()
		if err != nil {
			t.Fatal(err)
		}
		cont := func(r, g, b uint8) (n int) {
			for i := 0; i+3 < len(img.Pix); i += 4 {
				if img.Pix[i] == r && img.Pix[i+1] == g && img.Pix[i+2] == b {
					n++
				}
			}
			return
		}
		cursor, marca := cont(0x9E, 0xFF, 0x00), cont(0x32, 0xD7, 0xFF)
		barra := cont(0x7C, 0x5C, 0xFF)
		t.Logf("pixels do cursor=%d marca=%d barra(Agindo)=%d", cursor, marca, barra)
		// O overlay é excluído da captura (WDA_EXCLUDEFROMCAPTURE): se
		// aparecer aqui, o "tela_mudou" do agente volta a dar falso positivo.
		if cursor >= 100 || marca >= 100 || barra >= 100 {
			t.Errorf("overlay entrou na captura")
		}
		// O overlay não pode ter tomado o mouse nem o foco.
		if topo := phJanelaEm(cx, cy); topo != gui.hwnd {
			t.Errorf("o overlay virou a janela do topo no ponto (topo=%#x)", topo)
		}
		h.Limpar()
		h.Cursor(0, 0, false)
		h.Barra(host.Ocioso, "")
		time.Sleep(300 * time.Millisecond)
		img, err = h.Capturar()
		if err != nil {
			t.Fatal(err)
		}
		if n := cont(0x9E, 0xFF, 0x00) + cont(0x32, 0xD7, 0xFF); n != 0 {
			t.Errorf("overlay não sumiu (%d pixels)", n)
		}
	})

	drenar := func() []host.Evento {
		var out []host.Evento
		for {
			select {
			case e := <-h.Eventos():
				out = append(out, e)
			case <-time.After(150 * time.Millisecond):
				return out
			}
		}
	}

	// Só injeta se a janela de teste ainda é o foco e a janela do topo no ponto.
	cerca := func(t *testing.T) {
		t.Helper()
		if f, _, _ := procGetForegroundWindow.Call(); f != gui.hwnd || phJanelaEm(cx, cy) != gui.hwnd {
			t.Skipf("a janela de teste perdeu o foco/topo: não injeto")
		}
	}

	t.Run("mover+clicar", func(t *testing.T) {
		cerca(t)
		drenar()
		guiLimpar()
		if err := h.Mover(cx-200, cy-100); err != nil {
			t.Fatal(err)
		}
		if x, y, _ := h.Ponteiro(); abs(x-(cx-200)) > 1 || abs(y-(cy-100)) > 1 {
			t.Fatalf("ponteiro em (%d,%d)", x, y)
		}
		if err := h.Clicar(cx, cy, host.Esquerdo, 1); err != nil {
			t.Fatal(err)
		}
		evs := guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0202) >= 1 })
		if guiContar(evs, 0x0201) != 1 || guiContar(evs, 0x0202) != 1 {
			t.Fatalf("down/up recebidos: %d/%d", guiContar(evs, 0x0201), guiContar(evs, 0x0202))
		}
		for _, e := range evs {
			if e.msg == 0x0201 && (abs(e.x-cx) > 1 || abs(e.y-cy) > 1) {
				t.Errorf("clique caiu em (%d,%d), esperado (%d,%d)", e.x, e.y, cx, cy)
			}
		}
		if err := h.Clicar(cx, cy, host.Direito, 1); err != nil {
			t.Fatal(err)
		}
		if err := h.Clicar(cx, cy, host.Esquerdo, 2); err != nil {
			t.Fatal(err)
		}
		evs = guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0202) >= 3 })
		if guiContar(evs, 0x0204) != 1 || guiContar(evs, 0x0201) != 3 {
			t.Errorf("direito=%d esquerdos=%d (esperado 1 e 3)", guiContar(evs, 0x0204), guiContar(evs, 0x0201))
		}
		// Os eventos do próprio Pilot não podem voltar como "usuário".
		if got := drenar(); func() bool {
			for _, e := range got {
				if e.Tipo != host.Moveu {
					return true
				}
			}
			return false
		}() {
			t.Errorf("entrada injetada pelo Pilot apareceu como do usuário: %+v", got)
		}
		if err := hw.ent.checar(); err != nil {
			t.Errorf("observador acusado como morto depois de entrada válida: %v", err)
		}
	})

	t.Run("rolar+arrastar", func(t *testing.T) {
		cerca(t)
		guiLimpar()
		if err := h.Rolar(cx, cy, 0, 2); err != nil {
			t.Fatal(err)
		}
		evs := guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x020A) >= 2 })
		if guiContar(evs, 0x020A) != 2 {
			t.Fatalf("rodas=%d", guiContar(evs, 0x020A))
		}
		for _, e := range evs {
			if e.msg == 0x020A && e.dado != -120 {
				t.Errorf("delta %d, esperado -120 (dy>0 desce)", e.dado)
			}
		}
		guiLimpar()
		if err := h.Arrastar(cx-100, cy, cx+100, cy+50); err != nil {
			t.Fatal(err)
		}
		evs = guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0202) >= 1 })
		var dn, up *guiEv
		for i := range evs {
			if evs[i].msg == 0x0201 {
				dn = &evs[i]
			}
			if evs[i].msg == 0x0202 {
				up = &evs[i]
			}
		}
		if dn == nil || up == nil || abs(dn.x-(cx-100)) > 1 || abs(up.x-(cx+100)) > 1 || abs(up.y-(cy+50)) > 1 {
			t.Errorf("arraste: down=%+v up=%+v", dn, up)
		}
	})

	t.Run("digitar+teclas", func(t *testing.T) {
		cerca(t) // o clique anterior ativou a janela de teste; só digito se for ela
		drenar()
		guiLimpar()
		if err := h.Digitar("bp-é😀\n"); err != nil {
			t.Fatal(err)
		}
		evs := guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0102) >= 6 })
		var got []rune
		for _, e := range evs {
			if e.msg == 0x0102 {
				got = append(got, e.tecla)
			}
		}
		t.Logf("WM_CHAR recebidos: %q", string(got))
		if len(got) < 5 || string(got[:4]) != "bp-é" {
			t.Errorf("texto recebido: %q", string(got))
		}
		cerca(t)
		guiLimpar()
		if err := h.Teclas("shift+a"); err != nil {
			t.Fatal(err)
		}
		evs = guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0102) >= 1 })
		var c rune
		for _, e := range evs {
			if e.msg == 0x0102 {
				c = e.tecla
			}
		}
		if c != 'A' {
			t.Errorf("shift+a gerou %q", c)
		}
		// Escape injetado pelo Pilot não pode contar como Esc do usuário.
		cerca(t)
		drenar()
		if err := h.Teclas("escape"); err != nil {
			t.Fatal(err)
		}
		for _, e := range drenar() {
			if e.Tipo == host.TeclaDesceu {
				t.Errorf("Esc do Pilot virou evento do usuário: %+v", e)
			}
		}
	})

	t.Run("x-dos-desenhos", func(t *testing.T) {
		cerca(t)
		// mouse "do usuário": injetado sem a marca do Pilot
		usuario := func(flags uint32, x, y int) {
			in := []phInputMouse{{Type: inputMouse, Mi: phMouseInput{DwFlags: flags}}}
			if flags&miMove != 0 {
				in[0].Mi.Dx, in[0].Mi.Dy = hw.normalizar(x, hw.w), hw.normalizar(y, hw.h)
			}
			if _, err := phEnviar(unsafe.Pointer(&in[0]), 1); err != nil {
				t.Fatal(err)
			}
			time.Sleep(60 * time.Millisecond)
		}
		ov := hw.ov
		estado := func() (n int, vis bool) {
			ov.mu.Lock()
			defer ov.mu.Unlock()
			return len(ov.marcas), ov.xVis
		}
		h.Limpar()
		usuario(miMove|miAbsolute, cx+300, cy+200)
		h.Marcar(host.Marca{Tipo: host.Circulo, X1: cx, Y1: cy, X2: 60})
		h.Marcar(host.Marca{Tipo: host.Seta, X1: cx + 150, Y1: cy + 120, X2: cx + 50, Y2: cy + 40})
		h.Marcar(host.Marca{Tipo: host.Sublinhado, X1: cx - 50, Y1: cy + 90, X2: cx + 60, Y2: cy + 90})
		h.Marcar(host.Marca{Tipo: host.Tique, X1: cx - 40, Y1: cy + 130, Texto: "Passo 1"})
		time.Sleep(300 * time.Millisecond)
		ov.mu.Lock()
		xx, xy, tem := ov.xX, ov.xY, ov.xTem
		ov.mu.Unlock()
		if !tem {
			t.Fatal("com desenhos na tela devia haver um X")
		}
		if phJanelaEm(xx, xy) != gui.hwnd {
			t.Skipf("o X (%d,%d) caiu fora da janela de teste: não clico", xx, xy)
		}
		if _, vis := estado(); vis {
			t.Error("com o mouse longe o X não aparece")
		}
		// um clique longe do X passa para o aplicativo e não apaga nada
		guiLimpar()
		usuario(miMove|miAbsolute, cx, cy)
		if _, vis := estado(); !vis {
			t.Error("com o mouse sobre os desenhos o X devia aparecer")
		}
		usuario(miLeftDown, 0, 0)
		usuario(miLeftUp, 0, 0)
		evs := guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0202) >= 1 })
		if guiContar(evs, 0x0201) != 1 {
			t.Errorf("o clique fora do X devia chegar ao aplicativo: %d", guiContar(evs, 0x0201))
		}
		if n, _ := estado(); n != 4 {
			t.Fatalf("o clique fora do X apagou desenhos: sobraram %d", n)
		}
		// o clique no X apaga os desenhos e não chega ao aplicativo
		for len(hw.Controles()) > 0 {
			<-hw.Controles()
		}
		guiLimpar()
		usuario(miMove|miAbsolute, xx, xy)
		usuario(miLeftDown, 0, 0)
		usuario(miLeftUp, 0, 0)
		time.Sleep(300 * time.Millisecond)
		if n, vis := estado(); n != 0 || vis {
			t.Fatalf("o clique no X devia apagar os desenhos: sobraram %d, X visível=%v", n, vis)
		}
		if evs := guiEventos(); guiContar(evs, 0x0201) != 0 || guiContar(evs, 0x0202) != 0 {
			t.Errorf("o clique no X vazou para o aplicativo: down=%d up=%d", guiContar(evs, 0x0201), guiContar(evs, 0x0202))
		}
		select {
		case c := <-hw.Controles():
			if c.Tipo != host.LimparDesenhos {
				t.Errorf("controle = %+v", c)
			}
		case <-time.After(time.Second):
			t.Error("o X devia avisar o agente (LimparDesenhos)")
		}
		// depois do X, o clique seguinte volta a chegar ao aplicativo
		guiLimpar()
		usuario(miMove|miAbsolute, cx, cy)
		usuario(miLeftDown, 0, 0)
		usuario(miLeftUp, 0, 0)
		evs = guiEsperar(func(e []guiEv) bool { return guiContar(e, 0x0202) >= 1 })
		if guiContar(evs, 0x0201) != 1 || guiContar(evs, 0x0202) != 1 {
			t.Errorf("depois do X o clique devia voltar a passar: down=%d up=%d", guiContar(evs, 0x0201), guiContar(evs, 0x0202))
		}
		drenar()
	})

	t.Run("recusas", func(t *testing.T) {
		if err := h.Clicar(-5, 10, host.Esquerdo, 1); err == nil {
			t.Error("clique fora da tela deveria falhar")
		}
		if err := h.Clicar(cx, cy, host.Esquerdo, 9); err == nil {
			t.Error("9 cliques deveria falhar")
		}
		if err := h.Teclas("ctrl+bananas"); err == nil {
			t.Error("tecla inexistente deveria falhar")
		}
	})
}
