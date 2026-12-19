//go:build windows

package plataforma

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// Entrada sintética (SendInput). Antes de cada ação o host confere, nesta
// ordem: o desktop de entrada é o "Default" e a resolução não mudou; o
// observador de teclado/mouse está comprovadamente vivo; a janela que
// receberia a entrada (a que está sob o ponto, ou a de primeiro plano para
// teclas) não tem integridade MAIOR que a do Pilot (UIPI descartaria a
// entrada sem erro, e "sucesso" seria falso). Se não der para provar algum
// ponto, a ação é recusada.
//
// Limite conhecido: entre a conferência e o SendInput a janela pode mudar.
// Mouse e foco são conferidos de novo antes do clique, mas a janela do
// instante exato do SendInput não é garantida.

const (
	miMove       = 0x0001
	miLeftDown   = 0x0002
	miLeftUp     = 0x0004
	miRightDown  = 0x0008
	miRightUp    = 0x0010
	miMiddleDown = 0x0020
	miMiddleUp   = 0x0040
	miWheel      = 0x0800
	miHWheel     = 0x1000
	miAbsolute   = 0x8000

	inputMouse = 0

	keyeventfExtended = 0x0001

	vkReturn = 0x0D
	vkTab    = 0x09
)

type phMouseInput struct {
	Dx, Dy      int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

// phInputMouse tem o mesmo tamanho de input (40 bytes no amd64).
type phInputMouse struct {
	Type uint32
	_    uint32
	Mi   phMouseInput
}

var (
	procVkKeyScanW          = user32.NewProc("VkKeyScanW")
	procMapVirtualKeyW      = user32.NewProc("MapVirtualKeyW")
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procGetTopWindow        = user32.NewProc("GetTopWindow")
	procGetWindow           = user32.NewProc("GetWindow")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procIsIconic            = user32.NewProc("IsIconic")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procGetWindowLongW      = user32.NewProc("GetWindowLongW")
	procGetAncestor         = user32.NewProc("GetAncestor")
	dwmapi                  = windows.NewLazySystemDLL("dwmapi.dll")
	procDwmGetWindowAttr    = dwmapi.NewProc("DwmGetWindowAttribute")
)

func init() {
	if unsafe.Sizeof(input{}) != 40 || unsafe.Sizeof(phInputMouse{}) != 40 {
		panic("layout de INPUT inesperado")
	}
}

// ---------------------------------------------------------------- UIPI

func phIntegridadeToken(t windows.Token) (uint32, error) {
	var need uint32
	windows.GetTokenInformation(t, windows.TokenIntegrityLevel, nil, 0, &need)
	if need == 0 || need > 1024 {
		return 0, errors.New("tamanho do nível de integridade inesperado")
	}
	buf := make([]byte, need)
	if err := windows.GetTokenInformation(t, windows.TokenIntegrityLevel, &buf[0], need, &need); err != nil {
		return 0, err
	}
	tml := (*windows.Tokenmandatorylabel)(unsafe.Pointer(&buf[0]))
	sid := tml.Label.Sid
	n := sid.SubAuthorityCount()
	if n == 0 {
		return 0, errors.New("SID de integridade vazio")
	}
	return sid.SubAuthority(uint32(n - 1)), nil
}

// phIntegridadePID lê a integridade do processo; qualquer falha (inclusive
// acesso negado, típico de processo elevado) devolve erro.
func phIntegridadePID(pid uint32) (uint32, error) {
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(p)
	var t windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_QUERY, &t); err != nil {
		return 0, err
	}
	defer t.Close()
	return phIntegridadeToken(t)
}

func phPodeInjetar(nossa, alvo uint32) bool { return alvo <= nossa }

func phJanelaPID(hwnd uintptr) (uint32, error) {
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid); err != nil || pid == 0 {
		return 0, fmt.Errorf("sem processo para a janela: %v", err)
	}
	return pid, nil
}

func phCloaked(hwnd uintptr) bool {
	if procDwmGetWindowAttr.Find() != nil {
		return false
	}
	var v uint32
	r, _, _ := procDwmGetWindowAttr.Call(hwnd, 13, uintptr(unsafe.Pointer(&v)), 4) // DWMWA_CLOAKED
	return r == 0 && v != 0
}

// phJanelaEm acha a janela de topo que receberia um clique em (x,y):
// a primeira, de cima para baixo, visível, não minimizada, não escondida
// pelo DWM, que não seja "transparente ao mouse" e cujo retângulo contém o
// ponto. O retângulo é conservador (inclui cantos arredondados).
func phJanelaEm(x, y int) uintptr {
	h, _, _ := procGetTopWindow.Call(0)
	for n := 0; h != 0 && n < 4096; n++ {
		if v, _, _ := procIsWindowVisible.Call(h); v != 0 {
			if ic, _, _ := procIsIconic.Call(h); ic == 0 && !phCloaked(h) {
				ex, _, _ := procGetWindowLongW.Call(h, ^uintptr(19)) // GWL_EXSTYLE = -20
				if uint32(ex)&wsExTransparent == 0 {
					var rc phRect
					if r, _, _ := procGetWindowRect.Call(h, uintptr(unsafe.Pointer(&rc))); r != 0 &&
						int32(x) >= rc.L && int32(x) < rc.R && int32(y) >= rc.T && int32(y) < rc.B {
						return h
					}
				}
			}
		}
		h, _, _ = procGetWindow.Call(h, 2) // GW_HWNDNEXT
	}
	return 0
}

func (h *HostWindows) integridadeNossa() (uint32, error) {
	return phIntegridadeToken(windows.GetCurrentProcessToken())
}

// conferirAlvo recusa quando a janela sob (x,y) não aceitaria a entrada.
func (h *HostWindows) conferirAlvo(x, y int) error {
	w := phJanelaEm(x, y)
	if w == 0 {
		return fmt.Errorf("não achei janela em (%d,%d)", x, y)
	}
	return h.conferirJanela(w, fmt.Sprintf("em (%d,%d)", x, y))
}

func (h *HostWindows) conferirJanela(w uintptr, onde string) error {
	pid, err := phJanelaPID(w)
	if err != nil {
		return fmt.Errorf("janela %s: %w", onde, err)
	}
	if pid == h.pid {
		return nil
	}
	nossa, err := h.integridadeNossa()
	if err != nil {
		return fmt.Errorf("não consegui ler a integridade do Pilot: %w", err)
	}
	alvo, err := phIntegridadePID(pid)
	if err != nil {
		return fmt.Errorf("janela %s é de um processo que não consigo inspecionar (provavelmente elevado); recuso agir às cegas: %w", onde, err)
	}
	if !phPodeInjetar(nossa, alvo) {
		return fmt.Errorf("janela %s roda com mais privilégio (integridade %#x > %#x); o Windows descartaria a entrada. Rode o Pilot como administrador se for isso mesmo que você quer", onde, alvo, nossa)
	}
	return nil
}

func (h *HostWindows) conferirFoco() (uintptr, error) {
	w, _, _ := procGetForegroundWindow.Call()
	if w == 0 {
		return 0, errors.New("nenhuma janela com foco para receber as teclas")
	}
	return w, h.conferirJanela(w, "com foco")
}

// ---------------------------------------------------------------- envio

func phEnviar(ins unsafe.Pointer, n int) (int, error) {
	r, _, err := procSendInput.Call(uintptr(n), uintptr(ins), unsafe.Sizeof(input{}))
	if int(r) != n {
		if err == nil || errors.Is(err, windows.ERROR_SUCCESS) {
			err = errors.New("o Windows bloqueou a entrada (UIPI ou desktop protegido)")
		}
		return int(r), err
	}
	return n, nil
}

func phMouse(flags uint32, dx, dy int32, dados uint32) error {
	in := []phInputMouse{{Type: inputMouse, Mi: phMouseInput{Dx: dx, Dy: dy, MouseData: dados, DwFlags: flags, DwExtraInfo: phMarca}}}
	_, err := phEnviar(unsafe.Pointer(&in[0]), 1)
	return err
}

func phTeclaIn(vk, scan uint16, flags uint32) input {
	return input{Type: inputKeyboard, Ki: keybdinput{WVk: vk, WScan: scan, DwFlags: flags, DwExtraInfo: phMarca}}
}

func phTeclaEnv(ins ...input) (int, error) { return phEnviar(unsafe.Pointer(&ins[0]), len(ins)) }

func (h *HostWindows) normalizar(v, tam int) int32 {
	return int32((v*65536 + tam - 1) / tam)
}

// preparar roda antes de qualquer ação de entrada. Quem chama segura h.mu.
func (h *HostWindows) preparar() error {
	if err := h.verificarContexto(); err != nil {
		return err
	}
	return h.ent.checar()
}

func (h *HostWindows) dentro(x, y int) error {
	if x < 0 || y < 0 || x >= h.w || y >= h.h {
		return fmt.Errorf("(%d,%d) está fora da tela principal %dx%d", x, y, h.w, h.h)
	}
	return nil
}

// moverPara posiciona o ponteiro e confere onde ele parou.
func (h *HostWindows) moverPara(x, y int) error {
	if err := h.dentro(x, y); err != nil {
		return err
	}
	if err := phMouse(miMove|miAbsolute, h.normalizar(x, h.w), h.normalizar(y, h.h), 0); err != nil {
		return fmt.Errorf("mover o mouse: %w", err)
	}
	return h.confirmarPonteiro(x, y)
}

func (h *HostWindows) confirmarPonteiro(x, y int) error {
	for i := 0; i < 5; i++ {
		px, py, err := h.Ponteiro()
		if err != nil {
			return err
		}
		if abs(px-x) <= 1 && abs(py-y) <= 1 {
			return nil
		}
		if i == 4 {
			return fmt.Errorf("o ponteiro está em (%d,%d), não em (%d,%d): o usuário mexeu ou o Windows não aceitou o movimento", px, py, x, y)
		}
		time.Sleep(8 * time.Millisecond)
	}
	return nil
}

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}

func (h *HostWindows) Mover(x, y int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.preparar(); err != nil {
		return err
	}
	if err := h.dentro(x, y); err != nil {
		return err
	}
	if err := h.conferirAlvo(x, y); err != nil {
		return err
	}
	return h.moverPara(x, y)
}

func phBotao(b host.Botao) (down, up uint32, err error) {
	switch b {
	case host.Esquerdo:
		return miLeftDown, miLeftUp, nil
	case host.Direito:
		return miRightDown, miRightUp, nil
	case host.Meio:
		return miMiddleDown, miMiddleUp, nil
	}
	return 0, 0, fmt.Errorf("botão desconhecido: %d", b)
}

// apertar manda o down; se o up falhar, tenta de novo para não deixar o
// botão preso.
func phCliqueUnico(down, up uint32, meio time.Duration) error {
	if err := phMouse(down, 0, 0, 0); err != nil {
		return err
	}
	time.Sleep(meio)
	var err error
	for i := 0; i < 5; i++ {
		if err = phMouse(up, 0, 0, 0); err == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("o botão pode ter ficado apertado: %w", err)
}

func (h *HostWindows) Clicar(x, y int, b host.Botao, vezes int) error {
	if vezes < 1 || vezes > 3 {
		return fmt.Errorf("número de cliques inválido: %d", vezes)
	}
	down, up, err := phBotao(b)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.preparar(); err != nil {
		return err
	}
	if err := h.dentro(x, y); err != nil {
		return err
	}
	if err := h.conferirAlvo(x, y); err != nil {
		return err
	}
	if err := h.moverPara(x, y); err != nil {
		return err
	}
	time.Sleep(40 * time.Millisecond)
	base := h.ent.usuario.Load()
	for i := 0; i < vezes; i++ {
		// O usuário pegou o mouse/teclado, o ponteiro saiu do lugar ou o alvo
		// mudou durante a espera: não clica.
		if err := h.preparar(); err != nil {
			return err
		}
		if h.ent.usuario.Load() != base {
			return errors.New("o usuário assumiu o controle antes do clique")
		}
		if err := h.confirmarPonteiro(x, y); err != nil {
			return err
		}
		if err := h.conferirAlvo(x, y); err != nil {
			return err
		}
		if err := phCliqueUnico(down, up, 30*time.Millisecond); err != nil {
			return err
		}
		if i+1 < vezes {
			time.Sleep(60 * time.Millisecond)
		}
	}
	return nil
}

func (h *HostWindows) Arrastar(x1, y1, x2, y2 int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.preparar(); err != nil {
		return err
	}
	for _, p := range [][2]int{{x1, y1}, {x2, y2}} {
		if err := h.dentro(p[0], p[1]); err != nil {
			return err
		}
		if err := h.conferirAlvo(p[0], p[1]); err != nil {
			return err
		}
	}
	if err := h.moverPara(x1, y1); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	base := h.ent.usuario.Load()
	if err := phMouse(miLeftDown, 0, 0, 0); err != nil {
		return err
	}
	solto := false
	soltar := func() error {
		var err error
		for i := 0; i < 5; i++ {
			if err = phMouse(miLeftUp, 0, 0, 0); err == nil {
				solto = true
				return nil
			}
			time.Sleep(20 * time.Millisecond)
		}
		return fmt.Errorf("o botão pode ter ficado apertado: %w", err)
	}
	defer func() {
		if !solto {
			soltar()
		}
	}()
	time.Sleep(60 * time.Millisecond)
	const passos = 8
	for i := 1; i <= passos; i++ {
		if h.ent.usuario.Load() != base {
			return errors.Join(errors.New("o usuário assumiu o controle durante o arraste"), soltar())
		}
		if err := h.ent.checar(); err != nil {
			return errors.Join(err, soltar())
		}
		if err := h.moverPara(x1+(x2-x1)*i/passos, y1+(y2-y1)*i/passos); err != nil {
			return errors.Join(err, soltar())
		}
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(60 * time.Millisecond)
	return soltar()
}

func (h *HostWindows) Rolar(x, y, dx, dy int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.preparar(); err != nil {
		return err
	}
	if err := h.dentro(x, y); err != nil {
		return err
	}
	if err := h.conferirAlvo(x, y); err != nil {
		return err
	}
	if err := h.moverPara(x, y); err != nil {
		return err
	}
	base := h.ent.usuario.Load()
	roda := func(n int, flag uint32, sinal int32) error {
		for n != 0 {
			passo := int32(1)
			if n < 0 {
				passo, n = -1, n+1
			} else {
				n--
			}
			if h.ent.usuario.Load() != base {
				return errors.New("o usuário assumiu o controle durante a rolagem")
			}
			if err := phMouse(flag, 0, 0, uint32(passo*sinal*120)); err != nil {
				return err
			}
			time.Sleep(15 * time.Millisecond)
		}
		return nil
	}
	// dy > 0 desce (roda para trás: delta negativo); dx > 0 vai para a direita.
	if err := roda(dy, miWheel, -1); err != nil {
		return err
	}
	return roda(dx, miHWheel, 1)
}

// ---------------------------------------------------------------- teclado

// digitarUnidades manda o texto como VK_PACKET (UTF-16), um par down/up por
// vez, conferindo entre os pares que o foco e o usuário continuam como no
// começo.
func (h *HostWindows) Digitar(texto string) error {
	if texto == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.preparar(); err != nil {
		return err
	}
	foco, err := h.conferirFoco()
	if err != nil {
		return err
	}
	base := h.ent.usuario.Load()
	n := 0
	for _, r := range strings.ReplaceAll(texto, "\r\n", "\n") {
		if n%8 == 0 {
			if err := h.preparar(); err != nil {
				return fmt.Errorf("parei depois de %d caracteres: %w", n, err)
			}
			if h.ent.usuario.Load() != base {
				return fmt.Errorf("parei depois de %d caracteres: o usuário assumiu o controle", n)
			}
			if f, _, _ := procGetForegroundWindow.Call(); f != foco {
				return fmt.Errorf("parei depois de %d caracteres: o foco mudou de janela", n)
			}
		}
		var ins []input
		switch {
		case r == '\n':
			ins = []input{phTeclaIn(vkReturn, 0x1C, 0), phTeclaIn(vkReturn, 0x1C, keyeventfKeyUp)}
		case r == '\t':
			ins = []input{phTeclaIn(vkTab, 0x0F, 0), phTeclaIn(vkTab, 0x0F, keyeventfKeyUp)}
		default:
			for _, u := range utf16.Encode([]rune{r}) {
				ins = append(ins, phTeclaIn(0, u, keyeventfUnicode), phTeclaIn(0, u, keyeventfUnicode|keyeventfKeyUp))
			}
		}
		if got, err := phTeclaEnv(ins...); err != nil {
			// Meio par enviado deixaria a tecla apertada: solta.
			if got%2 == 1 {
				phTeclaEnv(ins[got], ins[got])
			}
			return fmt.Errorf("parei depois de %d caracteres: %w", n, err)
		}
		n++
		time.Sleep(6 * time.Millisecond)
	}
	return nil
}

var phNomesTecla = map[string]struct {
	vk  uint16
	ext bool
}{
	"ctrl": {0x11, false}, "control": {0x11, false}, "alt": {0x12, false}, "option": {0x12, false}, "shift": {vkShift, false},
	"super": {vkLWin, true}, "win": {vkLWin, true}, "cmd": {vkLWin, true}, "meta": {vkLWin, true},
	"enter": {vkReturn, false}, "return": {vkReturn, false}, "esc": {0x1B, false}, "escape": {0x1B, false},
	"tab": {vkTab, false}, "space": {0x20, false}, "backspace": {0x08, false},
	"delete": {0x2E, true}, "del": {0x2E, true}, "insert": {0x2D, true},
	"up": {0x26, true}, "down": {0x28, true}, "left": {0x25, true}, "right": {0x27, true},
	"pageup": {0x21, true}, "pagedown": {0x22, true}, "home": {0x24, true}, "end": {0x23, true},
}

type phTecla struct {
	vk  uint16
	ext bool
}

func (t phTecla) in(subida bool) input {
	scan, _, _ := procMapVirtualKeyW.Call(uintptr(t.vk), 0)
	var f uint32
	if t.ext {
		f |= keyeventfExtended
	}
	if subida {
		f |= keyeventfKeyUp
	}
	return phTeclaIn(t.vk, uint16(scan), f)
}

// phResolverCombo traduz "ctrl+shift+a" em teclas virtuais, na ordem.
func phResolverCombo(combo string) ([]phTecla, error) {
	var ts []phTecla
	for _, p := range strings.Split(strings.ReplaceAll(combo, " ", ""), "+") {
		if p == "" {
			continue
		}
		l := strings.ToLower(p)
		if k, ok := phNomesTecla[l]; ok {
			ts = append(ts, phTecla{k.vk, k.ext})
			continue
		}
		if len(l) >= 2 && l[0] == 'f' {
			var n int
			if _, err := fmt.Sscanf(l[1:], "%d", &n); err == nil && n >= 1 && n <= 24 && fmt.Sprint(n) == l[1:] {
				ts = append(ts, phTecla{uint16(0x70 + n - 1), false})
				continue
			}
		}
		r := []rune(p)
		if len(r) != 1 {
			return nil, fmt.Errorf("tecla desconhecida: %q", p)
		}
		v, _, _ := procVkKeyScanW.Call(uintptr(r[0]))
		if int16(v) == -1 {
			return nil, fmt.Errorf("a tecla %q não existe no teclado atual", p)
		}
		est := (v >> 8) & 0xFF
		if est&^1 != 0 {
			return nil, fmt.Errorf("a tecla %q exige Ctrl/Alt (AltGr) no teclado atual; não suportado", p)
		}
		if est&1 != 0 {
			ts = append(ts, phTecla{vkShift, false})
		}
		ts = append(ts, phTecla{uint16(v & 0xFF), false})
	}
	if len(ts) == 0 {
		return nil, errors.New("combinação vazia")
	}
	return ts, nil
}

func (h *HostWindows) Teclas(combo string) error {
	ts, err := phResolverCombo(combo)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.preparar(); err != nil {
		return err
	}
	if _, err := h.conferirFoco(); err != nil {
		return err
	}
	apertadas := 0
	soltarTodas := func() error {
		var erro error
		for ; apertadas > 0; apertadas-- {
			ok := false
			for i := 0; i < 5 && !ok; i++ {
				if _, e := phTeclaEnv(ts[apertadas-1].in(true)); e != nil {
					erro = e
					time.Sleep(20 * time.Millisecond)
				} else {
					ok, erro = true, nil
				}
			}
			if !ok {
				return fmt.Errorf("uma tecla pode ter ficado apertada: %w", erro)
			}
		}
		return nil
	}
	for _, t := range ts {
		if _, err := phTeclaEnv(t.in(false)); err != nil {
			return errors.Join(err, soltarTodas())
		}
		apertadas++
	}
	time.Sleep(30 * time.Millisecond)
	return soltarTodas()
}
