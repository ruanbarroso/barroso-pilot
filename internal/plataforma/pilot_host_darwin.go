//go:build darwin

package plataforma

import (
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// HostMac implementa host.Host no macOS sem cgo:
//   - captura da tela principal com CGDisplayCreateImage (Gravação de Tela);
//   - mouse e teclado com CGEventPost (Acessibilidade), sempre marcados com
//     macEventTag para o observador do usuário os ignorar;
//   - observação do usuário com CGEventTap listen-only (Monitoramento de
//     Entrada), numa thread própria;
//   - overlay com uma NSWindow transparente que ignora o mouse, desenhada com
//     CALayers e mantida na thread principal do AppKit.
//
// Só a tela principal é controlada. NovoHost falha, em vez de degradar, se a
// sessão gráfica não está ativa e desbloqueada ou se faltar qualquer uma das
// três permissões: sem elas o usuário não teria como ver nem interromper o
// agente, ou as ações iriam para o lugar errado (ex.: tela de login).
type HostMac struct {
	mu      sync.Mutex // serializa captura e entrada sintética
	display uint32
	w, h    int     // pixels da captura
	escala  float64 // pixels por ponto
	fechado sync.Once
	ov      *overlayMac
	ent     *entradaMac
	literal bool // BP_MAC_CTRL_LITERAL: não traduz Ctrl+letra para Command+letra
}

const (
	quartzCorePath       = "/System/Library/Frameworks/QuartzCore.framework/QuartzCore"
	envNaoPedirPermissao = "BP_MAC_NAO_PEDIR_PERMISSAO" // diagnóstico: não abre os diálogos do TCC
	envCtrlLiteral       = "BP_MAC_CTRL_LITERAL"        // não traduz Ctrl+letra para Command+letra
	macCliqueEstado      = 1                            // kCGMouseEventClickState
	macKeyAutorepeat     = 8                            // kCGKeyboardEventAutorepeat
	macCFEncodingUTF8    = 0x08000100
)

var (
	hostMacOnce sync.Once
	hostMacErr  error

	hmMainDisplay       func() uint32
	hmDisplayBounds     func(uint32) macRect
	hmDisplayCreateImg  func(uint32) uintptr // nil se o macOS removeu o símbolo
	hmImgWidth          func(uintptr) uintptr
	hmImgHeight         func(uintptr) uintptr
	hmImgBytesPerRow    func(uintptr) uintptr
	hmImgBitsPerPixel   func(uintptr) uintptr
	hmImgBitmapInfo     func(uintptr) uint32
	hmImgProvider       func(uintptr) uintptr
	hmProviderCopyData  func(uintptr) uintptr
	hmDataBytePtr       func(uintptr) uintptr
	hmDataLength        func(uintptr) int64
	hmPreflightScreen   func() bool
	hmRequestScreen     func() bool
	hmEventCreate       func(uintptr) uintptr
	hmEventLocation     func(uintptr) macPoint
	hmEventCreateMouse  func(uintptr, uint32, macPoint, uint32) uintptr
	hmEventCreateScroll func(uintptr, uint32, uint32, int32, int32, int32) uintptr
	hmSessionDict       func() uintptr
	hmDictGetValue      func(uintptr, uintptr) uintptr
	hmBooleanValue      func(uintptr) bool
	hmStringCreate      func(uintptr, string, uint32) uintptr
	hmRunLoopRunInMode  func(uintptr, float64, bool) int32
)

func initHostMac() error {
	hostMacOnce.Do(func() {
		if hostMacErr = initEventos(); hostMacErr != nil {
			return
		}
		if hostMacErr = initTecladoRuntime(); hostMacErr != nil {
			return
		}
		for _, e := range []struct {
			framework, name string
			fn              any
		}{
			{coreGraphicsPath, "CGMainDisplayID", &hmMainDisplay},
			{coreGraphicsPath, "CGDisplayBounds", &hmDisplayBounds},
			{coreGraphicsPath, "CGImageGetWidth", &hmImgWidth},
			{coreGraphicsPath, "CGImageGetHeight", &hmImgHeight},
			{coreGraphicsPath, "CGImageGetBytesPerRow", &hmImgBytesPerRow},
			{coreGraphicsPath, "CGImageGetBitsPerPixel", &hmImgBitsPerPixel},
			{coreGraphicsPath, "CGImageGetBitmapInfo", &hmImgBitmapInfo},
			{coreGraphicsPath, "CGImageGetDataProvider", &hmImgProvider},
			{coreGraphicsPath, "CGDataProviderCopyData", &hmProviderCopyData},
			{coreFoundationPath, "CFDataGetBytePtr", &hmDataBytePtr},
			{coreFoundationPath, "CFDataGetLength", &hmDataLength},
			{coreGraphicsPath, "CGEventTapIsEnabled", &hmTapEnabled},
			{coreGraphicsPath, "CGPreflightScreenCaptureAccess", &hmPreflightScreen},
			{coreGraphicsPath, "CGRequestScreenCaptureAccess", &hmRequestScreen},
			{coreGraphicsPath, "CGEventCreate", &hmEventCreate},
			{coreGraphicsPath, "CGEventGetLocation", &hmEventLocation},
			{coreGraphicsPath, "CGEventCreateMouseEvent", &hmEventCreateMouse},
			{coreGraphicsPath, "CGEventCreateScrollWheelEvent2", &hmEventCreateScroll},
			{coreGraphicsPath, "CGSessionCopyCurrentDictionary", &hmSessionDict},
			{coreFoundationPath, "CFDictionaryGetValue", &hmDictGetValue},
			{coreFoundationPath, "CFBooleanGetValue", &hmBooleanValue},
			{coreFoundationPath, "CFStringCreateWithCString", &hmStringCreate},
			{coreFoundationPath, "CFRunLoopRunInMode", &hmRunLoopRunInMode},
		} {
			if hostMacErr = registerDarwinSymbol(e.framework, e.name, e.fn); hostMacErr != nil {
				return
			}
		}
		// Deprecado e fora do SDK mais novo: se o símbolo sumir, a captura falha com mensagem clara.
		_ = registerDarwinSymbol(coreGraphicsPath, "CGDisplayCreateImage", &hmDisplayCreateImg)
	})
	return hostMacErr
}

// sessaoGraficaMac confirma que há sessão gráfica do usuário no console e que
// a tela não está bloqueada. Roda antes de qualquer toque no AppKit (sem
// WindowServer, como num SSH puro, o AppKit aborta o processo) e antes de
// cada ação (na tela de login, teclas iriam para o campo de senha).
func sessaoGraficaMac() error {
	d := hmSessionDict()
	if d == 0 {
		return errors.New("este processo não está numa sessão gráfica do macOS (SSH ou serviço em segundo plano); abra o Pilot pelo app, na sessão do usuário")
	}
	defer cfReleaseRef(d)
	chave := func(nome string) uintptr {
		s := hmStringCreate(cfAllocatorDefaultForTeclado(), nome, macCFEncodingUTF8)
		return s
	}
	k := chave("kCGSSessionOnConsoleKey")
	defer cfReleaseRef(k)
	if v := hmDictGetValue(d, k); v == 0 || !hmBooleanValue(v) {
		return errors.New("a sessão do usuário não está ativa no console (troca rápida de usuário?); o Pilot não age em segundo plano")
	}
	k2 := chave("CGSSessionScreenIsLocked")
	defer cfReleaseRef(k2)
	if v := hmDictGetValue(d, k2); v != 0 && hmBooleanValue(v) {
		return errors.New("a tela está bloqueada; o Pilot não age na tela de bloqueio")
	}
	return nil
}

// permissoesMac lista TODAS as permissões que faltam (uma mensagem só).
func permissoesMac(pedir bool) error {
	var falta []string
	if !hmPreflightScreen() && !(pedir && hmRequestScreen()) {
		falta = append(falta, "Gravação de Tela e Áudio do Sistema")
	}
	if !cgPreflightPost() && !(pedir && cgRequestPost()) {
		falta = append(falta, "Acessibilidade")
	}
	if !cgPreflightListen() && !(pedir && cgRequestListen()) {
		falta = append(falta, "Monitoramento de Entrada")
	}
	if len(falta) == 0 {
		return nil
	}
	return fmt.Errorf("o macOS ainda não autorizou este programa em Ajustes do Sistema > Privacidade e Segurança: %s. Libere, reabra o Pilot e tente de novo (a permissão vale para este executável e some quando ele é trocado)", strings.Join(falta, ", "))
}

// NovoHost abre o host do Pilot no macOS. Falha com mensagem clara se a
// sessão, as permissões ou o loop principal do app não permitem agir com
// segurança.
func NovoHost() (host.Host, error) {
	if err := initHostMac(); err != nil {
		return nil, err
	}
	if err := sessaoGraficaMac(); err != nil {
		return nil, err
	}
	pedir := os.Getenv(envNaoPedirPermissao) == ""
	if err := permissoesMac(pedir); err != nil {
		return nil, err
	}
	if hmDisplayCreateImg == nil {
		return nil, errors.New("esta versão do macOS não oferece CGDisplayCreateImage; a captura via ScreenCaptureKit ainda não foi implementada")
	}
	h := &HostMac{display: hmMainDisplay(), literal: os.Getenv(envCtrlLiteral) != ""}
	b := hmDisplayBounds(h.display)
	img, err := h.capturarBruto()
	if err != nil {
		return nil, fmt.Errorf("captura de teste falhou: %w", err)
	}
	h.w, h.h = img.Bounds().Dx(), img.Bounds().Dy()
	if h.escala, err = macEscalaOk(h.w, int(b.Size.Width)); err != nil {
		return nil, err
	}
	if h.ov, err = novoOverlayMac(h.escala); err != nil {
		return nil, err
	}
	if h.ent, err = novaEntradaMac(h.escala); err != nil {
		h.ov.Fechar()
		return nil, err
	}
	return h, nil
}

// AppEmFoco diz qual app está em primeiro plano (host.AppFrontal).
func (h *HostMac) AppEmFoco() (string, string, error) { return appEmFocoAtual() }

func (h *HostMac) Fechar() {
	h.fechado.Do(func() {
		h.ent.Fechar()
		h.ov.Fechar()
	})
}

func (h *HostMac) Tamanho() (int, int) { return h.w, h.h }

func (h *HostMac) Cursor(x, y int, v bool)       { h.ov.Cursor(x, y, v) }
func (h *HostMac) Marcar(m host.Marca)           { h.ov.Marcar(m) }
func (h *HostMac) Limpar()                       { h.ov.Limpar() }
func (h *HostMac) Barra(e host.Estado, t string) { h.ov.Barra(e, t) }
func (h *HostMac) Eventos() <-chan host.Evento   { return h.ent.ch }

// guardaCaptura e guardaEntrada rodam a cada chamada: o usuário pode revogar a
// permissão, bloquear a tela ou trocar de usuário com o Pilot aberto.
func (h *HostMac) guardaCaptura() error {
	if h.ent.parar.Load() {
		return errors.New("o host do Pilot já foi fechado")
	}
	if err := sessaoGraficaMac(); err != nil {
		return err
	}
	if !hmPreflightScreen() {
		return errors.New("sem permissão de Gravação de Tela (Ajustes do Sistema > Privacidade e Segurança)")
	}
	return nil
}

func (h *HostMac) guardaEntrada() error {
	if err := sessaoGraficaMac(); err != nil {
		return err
	}
	if err := h.ent.saudavel(); err != nil {
		return err
	}
	if !cgPreflightPost() {
		return errors.New("sem permissão de Acessibilidade para enviar mouse e teclado (Ajustes do Sistema > Privacidade e Segurança)")
	}
	return nil
}

// ---------------------------------------------------------------- captura

func (h *HostMac) Capturar() (*image.RGBA, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaCaptura(); err != nil {
		return nil, err
	}
	img, err := h.capturarBruto()
	if err != nil {
		return nil, err
	}
	return macRedimensionar(img, h.w, h.h), nil
}

func (h *HostMac) capturarBruto() (*image.RGBA, error) {
	img := hmDisplayCreateImg(h.display)
	if img == 0 {
		return nil, errors.New("CGDisplayCreateImage não devolveu imagem (permissão de Gravação de Tela ou tela indisponível)")
	}
	defer cfReleaseRef(img)
	w, hh := int(hmImgWidth(img)), int(hmImgHeight(img))
	bpr := int(hmImgBytesPerRow(img))
	fmtPx, err := macFormatoDeBitmapInfo(hmImgBitmapInfo(img), int(hmImgBitsPerPixel(img)))
	if err != nil {
		return nil, err
	}
	data := hmProviderCopyData(hmImgProvider(img))
	if data == 0 {
		return nil, errors.New("CGDataProviderCopyData falhou")
	}
	defer cfReleaseRef(data)
	n := int(hmDataLength(data))
	p := hmDataBytePtr(data)
	if p == 0 || n <= 0 {
		return nil, errors.New("a captura veio sem dados")
	}
	return macConverterPixels(unsafe.Slice((*byte)(cPointer(p)), n), w, hh, bpr, fmtPx)
}

// ---------------------------------------------------------------- entrada

func (h *HostMac) Ponteiro() (int, int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ponteiro()
}

func (h *HostMac) ponteiro() (int, int, error) {
	ev := hmEventCreate(0)
	if ev == 0 {
		return 0, 0, errors.New("CGEventCreate falhou")
	}
	defer cfReleaseRef(ev)
	p := hmEventLocation(ev)
	return macParaPixels(p.X, h.escala), macParaPixels(p.Y, h.escala), nil
}

func (h *HostMac) ponto(x, y int) macPoint {
	return macPoint{macParaPontos(x, h.escala, h.w), macParaPontos(y, h.escala, h.h)}
}

func (h *HostMac) postarMouse(tipo uint32, x, y int, botao uint32, clique int64) error {
	ev := hmEventCreateMouse(0, tipo, h.ponto(x, y), botao)
	if ev == 0 {
		return errors.New("CGEventCreateMouseEvent falhou")
	}
	defer cgEventRelease(ev)
	if clique > 0 {
		cgEventSetInt(ev, macCliqueEstado, clique)
	}
	cgEventSetInt(ev, cgEventSourceUserData, macEventTag)
	cgEventPost(cgPostEventToSession, ev)
	return nil
}

// mover leva o ponteiro a x,y em passos, como uma mão. tipo é mouseMoved ou
// o "dragged" do botão apertado.
func (h *HostMac) mover(x, y int, tipo, botao uint32) error {
	x0, y0, err := h.ponteiro()
	if err != nil {
		x0, y0 = x, y
	}
	for _, p := range macCaminho(x0, y0, x, y) {
		if err := h.postarMouse(tipo, p[0], p[1], botao, 0); err != nil {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

const (
	macMouseMoved   = 5
	macMouseLDown   = 1
	macMouseLUp     = 2
	macMouseLDrag   = 6
	macMouseRDown   = 3
	macMouseRUp     = 4
	macMouseRDrag   = 7
	macMouseODown   = 25
	macMouseOUp     = 26
	macMouseODrag   = 27
	macScrollLinhas = 1 // kCGScrollEventUnitLine
)

func tiposBotaoMac(b host.Botao) (desce, sobe, arrasta, num uint32) {
	switch b {
	case host.Direito:
		return macMouseRDown, macMouseRUp, macMouseRDrag, 1
	case host.Meio:
		return macMouseODown, macMouseOUp, macMouseODrag, 2
	}
	return macMouseLDown, macMouseLUp, macMouseLDrag, 0
}

func (h *HostMac) Mover(x, y int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaEntrada(); err != nil {
		return err
	}
	return h.mover(x, y, macMouseMoved, 0)
}

func (h *HostMac) Clicar(x, y int, b host.Botao, vezes int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaEntrada(); err != nil {
		return err
	}
	if vezes < 1 {
		vezes = 1
	}
	if err := h.mover(x, y, macMouseMoved, 0); err != nil {
		return err
	}
	time.Sleep(40 * time.Millisecond)
	desce, sobe, _, num := tiposBotaoMac(b)
	for i := 1; i <= vezes; i++ {
		if err := h.postarMouse(desce, x, y, num, int64(i)); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
		if err := h.postarMouse(sobe, x, y, num, int64(i)); err != nil {
			return err
		}
		if i < vezes {
			time.Sleep(60 * time.Millisecond)
		}
	}
	return nil
}

func (h *HostMac) Arrastar(x1, y1, x2, y2 int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaEntrada(); err != nil {
		return err
	}
	if err := h.mover(x1, y1, macMouseMoved, 0); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	if err := h.postarMouse(macMouseLDown, x1, y1, 0, 1); err != nil {
		return err
	}
	// Daqui em diante o botão está apertado: qualquer falha ainda solta o botão.
	defer func() { _ = h.postarMouse(macMouseLUp, x2, y2, 0, 1) }()
	time.Sleep(60 * time.Millisecond)
	if err := h.mover(x2, y2, macMouseLDrag, 0); err != nil {
		return err
	}
	time.Sleep(60 * time.Millisecond)
	return nil
}

func (h *HostMac) Rolar(x, y, dx, dy int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaEntrada(); err != nil {
		return err
	}
	if err := h.mover(x, y, macMouseMoved, 0); err != nil {
		return err
	}
	roda := func(n int, vertical bool) error {
		sinal := int32(1)
		if n < 0 {
			n, sinal = -n, -1
		}
		for i := 0; i < n; i++ {
			// Quartz: wheel1 > 0 rola para cima e wheel2 > 0 para a esquerda
			// no nível do evento; o contrato do host é dy > 0 = descer e
			// dx > 0 = direita, daí o sinal invertido no vertical.
			var v1, v2 int32
			if vertical {
				v1 = -sinal
			} else {
				v2 = -sinal
			}
			ev := hmEventCreateScroll(0, macScrollLinhas, 2, v1, v2, 0)
			if ev == 0 {
				return errors.New("CGEventCreateScrollWheelEvent2 falhou")
			}
			cgEventSetInt(ev, cgEventSourceUserData, macEventTag)
			cgEventPost(cgPostEventToSession, ev)
			cgEventRelease(ev)
			time.Sleep(15 * time.Millisecond)
		}
		return nil
	}
	if err := roda(dy, true); err != nil {
		return err
	}
	return roda(dx, false)
}

// modificadoresLivres recusa agir enquanto o usuário segura Ctrl/Option/
// Shift/Command (ex.: ainda com o atalho que abriu a sessão): as teclas
// sintéticas se misturariam com as físicas.
func modificadoresLivresMac() error {
	_, pend := esperarModificadoresSoltosMacDiagnostico(1500 * time.Millisecond)
	if len(pend) > 0 {
		return fmt.Errorf("o usuário está segurando %s; solte para o Pilot digitar", strings.Join(pend, "+"))
	}
	return nil
}

func (h *HostMac) Digitar(texto string) error {
	if texto == "" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaEntrada(); err != nil {
		return err
	}
	if err := modificadoresLivresMac(); err != nil {
		return err
	}
	for _, parte := range partesDigitacao(texto) {
		if parte == nil {
			if !postarTecla(0x24, true, 0) || !postarTecla(0x24, false, 0) {
				return errors.New("CGEventCreateKeyboardEvent falhou ao enviar Return")
			}
		} else if _, err := postarUnicode(parte); err != nil {
			return err
		}
		time.Sleep(6 * time.Millisecond)
	}
	return nil
}

func (h *HostMac) Teclas(combo string) error {
	c, err := macInterpretarCombo(combo)
	if err != nil {
		return err
	}
	if !h.literal {
		c = macAdaptarAtalhoPC(c)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.guardaEntrada(); err != nil {
		return err
	}
	if err := modificadoresLivresMac(); err != nil {
		return err
	}
	// Os modificadores sobem em qualquer saída, mesmo com erro no meio.
	var flags uint64
	descidos := 0
	defer func() {
		for i := descidos - 1; i >= 0; i-- {
			postarTecla(c.Modificadores[i], false, flagsAte(c, i))
		}
	}()
	for i, m := range c.Modificadores {
		flags = flagsAte(c, i+1)
		if !postarTecla(m, true, flags) {
			return errors.New("CGEventCreateKeyboardEvent falhou")
		}
		descidos = i + 1
	}
	time.Sleep(20 * time.Millisecond)
	if c.TemTecla {
		if !postarTecla(c.Tecla, true, c.Flags) {
			return errors.New("CGEventCreateKeyboardEvent falhou")
		}
		time.Sleep(30 * time.Millisecond)
		postarTecla(c.Tecla, false, c.Flags)
	}
	time.Sleep(20 * time.Millisecond)
	return nil
}

// flagsAte devolve as flags dos n primeiros modificadores da combinação.
func flagsAte(c macCombo, n int) uint64 {
	var f uint64
	for _, m := range c.Modificadores[:n] {
		f |= macFlagDoCodigo(m)
	}
	return f
}

func (h *HostMac) Abrir(alvo string) error {
	alvo = strings.TrimSpace(alvo)
	if alvo == "" {
		return errors.New("nada para abrir")
	}
	if strings.HasPrefix(alvo, "-") {
		return errors.New("alvo inválido")
	}
	if err := sessaoGraficaMac(); err != nil {
		return err
	}
	_, errArq := os.Stat(alvo)
	var cmd *exec.Cmd
	if strings.Contains(alvo, "://") || strings.HasPrefix(alvo, "mailto:") || errArq == nil {
		cmd = exec.Command("/usr/bin/open", "--", alvo)
	} else {
		cmd = exec.Command("/usr/bin/open", "-a", alvo)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("não consegui abrir %q: %s", alvo, strings.TrimSpace(string(out)))
	}
	return nil
}
