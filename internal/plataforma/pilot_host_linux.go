//go:build linux

package plataforma

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// HostLinux implementa host.Host em X11: captura com XGetImage, entrada com
// XTest, overlay com janela override-redirect + XShape e observação do
// usuário com XInput2 (eventos do dispositivo XTEST são descartados, então o
// que o Pilot injeta nunca conta como o usuário).
type HostLinux struct {
	dpy  uintptr
	root uintptr
	w, h int
	mu   sync.Mutex // serializa a conexão principal

	ov  *overlayX11
	ent *entradaX11
}

// NovoHost abre o host do Pilot. Falha com mensagem clara fora de X11.
func NovoHost() (host.Host, error) {
	if os.Getenv("DISPLAY") == "" {
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			return nil, errors.New("o Pilot ainda só controla sessões X11; no Linux Mint escolha Cinnamon (X11) no login")
		}
		return nil, errors.New("DISPLAY não definido: o Pilot precisa de uma sessão gráfica X11")
	}
	dpy, err := abrirX11Pilot()
	if err != nil {
		return nil, err
	}
	if x11p.fakeKey == nil {
		x11.closeDisplay(dpy)
		return nil, errors.New("falta a libXtst (pacote libxtst6) para o Pilot agir no computador")
	}
	h := &HostLinux{dpy: dpy, root: x11.defaultRootWindow(dpy)}
	sc := x11.defaultScreen(dpy)
	h.w, h.h = x11.displayWidth(dpy, sc), x11.displayHeight(dpy, sc)
	if h.ov, err = novoOverlayX11(); err != nil {
		x11.closeDisplay(dpy)
		return nil, err
	}
	if h.ent, err = novaEntradaX11(); err != nil {
		h.ov.Fechar()
		x11.closeDisplay(dpy)
		return nil, err
	}
	return h, nil
}

// AppEmFoco diz qual app está em primeiro plano (host.AppFrontal).
func (h *HostLinux) AppEmFoco() (string, string, error) { return appEmFocoAtual() }

func (h *HostLinux) Fechar() {
	h.ent.Fechar()
	h.ov.Fechar()
	h.mu.Lock()
	x11.closeDisplay(h.dpy)
	h.mu.Unlock()
}

func (h *HostLinux) Tamanho() (int, int) { return h.w, h.h }

// ---------------------------------------------------------------- overlay

func (h *HostLinux) Cursor(x, y int, v bool)       { h.ov.Cursor(x, y, v) }
func (h *HostLinux) Marcar(m host.Marca)           { h.ov.Marcar(m) }
func (h *HostLinux) Limpar()                       { h.ov.Limpar() }
func (h *HostLinux) Barra(e host.Estado, t string) { h.ov.Barra(e, t) }
func (h *HostLinux) Eventos() <-chan host.Evento   { return h.ent.ch }

// ---------------------------------------------------------------- captura

func (h *HostLinux) Capturar() (*image.RGBA, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	im := x11p.getImage(h.dpy, h.root, 0, 0, uint(h.w), uint(h.h), ^uint(0), 2)
	if im == 0 {
		return nil, errors.New("XGetImage falhou")
	}
	defer x11p.destroyImage(im)
	p := cPtr(im)
	w := int(*(*int32)(p))
	hh := int(*(*int32)(unsafe.Add(p, 4)))
	data := *(*uintptr)(unsafe.Add(p, 16))
	bpl := int(*(*int32)(unsafe.Add(p, 44)))
	bpp := int(*(*int32)(unsafe.Add(p, 48)))
	rm := *(*uint64)(unsafe.Add(p, 56))
	gm := *(*uint64)(unsafe.Add(p, 64))
	bm := *(*uint64)(unsafe.Add(p, 72))
	if bpp != 32 && bpp != 24 {
		return nil, fmt.Errorf("profundidade de cor %d bpp não suportada", bpp)
	}
	passo := bpp / 8
	shift := func(m uint64) uint {
		var s uint
		for m&1 == 0 && m != 0 {
			m >>= 1
			s++
		}
		return s
	}
	rs, gs, bs := shift(rm), shift(gm), shift(bm)
	src := unsafe.Slice((*byte)(cPtr(data)), bpl*hh)
	out := image.NewRGBA(image.Rect(0, 0, w, hh))
	for y := 0; y < hh; y++ {
		li := src[y*bpl : y*bpl+w*passo]
		o := out.Pix[y*out.Stride : y*out.Stride+w*4]
		for x := 0; x < w; x++ {
			var v uint32
			for k := 0; k < passo; k++ {
				v |= uint32(li[x*passo+k]) << (8 * uint(k))
			}
			o[4*x] = byte(uint64(v) & rm >> rs)
			o[4*x+1] = byte(uint64(v) & gm >> gs)
			o[4*x+2] = byte(uint64(v) & bm >> bs)
			o[4*x+3] = 255
		}
	}
	return out, nil
}

func (h *HostLinux) Ponteiro() (int, int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ponteiro()
}

func (h *HostLinux) ponteiro() (int, int, error) {
	var r, c uintptr
	var rx, ry, wx, wy, mask int32
	if x11p.queryPointer(h.dpy, h.root, unsafe.Pointer(&r), unsafe.Pointer(&c), unsafe.Pointer(&rx), unsafe.Pointer(&ry), unsafe.Pointer(&wx), unsafe.Pointer(&wy), unsafe.Pointer(&mask)) == 0 {
		return 0, 0, errors.New("XQueryPointer falhou")
	}
	return int(rx), int(ry), nil
}

// ---------------------------------------------------------------- entrada

func (h *HostLinux) sync() { x11.flush(h.dpy); x11p.sync(h.dpy, 0) }

// mover leva o ponteiro até x,y em passos, como uma mão: ~16 ms por passo.
func (h *HostLinux) mover(x, y int) {
	x0, y0, err := h.ponteiro()
	if err != nil {
		x0, y0 = x, y
	}
	d := math.Hypot(float64(x-x0), float64(y-y0))
	passos := int(d / 60)
	if passos > 14 {
		passos = 14
	}
	for i := 1; i < passos; i++ {
		t := float64(i) / float64(passos)
		t = t * t * (3 - 2*t) // suaviza começo e fim
		x11p.fakeMotion(h.dpy, -1, x0+int(float64(x-x0)*t), y0+int(float64(y-y0)*t), 0)
		h.sync()
		time.Sleep(10 * time.Millisecond)
	}
	x11p.fakeMotion(h.dpy, -1, x, y, 0)
	h.sync()
}

func (h *HostLinux) botao(n uint, desce bool) {
	v := 0
	if desce {
		v = 1
	}
	x11p.fakeButton(h.dpy, n, v, 0)
	h.sync()
}

func (h *HostLinux) Mover(x, y int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mover(x, y)
	return nil
}

func (h *HostLinux) Clicar(x, y int, b host.Botao, vezes int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mover(x, y)
	time.Sleep(40 * time.Millisecond)
	n := uint(1)
	switch b {
	case host.Meio:
		n = 2
	case host.Direito:
		n = 3
	}
	for i := 0; i < vezes; i++ {
		h.botao(n, true)
		time.Sleep(30 * time.Millisecond)
		h.botao(n, false)
		if i+1 < vezes {
			time.Sleep(60 * time.Millisecond)
		}
	}
	return nil
}

func (h *HostLinux) Arrastar(x1, y1, x2, y2 int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mover(x1, y1)
	time.Sleep(60 * time.Millisecond)
	h.botao(1, true)
	time.Sleep(60 * time.Millisecond)
	h.mover(x2, y2)
	time.Sleep(60 * time.Millisecond)
	h.botao(1, false)
	return nil
}

func (h *HostLinux) Rolar(x, y, dx, dy int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mover(x, y)
	roda := func(n int, cima, baixo uint) {
		b := baixo
		if n < 0 {
			b, n = cima, -n
		}
		for i := 0; i < n; i++ {
			h.botao(b, true)
			h.botao(b, false)
			time.Sleep(15 * time.Millisecond)
		}
	}
	roda(dy, 4, 5)
	roda(dx, 6, 7)
	return nil
}

// tecla pressiona (ou solta) um keycode.
func (h *HostLinux) tecla(kc byte, desce bool) {
	v := 0
	if desce {
		v = 1
	}
	x11p.fakeKey(h.dpy, uint(kc), v, 0)
}

func (h *HostLinux) keycode(nome string) (byte, bool, bool) {
	ks := x11p.stringToSym(x11CString(nome))
	if ks == 0 {
		return 0, false, false
	}
	kc := x11p.symToKeycode(h.dpy, ks)
	if kc == 0 {
		return 0, false, false
	}
	return kc, x11p.keycodeToSym(h.dpy, kc, 0) != ks, true
}

func (h *HostLinux) Digitar(texto string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	shift, _, _ := h.keycode("Shift_L")
	for _, r := range texto {
		nome := string(r)
		switch r {
		case '\n':
			nome = "Return"
		case '\t':
			nome = "Tab"
		case ' ':
			nome = "space"
		default:
			if r > 127 {
				nome = fmt.Sprintf("U%04X", r)
			} else {
				nome = nomeKeysymASCII(r)
			}
		}
		kc, comShift, ok := h.keycode(nome)
		if !ok {
			return h.digitarPorXdotool(texto)
		}
		if comShift {
			h.tecla(shift, true)
		}
		h.tecla(kc, true)
		h.tecla(kc, false)
		if comShift {
			h.tecla(shift, false)
		}
		h.sync()
		time.Sleep(6 * time.Millisecond)
	}
	return nil
}

func (h *HostLinux) digitarPorXdotool(texto string) error {
	if _, err := exec.LookPath("xdotool"); err != nil {
		return errors.New("o texto tem caracteres que o teclado atual não gera; instale xdotool para digitar")
	}
	cmd := exec.Command("xdotool", "type", "--clearmodifiers", "--delay", "8", "--file", "-")
	cmd.Stdin = strings.NewReader(texto)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New(strings.TrimSpace(err.Error() + ": " + string(out)))
	}
	return nil
}

func nomeKeysymASCII(r rune) string {
	nomes := map[rune]string{'!': "exclam", '"': "quotedbl", '#': "numbersign", '$': "dollar", '%': "percent", '&': "ampersand",
		'\'': "apostrophe", '(': "parenleft", ')': "parenright", '*': "asterisk", '+': "plus", ',': "comma", '-': "minus",
		'.': "period", '/': "slash", ':': "colon", ';': "semicolon", '<': "less", '=': "equal", '>': "greater", '?': "question",
		'@': "at", '[': "bracketleft", '\\': "backslash", ']': "bracketright", '^': "asciicircum", '_': "underscore",
		'`': "grave", '{': "braceleft", '|': "bar", '}': "braceright", '~': "asciitilde"}
	if n, ok := nomes[r]; ok {
		return n
	}
	return string(r)
}

var nomesTecla = map[string]string{
	"ctrl": "Control_L", "control": "Control_L", "alt": "Alt_L", "option": "Alt_L", "shift": "Shift_L",
	"super": "Super_L", "win": "Super_L", "cmd": "Super_L", "meta": "Super_L",
	"enter": "Return", "return": "Return", "esc": "Escape", "escape": "Escape", "tab": "Tab", "space": "space",
	"backspace": "BackSpace", "delete": "Delete", "del": "Delete", "up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"pageup": "Prior", "pagedown": "Next", "home": "Home", "end": "End", "insert": "Insert",
}

func (h *HostLinux) Teclas(combo string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var kcs []byte
	for _, p := range strings.Split(strings.ReplaceAll(combo, " ", ""), "+") {
		if p == "" {
			continue
		}
		nome := p
		if n, ok := nomesTecla[strings.ToLower(p)]; ok {
			nome = n
		} else if len(p) > 1 && (p[0] == 'f' || p[0] == 'F') {
			nome = "F" + p[1:]
		}
		kc, comShift, ok := h.keycode(nome)
		if !ok {
			kc, comShift, ok = h.keycode(strings.ToLower(nome))
		}
		if !ok {
			return fmt.Errorf("tecla desconhecida: %q", p)
		}
		if comShift {
			sh, _, _ := h.keycode("Shift_L")
			kcs = append(kcs, sh)
		}
		kcs = append(kcs, kc)
	}
	if len(kcs) == 0 {
		return errors.New("combinação vazia")
	}
	for _, k := range kcs {
		h.tecla(k, true)
	}
	h.sync()
	time.Sleep(30 * time.Millisecond)
	for i := len(kcs) - 1; i >= 0; i-- {
		h.tecla(kcs[i], false)
	}
	h.sync()
	return nil
}

func (h *HostLinux) Abrir(alvo string) error {
	alvo = strings.TrimSpace(alvo)
	if alvo == "" {
		return errors.New("nada para abrir")
	}
	var cmd *exec.Cmd
	_, errArq := os.Stat(alvo)
	switch {
	case strings.Contains(alvo, "://") || strings.HasPrefix(alvo, "mailto:") || errArq == nil:
		cmd = exec.Command("xdg-open", alvo)
	default:
		if p, err := exec.LookPath(strings.Fields(alvo)[0]); err == nil {
			cmd = exec.Command(p, strings.Fields(alvo)[1:]...)
		} else if _, err := exec.LookPath("gtk-launch"); err == nil {
			cmd = exec.Command("gtk-launch", alvo)
		} else {
			return fmt.Errorf("não achei o aplicativo %q", alvo)
		}
	}
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// ---------------------------------------------------------------- observar o usuário

type entradaX11 struct {
	ch     chan host.Evento
	fim    chan struct{}
	pronto chan error
	wg     sync.WaitGroup
}

const (
	xiRawButtonPress   = 15
	xiRawButtonRelease = 16
	xiRawMotion        = 17
	offRawSource       = 52
)

func novaEntradaX11() (*entradaX11, error) {
	e := &entradaX11{ch: make(chan host.Evento, 64), fim: make(chan struct{}), pronto: make(chan error, 1)}
	e.wg.Add(1)
	go e.laco()
	if err := <-e.pronto; err != nil {
		return nil, err
	}
	return e, nil
}

func (e *entradaX11) Fechar() {
	select {
	case <-e.fim:
		return
	default:
	}
	close(e.fim)
	e.wg.Wait()
}

func (e *entradaX11) emitir(ev host.Evento) {
	select {
	case e.ch <- ev:
	default:
	}
}

// idsXTest devolve os ids dos dispositivos "XTEST" (o que o Pilot injeta).
func idsXTest(dpy uintptr) map[int32]bool {
	ids := map[int32]bool{}
	var n int32
	info := x11p.queryDevice(dpy, 0 /* XIAllDevices */, unsafe.Pointer(&n))
	if info == 0 {
		return ids
	}
	defer x11p.freeDevInfo(info)
	base := cPtr(info)
	for i := 0; i < int(n); i++ {
		d := unsafe.Add(base, i*40)
		id := *(*int32)(d)
		namePtr := *(*uintptr)(unsafe.Add(d, 8))
		var nome []byte
		for p := unsafe.Pointer(cPtr(namePtr)); *(*byte)(p) != 0 && len(nome) < 128; p = unsafe.Add(p, 1) {
			nome = append(nome, *(*byte)(p))
		}
		if strings.Contains(string(nome), "XTEST") {
			ids[id] = true
		}
	}
	return ids
}

func nomeTecla(kc int32) string {
	switch kc {
	case 9:
		return "escape"
	case 36, 104:
		return "enter"
	case 37, 105, 50, 62, 64, 108, 133, 134, 66, 77, 203:
		return "modificador"
	}
	return "outra"
}

func (e *entradaX11) laco() {
	defer e.wg.Done()
	dpy, err := abrirX11Pilot()
	if err != nil {
		e.pronto <- err
		return
	}
	defer x11.closeDisplay(dpy)
	var opcode, evBase, errBase int32
	if x11.queryExtension(dpy, x11CString("XInputExtension"), unsafe.Pointer(&opcode), unsafe.Pointer(&evBase), unsafe.Pointer(&errBase)) == 0 {
		e.pronto <- errors.New("o servidor X11 não tem XInput2")
		return
	}
	major, minor := int32(2), int32(0)
	if x11.queryXI(dpy, unsafe.Pointer(&major), unsafe.Pointer(&minor)) != 0 {
		e.pronto <- errors.New("o servidor X11 não suporta XInput 2.0")
		return
	}
	mascara := []byte{0, 0, 0}
	for _, t := range []int{xiRawKeyPress, xiRawButtonPress, xiRawMotion} {
		mascara[t/8] |= 1 << (t % 8)
	}
	em := xiEventMask{deviceid: xiAllMasterDevs, maskLen: int32(len(mascara)), mask: &mascara[0]}
	root := x11.defaultRootWindow(dpy)
	if x11.selectXI(dpy, root, unsafe.Pointer(&em), 1) != 0 {
		e.pronto <- errors.New("XISelectEvents falhou")
		return
	}
	x11.flush(dpy)
	xtest := idsXTest(dpy)
	e.pronto <- nil

	fd := x11.connectionNumber(dpy)
	evento := make([]uint64, tamanhoXEvent/8)
	ev := unsafe.Pointer(&evento[0])
	var ultimoMov time.Time
	for {
		select {
		case <-e.fim:
			return
		default:
		}
		for x11.pending(dpy) > 0 {
			x11.nextEvent(dpy, ev)
			if *(*int32)(ev) != x11GenericEvent || *(*int32)(unsafe.Add(ev, offCookieExt)) != opcode || x11.getEventData(dpy, ev) == 0 {
				continue
			}
			tipo := *(*int32)(unsafe.Add(ev, offCookieEvtype))
			dados := cPtr(*(*uintptr)(unsafe.Add(ev, offCookieData)))
			if dados != nil {
				fonte := *(*int32)(unsafe.Add(dados, offRawSource))
				detalhe := *(*int32)(unsafe.Add(dados, offRawDetail))
				flags := *(*int32)(unsafe.Add(dados, offRawFlags))
				if !xtest[fonte] {
					switch tipo {
					case xiRawKeyPress:
						if flags&xiKeyRepeatFlag == 0 {
							e.emitir(host.Evento{Tipo: host.TeclaDesceu, Tecla: nomeTecla(detalhe)})
						}
					case xiRawButtonPress:
						if detalhe >= 4 && detalhe <= 7 {
							e.emitir(host.Evento{Tipo: host.Rolou})
						} else {
							e.emitir(host.Evento{Tipo: host.BotaoDesceu})
						}
					case xiRawMotion:
						if time.Since(ultimoMov) > 100*time.Millisecond {
							ultimoMov = time.Now()
							e.emitir(host.Evento{Tipo: host.Moveu})
						}
					}
				}
			}
			x11.freeEventData(dpy, ev)
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		_, _ = unix.Poll(fds, 100)
	}
}
