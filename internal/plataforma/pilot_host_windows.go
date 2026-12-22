//go:build windows

package plataforma

import (
	"errors"
	"fmt"
	"image"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// HostWindows implementa host.Host no Windows sem cgo: captura com GDI
// (BitBlt SRCCOPY, sem CAPTUREBLT), entrada com SendInput (cada evento carrega
// phMarca, então o hook que observa o usuário descarta o que o Pilot
// injeta), observação do usuário com WH_KEYBOARD_LL/WH_MOUSE_LL e overlay
// numa janela em camadas (WS_EX_LAYERED|TRANSPARENT|NOACTIVATE) por cima da
// tela principal.
//
// Limites que o host assume e não disfarça:
//   - só a tela principal; outros monitores não são vistos nem tocados;
//   - só a sessão interativa (WinSta0, sessão != 0) com o desktop "Default":
//     SSH, serviço, tela bloqueada, UAC e logon recusam em vez de fingir;
//   - sem privilégio de administrador o Pilot não age em janelas elevadas
//     (o UIPI descarta a entrada sem avisar; o host recusa antes);
//   - conteúdo protegido contra captura (DRM) pode vir preto.
type HostWindows struct {
	w, h    int
	pid     uint32
	elevado bool

	mu sync.Mutex // serializa captura e injeção

	ov  *phOverlay
	ent *phEntrada

	fecha sync.Once
}

var _ host.Host = (*HostWindows)(nil)

// NovoHost abre o host do Pilot. Falha com mensagem clara fora da sessão
// gráfica interativa.
func NovoHost() (host.Host, error) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		return nil, errors.New("o Pilot só controla o Windows de 64 bits")
	}
	if err := phContextoInterativo(); err != nil {
		return nil, err
	}
	if err := phDPI(); err != nil {
		return nil, err
	}
	w, h := int(getSystemMetric(smCxScreen)), int(getSystemMetric(smCyScreen))
	if w <= 0 || h <= 0 {
		return nil, errors.New("não consegui medir a tela principal")
	}
	hw := &HostWindows{w: w, h: h, pid: windows.GetCurrentProcessId(), elevado: windows.GetCurrentProcessToken().IsElevated()}
	var err error
	if hw.ent, err = phNovaEntrada(); err != nil {
		return nil, fmt.Errorf("não consegui observar o teclado e o mouse do usuário (sem isso o Pilot não age): %w", err)
	}
	if hw.ov, err = phNovoOverlay(w, h); err != nil {
		hw.ent.Fechar()
		return nil, err
	}
	return hw, nil
}

// AppEmFoco diz qual app está em primeiro plano (host.AppFrontal).
func (h *HostWindows) AppEmFoco() (string, string, error) { return appEmFocoAtual() }

func (h *HostWindows) Fechar() {
	h.fecha.Do(func() {
		h.ent.Fechar()
		h.ov.Fechar()
	})
}

func (h *HostWindows) Tamanho() (int, int) { return h.w, h.h }

func (h *HostWindows) Cursor(x, y int, v bool)       { h.ov.Cursor(x, y, v) }
func (h *HostWindows) Marcar(m host.Marca)           { h.ov.Marcar(m) }
func (h *HostWindows) Limpar()                       { h.ov.Limpar() }
func (h *HostWindows) Barra(e host.Estado, t string) { h.ov.Barra(e, t) }
func (h *HostWindows) Eventos() <-chan host.Evento   { return h.ent.ch }

var _ host.Painel = (*HostWindows)(nil)

// semControles é o canal do host sem painel (nunca entrega nada).
var semControles = make(chan host.Controle)

func (h *HostWindows) Controles() <-chan host.Controle {
	if p := h.ov.painel.Load(); p != nil {
		return p.ctl
	}
	return semControles
}

func (h *HostWindows) Balao(chave, texto string) { h.ov.Balao(chave, texto) }

func (h *HostWindows) Silenciado(mudo bool) {
	if p := h.ov.painel.Load(); p != nil {
		p.Silenciado(mudo)
	}
}

// Gravando acende ou apaga o ponto vermelho de gravação do painel.
func (h *HostWindows) Gravando(ligado bool) {
	if p := h.ov.painel.Load(); p != nil {
		p.Gravando(ligado)
	}
}

var (
	_ host.PainelTitulo = (*HostWindows)(nil)
	_ host.PainelRitmo  = (*HostWindows)(nil)
)

// Titulo põe na pílula o título da tarefa em curso ("" tira).
func (h *HostWindows) Titulo(t string) {
	if p := h.ov.painel.Load(); p != nil {
		p.Titulo(t)
	}
}

// Ritmo mostra a velocidade em uso no botão de velocidade do painel.
func (h *HostWindows) Ritmo(barras int, _ string) {
	if p := h.ov.painel.Load(); p != nil {
		p.Ritmo(barras)
	}
}

// PosicaoPainel diz onde o painel está na tela, para a gravação desenhá-lo
// nos quadros (a janela dele é excluída da captura).
func (h *HostWindows) PosicaoPainel() (x, y, w, alt int, ok bool) {
	p := h.ov.painel.Load()
	if p == nil {
		return 0, 0, 0, 0, false
	}
	rc, _, vis := p.Posicao()
	if !vis || rc.R <= rc.L || rc.B <= rc.T {
		return 0, 0, 0, 0, false
	}
	return int(rc.L), int(rc.T), int(rc.R - rc.L), int(rc.B - rc.T), true
}

// ---------------------------------------------------------------- contexto

const (
	smCxScreen = 0
	smCyScreen = 1

	uoiName            = 2
	desktopReadObjects = 0x0001
)

var (
	procGetProcessWindowStation        = user32.NewProc("GetProcessWindowStation")
	procGetUserObjectInformationW      = user32.NewProc("GetUserObjectInformationW")
	procOpenInputDesktop               = user32.NewProc("OpenInputDesktop")
	procCloseDesktop                   = user32.NewProc("CloseDesktop")
	procSetProcessDpiAwarenessContext  = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetThreadDpiAwarenessContext   = user32.NewProc("GetThreadDpiAwarenessContext")
	procGetAwarenessFromDpiAwareContxt = user32.NewProc("GetAwarenessFromDpiAwarenessContext")
	procSetProcessDPIAware             = user32.NewProc("SetProcessDPIAware")
)

// phNomeObjeto devolve o nome de uma window station ou desktop.
func phNomeObjeto(h uintptr) (string, error) {
	var buf [256]uint16
	var need uint32
	r, _, err := procGetUserObjectInformationW.Call(h, uoiName, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&need)))
	if r == 0 {
		return "", win32Error(err)
	}
	return windows.UTF16ToString(buf[:]), nil
}

// phDesktopDeEntrada confere que o desktop que recebe a entrada agora é o
// "Default": tela bloqueada, UAC e logon trocam para um desktop seguro onde
// nem a captura nem a entrada do Pilot valem.
func phDesktopDeEntrada() error {
	d, _, err := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if d == 0 {
		return fmt.Errorf("a tela está bloqueada ou em um diálogo de segurança (UAC/logon): %w", win32Error(err))
	}
	defer procCloseDesktop.Call(d)
	nome, err := phNomeObjeto(d)
	if err != nil {
		return fmt.Errorf("não consegui identificar o desktop ativo: %w", err)
	}
	if !strings.EqualFold(nome, "Default") {
		return fmt.Errorf("o desktop ativo é %q, não o da área de trabalho", nome)
	}
	return nil
}

// phContextoInterativo recusa SSH/serviço (sessão 0 ou window station que
// não é WinSta0) e desktop seguro.
func phContextoInterativo() error {
	var sess uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sess); err != nil {
		return fmt.Errorf("não consegui descobrir a sessão do Windows: %w", err)
	}
	if sess == 0 {
		return errors.New("sem sessão gráfica: o Pilot não funciona na sessão 0 (serviço ou SSH); rode dentro da sessão do usuário na tela")
	}
	ws, _, _ := procGetProcessWindowStation.Call()
	if ws == 0 {
		return errors.New("sem window station: o Pilot precisa rodar dentro da sessão gráfica do usuário")
	}
	nome, err := phNomeObjeto(ws)
	if err != nil || !strings.EqualFold(nome, "WinSta0") {
		return fmt.Errorf("window station %q não é a interativa (WinSta0): o Pilot precisa rodar na sessão gráfica do usuário", nome)
	}
	return phDesktopDeEntrada()
}

// phDPI deixa o processo ciente de DPI. Sem isso o Windows virtualiza as
// coordenadas e a captura, o clique e o overlay deixam de coincidir em telas
// com escala diferente de 100%.
func phDPI() error {
	if procSetProcessDpiAwarenessContext.Find() == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4. Falha (ignorada)
		// quando o processo já definiu a consciência de DPI.
		procSetProcessDpiAwarenessContext.Call(^uintptr(3))
	} else if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
	if procGetThreadDpiAwarenessContext.Find() == nil && procGetAwarenessFromDpiAwareContxt.Find() == nil {
		ctx, _, _ := procGetThreadDpiAwarenessContext.Call()
		a, _, _ := procGetAwarenessFromDpiAwareContxt.Call(ctx)
		if a == 0 {
			return errors.New("o processo não está ciente de DPI; as coordenadas ficariam erradas em telas com escala acima de 100%")
		}
	}
	return nil
}

// verificarContexto roda antes de cada captura e de cada injeção.
func (h *HostWindows) verificarContexto() error {
	if err := phDesktopDeEntrada(); err != nil {
		return err
	}
	if w, hh := int(getSystemMetric(smCxScreen)), int(getSystemMetric(smCyScreen)); w != h.w || hh != h.h {
		return fmt.Errorf("a resolução mudou (%dx%d para %dx%d); feche e abra o Pilot de novo", h.w, h.h, w, hh)
	}
	return nil
}

// ---------------------------------------------------------------- captura

var (
	procGetDC      = user32.NewProc("GetDC")
	procReleaseDC  = user32.NewProc("ReleaseDC")
	procBitBlt     = gdi32.NewProc("BitBlt")
	procGetCurPos  = user32.NewProc("GetCursorPos")
	procSetCurPos  = user32.NewProc("SetCursorPos")
	srcCopyCapture = uintptr(0x00CC0020) // SRCCOPY sem CAPTUREBLT: janelas em camadas (o overlay do Pilot) ficam fora da captura
)

func (h *HostWindows) Capturar() (*image.RGBA, error) {
	if err := h.verificarContexto(); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return phCapturarTela(h.w, h.h)
}

func phCapturarTela(w, hh int) (*image.RGBA, error) {
	sdc, _, err := procGetDC.Call(0)
	if sdc == 0 {
		return nil, fmt.Errorf("GetDC: %w", win32Error(err))
	}
	defer procReleaseDC.Call(0, sdc)
	mdc, _, err := procCreateCompatibleDC.Call(sdc)
	if mdc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC: %w", win32Error(err))
	}
	defer procDeleteDC.Call(mdc)
	bi := bitmapInfo{Header: bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(w), Height: -int32(hh),
		Planes: 1, BitCount: 32, Compression: biRgb, SizeImage: uint32(w * hh * 4)}}
	var bits unsafe.Pointer
	bmp, _, err := procCreateDIBSection.Call(sdc, uintptr(unsafe.Pointer(&bi)), dibRgbColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	runtime.KeepAlive(&bi)
	if bmp == 0 || bits == nil {
		return nil, fmt.Errorf("CreateDIBSection: %w", win32Error(err))
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(mdc, bmp)
	if old == 0 || old == ^uintptr(0) {
		return nil, errors.New("SelectObject falhou")
	}
	defer procSelectObject.Call(mdc, old)
	if r, _, err := procBitBlt.Call(mdc, 0, 0, uintptr(w), uintptr(hh), sdc, 0, 0, srcCopyCapture); r == 0 {
		return nil, fmt.Errorf("BitBlt: %w", win32Error(err))
	}
	img := image.NewRGBA(image.Rect(0, 0, w, hh))
	if !phBGRAparaRGBA(img.Pix, unsafe.Slice((*byte)(bits), w*hh*4)) {
		return nil, errors.New("a captura veio toda preta: tela bloqueada, desligada ou protegida contra captura")
	}
	return img, nil
}

// phBGRAparaRGBA converte e diz se algum pixel não é preto.
func phBGRAparaRGBA(dst, src []byte) bool {
	algum := byte(0)
	for i := 0; i+3 < len(src) && i+3 < len(dst); i += 4 {
		b, g, r := src[i], src[i+1], src[i+2]
		dst[i], dst[i+1], dst[i+2], dst[i+3] = r, g, b, 255
		algum |= b | g | r
	}
	return algum != 0
}

func (h *HostWindows) Ponteiro() (int, int, error) {
	var p point
	if r, _, err := procGetCurPos.Call(uintptr(unsafe.Pointer(&p))); r == 0 {
		return 0, 0, fmt.Errorf("GetCursorPos: %w", win32Error(err))
	}
	return int(p.X), int(p.Y), nil
}

// ---------------------------------------------------------------- abrir

func (h *HostWindows) Abrir(alvo string) error {
	alvo = strings.TrimSpace(alvo)
	if alvo == "" {
		return errors.New("nada para abrir")
	}
	arquivo, args := alvo, ""
	if _, err := os.Stat(alvo); err != nil && !strings.Contains(alvo, "://") && !strings.HasPrefix(alvo, "mailto:") {
		arquivo, args = phSepararComando(alvo)
	}
	// ShellExecute precisa de COM numa thread fixa.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	verbo, _ := windows.UTF16PtrFromString("open")
	f, err := windows.UTF16PtrFromString(arquivo)
	if err != nil {
		return err
	}
	var a *uint16
	if args != "" {
		if a, err = windows.UTF16PtrFromString(args); err != nil {
			return err
		}
	}
	if err := windows.ShellExecute(0, verbo, f, a, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("não consegui abrir %q: %w", arquivo, err)
	}
	return nil
}

// phSepararComando separa "programa argumentos" respeitando aspas no começo.
func phSepararComando(s string) (string, string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		if i := strings.Index(s[1:], `"`); i >= 0 {
			return s[1 : 1+i], strings.TrimSpace(s[2+i:])
		}
	}
	if i := strings.IndexAny(s, " \t"); i > 0 {
		return s[:i], strings.TrimSpace(s[i+1:])
	}
	return s, ""
}
