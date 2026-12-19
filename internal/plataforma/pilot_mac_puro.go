package plataforma

// Lógica do host do Pilot para macOS que não depende de APIs do sistema.
// Sem build tag de propósito: compila (e é testada) em qualquer SO.

import (
	"errors"
	"fmt"
	"image"
	"math"
	"strings"
	"unicode/utf8"
)

// Máscaras de flags do Quartz (CGEventFlags).
const (
	macFlagShift   = 1 << 17
	macFlagControl = 1 << 18
	macFlagOption  = 1 << 19
	macFlagCommand = 1 << 20
	macFlagFn      = 1 << 23 // kCGEventFlagMaskSecondaryFn: setas, Home, End, PgUp/PgDn
	macFlagNumPad  = 1 << 21 // kCGEventFlagMaskNumericPad: setas
	macFlagsModif  = macFlagShift | macFlagControl | macFlagOption | macFlagCommand
)

type macModificador struct {
	codigo uint16
	flag   uint64
}

var macModificadores = map[string]macModificador{
	"ctrl": {0x3B, macFlagControl}, "control": {0x3B, macFlagControl},
	"alt": {0x3A, macFlagOption}, "option": {0x3A, macFlagOption}, "opt": {0x3A, macFlagOption},
	"shift": {0x38, macFlagShift},
	// No macOS o equivalente de super/win/meta é Command.
	"cmd": {0x37, macFlagCommand}, "command": {0x37, macFlagCommand},
	"super": {0x37, macFlagCommand}, "win": {0x37, macFlagCommand}, "meta": {0x37, macFlagCommand},
}

type macTecla struct {
	codigo uint16
	flags  uint64 // flags que o sistema acrescenta a essa tecla
}

// macTeclasNomeadas usa os keycodes virtuais (ANSI) de Carbon/HIToolbox.
var macTeclasNomeadas = map[string]macTecla{
	"enter": {0x24, 0}, "return": {0x24, 0}, "tab": {0x30, 0}, "space": {0x31, 0},
	"backspace": {0x33, 0}, "esc": {0x35, 0}, "escape": {0x35, 0},
	"delete": {0x75, macFlagFn}, "del": {0x75, macFlagFn}, // Delete do PC = apagar adiante
	"home": {0x73, macFlagFn}, "end": {0x77, macFlagFn},
	"pageup": {0x74, macFlagFn}, "pagedown": {0x79, macFlagFn},
	"left": {0x7B, macFlagFn | macFlagNumPad}, "right": {0x7C, macFlagFn | macFlagNumPad},
	"down": {0x7D, macFlagFn | macFlagNumPad}, "up": {0x7E, macFlagFn | macFlagNumPad},
	"f1": {0x7A, macFlagFn}, "f2": {0x78, macFlagFn}, "f3": {0x63, macFlagFn}, "f4": {0x76, macFlagFn},
	"f5": {0x60, macFlagFn}, "f6": {0x61, macFlagFn}, "f7": {0x62, macFlagFn}, "f8": {0x64, macFlagFn},
	"f9": {0x65, macFlagFn}, "f10": {0x6D, macFlagFn}, "f11": {0x67, macFlagFn}, "f12": {0x6F, macFlagFn},
}

var macTeclasCaractere = map[rune]uint16{
	'a': 0x00, 's': 0x01, 'd': 0x02, 'f': 0x03, 'h': 0x04, 'g': 0x05, 'z': 0x06, 'x': 0x07, 'c': 0x08, 'v': 0x09,
	'b': 0x0B, 'q': 0x0C, 'w': 0x0D, 'e': 0x0E, 'r': 0x0F, 'y': 0x10, 't': 0x11,
	'1': 0x12, '2': 0x13, '3': 0x14, '4': 0x15, '6': 0x16, '5': 0x17, '=': 0x18, '9': 0x19, '7': 0x1A,
	'-': 0x1B, '8': 0x1C, '0': 0x1D, ']': 0x1E, 'o': 0x1F, 'u': 0x20, '[': 0x21, 'i': 0x22, 'p': 0x23,
	'l': 0x25, 'j': 0x26, '\'': 0x27, 'k': 0x28, ';': 0x29, '\\': 0x2A, ',': 0x2B, '/': 0x2C,
	'n': 0x2D, 'm': 0x2E, '.': 0x2F, '`': 0x32,
}

// macCombo é uma combinação já interpretada: modificadores em ordem, no máximo
// uma tecla principal e as flags acumuladas.
type macCombo struct {
	Modificadores []uint16
	Tecla         uint16
	TemTecla      bool
	Flags         uint64 // modificadores + flags próprias da tecla
	FlagsMods     uint64 // só os modificadores
	TeclaFlags    uint64 // flags próprias da tecla principal (fn, teclado numérico)
}

// macInterpretarCombo entende "ctrl+a", "Return", "alt+Tab", "cmd+shift+4".
// Não traduz Ctrl para Command: o que o modelo pede é o que vai ao teclado.
func macInterpretarCombo(combo string) (macCombo, error) {
	var c macCombo
	for _, p := range strings.Split(strings.ReplaceAll(combo, " ", ""), "+") {
		if p == "" {
			continue
		}
		baixa := strings.ToLower(p)
		if m, ok := macModificadores[baixa]; ok {
			c.Modificadores = append(c.Modificadores, m.codigo)
			c.FlagsMods |= m.flag
			continue
		}
		if c.TemTecla {
			return macCombo{}, fmt.Errorf("a combinação %q tem mais de uma tecla principal", combo)
		}
		t, ok := macTeclasNomeadas[baixa]
		if !ok {
			if r, n := utf8.DecodeRuneInString(baixa); n == len(baixa) && r != utf8.RuneError {
				if cod, achou := macTeclasCaractere[r]; achou {
					t, ok = macTecla{codigo: cod}, true
				}
			}
		}
		if !ok {
			return macCombo{}, fmt.Errorf("tecla desconhecida: %q", p)
		}
		c.Tecla, c.TemTecla = t.codigo, true
		c.TeclaFlags |= t.flags
	}
	if len(c.Modificadores) == 0 && !c.TemTecla {
		return macCombo{}, errors.New("combinação vazia")
	}
	c.Flags = c.TeclaFlags | c.FlagsMods
	return c, nil
}

// macFlagDoCodigo devolve a flag de um keycode de modificador.
func macFlagDoCodigo(codigo uint16) uint64 {
	switch codigo {
	case 0x3B:
		return macFlagControl
	case 0x3A:
		return macFlagOption
	case 0x38:
		return macFlagShift
	case 0x37:
		return macFlagCommand
	}
	return 0
}

// macAtalhosPC são as teclas cujo Ctrl+tecla do PC é Command+tecla no macOS.
// O Pilot só traduz quando Ctrl é o ÚNICO modificador e a tecla está nesta
// lista curta (edição e busca): o resto vai literal, e BP_MAC_CTRL_LITERAL=1
// desliga a tradução. Isso adapta o vocabulário do modelo (ctrl+a, ctrl+z),
// não é paridade completa de atalhos.
var macAtalhosPC = map[uint16]bool{0x00: true, 0x08: true, 0x09: true, 0x07: true, 0x06: true, 0x03: true, 0x01: true, 0x10: true}

func macAdaptarAtalhoPC(c macCombo) macCombo {
	if len(c.Modificadores) != 1 || c.Modificadores[0] != 0x3B || !c.TemTecla || !macAtalhosPC[c.Tecla] {
		return c
	}
	c.Modificadores = []uint16{0x37}
	if c.Tecla == 0x10 { // ctrl+y (refazer) = command+shift+z
		c.Modificadores = append(c.Modificadores, 0x38)
		c.Tecla = 0x06
	}
	c.FlagsMods = 0
	for _, m := range c.Modificadores {
		c.FlagsMods |= macFlagDoCodigo(m)
	}
	c.Flags = c.TeclaFlags | c.FlagsMods
	return c
}

// macPontasSeta devolve as duas pontas da cabeça de uma seta que termina em
// (x2,y2), vindo de (x1,y1).
func macPontasSeta(x1, y1, x2, y2, tam float64) [2][2]float64 {
	ang := math.Atan2(y2-y1, x2-x1)
	var out [2][2]float64
	for i, d := range []float64{math.Pi - 0.45, math.Pi + 0.45} {
		out[i] = [2]float64{x2 + tam*math.Cos(ang+d), y2 + tam*math.Sin(ang+d)}
	}
	return out
}

// macTextoEscuro diz se o texto sobre essa cor deve ser escuro.
func macTextoEscuro(r, g, b float64) bool {
	return 0.299*r+0.587*g+0.114*b > 150
}

// macTruncar corta o texto para caber em n runas, com reticências.
func macTruncar(t string, n int) string {
	r := []rune(t)
	if n < 2 || len(r) <= n {
		return t
	}
	return string(r[:n-1]) + "…"
}

// macNomeTecla traduz um keycode físico para o vocabulário de host.Evento.
func macNomeTecla(codigo int64) string {
	switch codigo {
	case 0x35:
		return "escape"
	case 0x24, 0x4C: // Return e Enter do teclado numérico
		return "enter"
	}
	return "outra"
}

// macEscalaOk valida a escala pixels/pontos da tela.
func macEscalaOk(pixels, pontos int) (float64, error) {
	if pixels <= 0 || pontos <= 0 {
		return 0, fmt.Errorf("tamanho de tela inválido (%d px, %d pt)", pixels, pontos)
	}
	return float64(pixels) / float64(pontos), nil
}

// macParaPontos converte pixels da tela (contrato do host) em pontos do Quartz,
// limitando ao retângulo da tela.
func macParaPontos(v int, escala float64, maxPixels int) float64 {
	if v < 0 {
		v = 0
	}
	if v > maxPixels-1 {
		v = maxPixels - 1
	}
	return float64(v) / escala
}

func macParaPixels(v, escala float64) int { return int(math.Round(v * escala)) }

// macCaminho gera os pontos intermediários (sem a origem, com o destino) de um
// movimento suave do mouse, como o do host Linux: ~60 px por passo, até 14.
func macCaminho(x0, y0, x, y int) [][2]int {
	d := math.Hypot(float64(x-x0), float64(y-y0))
	passos := min(int(d/60), 14)
	var out [][2]int
	for i := 1; i < passos; i++ {
		t := float64(i) / float64(passos)
		t = t * t * (3 - 2*t)
		out = append(out, [2]int{x0 + int(float64(x-x0)*t), y0 + int(float64(y-y0)*t)})
	}
	return append(out, [2]int{x, y})
}

// Formato de pixel de uma CGImage de tela.
type macFormatoPixel int

const (
	macBGRA macFormatoPixel = iota // little-endian, alfa primeiro (o normal das telas)
	macRGBA                        // big-endian, alfa por último
	macARGB                        // big-endian, alfa primeiro
)

const (
	macAlfaMascara   = 0x1F
	macOrdemMascara  = 0x7000
	macOrdem32Little = 2 << 12
	macOrdem32Big    = 4 << 12
	macOrdemPadrao   = 0
)

// macFormatoDeBitmapInfo decide como ler os bytes; qualquer coisa fora do
// esperado vira erro em vez de uma imagem com cores trocadas.
func macFormatoDeBitmapInfo(bitmapInfo uint32, bitsPorPixel int) (macFormatoPixel, error) {
	if bitsPorPixel != 32 {
		return 0, fmt.Errorf("a captura veio com %d bits por pixel (esperado 32)", bitsPorPixel)
	}
	alfa := bitmapInfo & macAlfaMascara
	ordem := bitmapInfo & macOrdemMascara
	primeiro := alfa == 2 || alfa == 4 || alfa == 6 // premultiplied/straight first, noneSkipFirst
	ultimo := alfa == 1 || alfa == 3 || alfa == 5
	switch {
	case ordem == macOrdem32Little && primeiro:
		return macBGRA, nil
	case (ordem == macOrdem32Big || ordem == macOrdemPadrao) && ultimo:
		return macRGBA, nil
	case (ordem == macOrdem32Big || ordem == macOrdemPadrao) && primeiro:
		return macARGB, nil
	}
	return 0, fmt.Errorf("formato de pixel da captura não suportado (bitmapInfo=0x%X)", bitmapInfo)
}

// macConverterPixels copia src (bpr bytes por linha) para um RGBA opaco.
func macConverterPixels(src []byte, w, h, bpr int, f macFormatoPixel) (*image.RGBA, error) {
	if w <= 0 || h <= 0 || bpr < w*4 || len(src) < bpr*(h-1)+w*4 {
		return nil, errors.New("dados de captura incompletos")
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		l := src[y*bpr : y*bpr+w*4]
		o := out.Pix[y*out.Stride : y*out.Stride+w*4]
		for x := 0; x < w; x++ {
			p := l[4*x : 4*x+4]
			switch f {
			case macBGRA:
				o[4*x], o[4*x+1], o[4*x+2] = p[2], p[1], p[0]
			case macRGBA:
				o[4*x], o[4*x+1], o[4*x+2] = p[0], p[1], p[2]
			case macARGB:
				o[4*x], o[4*x+1], o[4*x+2] = p[1], p[2], p[3]
			}
			o[4*x+3] = 255
		}
	}
	return out, nil
}

// macRedimensionar leva a imagem para w×h (vizinho mais próximo). Só entra em
// ação quando a captura não tem o tamanho que Tamanho() prometeu.
func macRedimensionar(src *image.RGBA, w, h int) *image.RGBA {
	b := src.Bounds()
	if b.Dx() == w && b.Dy() == h {
		return src
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := y * b.Dy() / h
		for x := 0; x < w; x++ {
			sx := x * b.Dx() / w
			copy(out.Pix[y*out.Stride+4*x:y*out.Stride+4*x+4], src.Pix[sy*src.Stride+4*sx:sy*src.Stride+4*sx+4])
		}
	}
	return out
}

// macCorEstado é a cor (RGB 0-255) da barra de controle para cada estado.
func macCorEstado(e int) (r, g, b float64) {
	switch e {
	case 1: // Ouvindo
		return 35, 139, 255
	case 2, 3: // Pensando, Verificando
		return 255, 204, 0
	case 4: // Agindo
		return 52, 199, 89
	case 5, 6: // Pausado, Confirmar
		return 255, 149, 0
	case 7: // Erro
		return 255, 59, 48
	}
	return 142, 142, 147
}

// macLarguraTexto estima a largura de um texto de corpo `corpo` pt.
func macLarguraTexto(t string, corpo float64) float64 {
	return float64(utf8.RuneCountInString(t)) * corpo * 0.58
}
