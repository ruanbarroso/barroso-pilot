//go:build windows

package plataforma

import (
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestPhAtrasado(t *testing.T) {
	cases := []struct {
		sis, hook uint32
		want      bool
	}{
		{1000, 1000, false},
		{1400, 1000, false},
		{1600, 1000, true},
		{900, 1000, false},       // hook à frente do sistema: não é atraso
		{100, 0xFFFFFF00, false}, // contador de 32 bits deu a volta: 356 ms
		{1000, 0xFFFFFF00, true}, // 1256 ms
	}
	for _, c := range cases {
		if got := phAtrasado(c.sis, c.hook); got != c.want {
			t.Errorf("phAtrasado(%d,%d)=%v, quero %v", c.sis, c.hook, got, c.want)
		}
	}
}

func TestPhNosso(t *testing.T) {
	if !phNosso(true, phMarca) {
		t.Error("evento injetado com a nossa marca deve ser descartado")
	}
	if !phNosso(true, phMarca&0xFFFFFFFF) {
		t.Error("o hook de mouse só entrega 32 bits")
	}
	if phNosso(true, 0) || phNosso(true, phMarca+1) {
		t.Error("injeção de outro programa conta como usuário")
	}
	if phNosso(false, phMarca) {
		t.Error("evento não injetado nunca é nosso")
	}
}

func TestPhPodeInjetar(t *testing.T) {
	const medio, alto = 0x2000, 0x3000
	if !phPodeInjetar(medio, medio) || !phPodeInjetar(alto, medio) || phPodeInjetar(medio, alto) {
		t.Error("UIPI: só pode injetar em integridade menor ou igual")
	}
}

func TestPhIntegridadeProcessoAtual(t *testing.T) {
	il, err := phIntegridadeToken(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	if il < 0x1000 || il > 0x5000 {
		t.Errorf("nível de integridade implausível: %#x", il)
	}
	pid, err := phIntegridadePID(windows.GetCurrentProcessId())
	if err != nil || pid != il {
		t.Errorf("phIntegridadePID=%#x,%v; quero %#x", pid, err, il)
	}
}

func TestPhBGRAparaRGBA(t *testing.T) {
	dst := make([]byte, 8)
	if phBGRAparaRGBA(dst, []byte{0, 0, 0, 0, 0, 0, 0, 0}) {
		t.Error("tudo preto deve ser reportado")
	}
	if !phBGRAparaRGBA(dst, []byte{1, 2, 3, 0, 0, 0, 0, 0}) {
		t.Error("pixel não preto não foi visto")
	}
	if dst[0] != 3 || dst[1] != 2 || dst[2] != 1 || dst[3] != 255 {
		t.Errorf("BGRA -> RGBA errado: %v", dst[:4])
	}
}

func TestPhSepararComando(t *testing.T) {
	for _, c := range []struct{ in, prog, args string }{
		{"notepad", "notepad", ""},
		{"notepad  a.txt b", "notepad", "a.txt b"},
		{`"C:\Program Files\x\a.exe" -v`, `C:\Program Files\x\a.exe`, "-v"},
	} {
		p, a := phSepararComando(c.in)
		if p != c.prog || a != c.args {
			t.Errorf("%q -> %q,%q", c.in, p, a)
		}
	}
}

func TestPhResolverCombo(t *testing.T) {
	ts, err := phResolverCombo("Ctrl + Shift+Return")
	if err != nil || len(ts) != 3 || ts[0].vk != 0x11 || ts[1].vk != 0x10 || ts[2].vk != 0x0D {
		t.Fatalf("%v %v", ts, err)
	}
	ts, err = phResolverCombo("alt+F4")
	if err != nil || len(ts) != 2 || ts[1].vk != 0x73 {
		t.Fatalf("%v %v", ts, err)
	}
	ts, err = phResolverCombo("win+Left")
	if err != nil || !ts[0].ext || !ts[1].ext {
		t.Fatalf("%v %v", ts, err)
	}
	for _, ruim := range []string{"", "+", "ctrl+bananas", "f0", "f25", "ctrl+f1x"} {
		if _, err := phResolverCombo(ruim); err == nil {
			t.Errorf("%q devia falhar", ruim)
		}
	}
}

func TestInputTemTamanhoCerto(t *testing.T) {
	if unsafe.Sizeof(input{}) != 40 || unsafe.Sizeof(phInputMouse{}) != 40 {
		t.Fatal("INPUT deve ter 40 bytes no amd64")
	}
}

// Fora da sessão gráfica (SSH, serviço) o host tem que recusar com uma
// mensagem clara em vez de capturar tela preta ou injetar no vazio.
func TestNovoHostRecusaSessaoZero(t *testing.T) {
	var sess uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &sess); err != nil {
		t.Fatal(err)
	}
	if sess != 0 {
		t.Skip("só vale na sessão 0 (SSH/serviço)")
	}
	h, err := NovoHost()
	if err == nil {
		h.Fechar()
		t.Fatal("NovoHost deveria falhar na sessão 0")
	}
	if !strings.Contains(err.Error(), "sessão 0") {
		t.Errorf("mensagem sem a causa: %v", err)
	}
}
