package gravacao

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// relogio é um relógio que o teste adianta.
type relogio struct {
	mu sync.Mutex
	t  time.Time
}

func (r *relogio) agora() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.t
}

func (r *relogio) passar(d time.Duration) {
	r.mu.Lock()
	r.t = r.t.Add(d)
	r.mu.Unlock()
}

func novoRelogio() *relogio {
	return &relogio{t: time.Date(2026, 12, 21, 10, 30, 0, 0, time.Local)}
}

func tela(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	retangulo(img, 0, 0, w, h, c)
	return img
}

func pixel(img *image.RGBA, x, y int) color.RGBA {
	return img.RGBAAt(x, y)
}

func TestGravadorTimelineQuadrosEAudio(t *testing.T) {
	raiz := t.TempDir()
	rel := novoRelogio()
	g := Novo(Opcoes{Raiz: raiz, Ligado: true, Agora: rel.agora, Versao: "teste"})
	if g.Pasta() != "" {
		t.Fatal("a pasta não deve nascer antes do primeiro dado")
	}
	g.Evento("parcial", map[string]any{"texto": "abre os"})
	rel.passar(300 * time.Millisecond)
	g.Audio(make([]byte, 3200)) // 100 ms
	g.Evento("clique", map[string]any{"x": 10, "y": 20, "acao": "click"})
	if !g.Quadro(tela(640, 360, color.RGBA{10, 20, 30, 255}), "a", 1920, 1080) {
		t.Fatal("o primeiro quadro tem de ser gravado")
	}
	rel.passar(500 * time.Millisecond)
	if g.Quadro(tela(640, 360, color.RGBA{10, 20, 30, 255}), "a", 1920, 1080) {
		t.Fatal("tela e chave iguais: o quadro devia ser pulado")
	}
	if !g.Quadro(tela(640, 360, color.RGBA{10, 20, 30, 255}), "b", 1920, 1080) {
		t.Fatal("chave diferente (cursor mexeu): o quadro devia ser gravado")
	}
	rel.passar(500 * time.Millisecond)
	if !g.Quadro(tela(640, 360, color.RGBA{200, 200, 200, 255}), "b", 1920, 1080) {
		t.Fatal("tela mudou: o quadro devia ser gravado")
	}
	rel.passar(6 * time.Second)
	if !g.Quadro(tela(640, 360, color.RGBA{200, 200, 200, 255}), "b", 1920, 1080) {
		t.Fatal("depois de maxParado um quadro igual é gravado mesmo assim")
	}
	g.AudioResposta(make([]byte, 4800))
	g.Fechar()
	g.Evento("depois", nil) // fechado: ignora

	dir := g.Pasta()
	if filepath.Base(dir) != "2026-12-21_10-30-00" {
		t.Fatalf("nome da pasta: %s", dir)
	}
	rs, err := LerTimeline(dir)
	if err != nil {
		t.Fatal(err)
	}
	var tipos []string
	for _, r := range rs {
		tipos = append(tipos, r.Tipo)
	}
	quer := "parcial clique frame frame frame frame fim"
	if got := strings.Join(tipos, " "); got != quer {
		t.Fatalf("linha do tempo:\n tem  %s\n quer %s", got, quer)
	}
	if rs[1].T != 300 || rs[1].Hora != "10:30:00.300" {
		t.Fatalf("tempo do clique: %+v", rs[1])
	}
	if x, _ := num(rs[1].Dados, "x"); x != 10 {
		t.Fatalf("dados do clique: %+v", rs[1].Dados)
	}
	for i := 1; i <= 4; i++ {
		if _, err := os.Stat(filepath.Join(dir, "frames", "00000"+string(rune('0'+i))+".jpg")); err != nil {
			t.Fatalf("quadro %d: %v", i, err)
		}
	}
	m := lerMeta(dir)
	if m.Quadros != 4 || m.TelaW != 1920 || m.QuadroW != 640 || m.Fim == "" || m.Versao != "teste" {
		t.Fatalf("meta: %+v", m)
	}

	// o WAV do microfone fica na régua da sessão: completado com silêncio até o fim
	b, err := os.ReadFile(filepath.Join(dir, "audio.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		t.Fatal("cabeçalho WAV")
	}
	if taxa := binary.LittleEndian.Uint32(b[24:]); taxa != TaxaMic {
		t.Fatalf("taxa %d", taxa)
	}
	dados := binary.LittleEndian.Uint32(b[40:])
	if int(dados) != len(b)-44 {
		t.Fatalf("tamanho no cabeçalho %d, real %d", dados, len(b)-44)
	}
	if s := float64(dados) / (TaxaMic * 2); s < 7.2 || s > 7.4 {
		t.Fatalf("áudio com %.2f s, a sessão durou 7,3 s", s)
	}
	rb, err := os.ReadFile(filepath.Join(dir, "resposta.wav"))
	if err != nil {
		t.Fatal(err)
	}
	if taxa := binary.LittleEndian.Uint32(rb[24:]); taxa != TaxaResposta {
		t.Fatalf("taxa da resposta %d", taxa)
	}
}

func TestGravadorDesligadoNaoCriaNada(t *testing.T) {
	raiz := t.TempDir()
	g := Novo(Opcoes{Raiz: raiz, Ligado: false})
	g.Evento("ouvi", map[string]any{"texto": "oi"})
	g.Audio(make([]byte, 320))
	g.Quadro(tela(64, 36, corPreto), "", 64, 36)
	g.Fechar()
	if es, _ := os.ReadDir(raiz); len(es) != 0 {
		t.Fatalf("gravação desligada criou %d entradas", len(es))
	}
}

func TestGravadorLigarEDesligarNoMeio(t *testing.T) {
	rel := novoRelogio()
	g := Novo(Opcoes{Raiz: t.TempDir(), Ligado: true, Agora: rel.agora})
	var viu []bool
	g.AoMudar(func(l bool) { viu = append(viu, l) })
	g.Evento("a", nil)
	g.Ligar(false)
	g.Ligar(false) // repetido: não avisa de novo
	g.Evento("escondido", nil)
	g.Audio(make([]byte, 320))
	if g.Quadro(tela(64, 36, corPreto), "", 64, 36) {
		t.Fatal("desligada, não grava quadro")
	}
	if g.Ligado() {
		t.Fatal("devia estar desligada")
	}
	g.Ligar(true)
	g.Evento("b", nil)
	g.Fechar()
	rs, _ := LerTimeline(g.Pasta())
	var tipos []string
	for _, r := range rs {
		tipos = append(tipos, r.Tipo)
	}
	if got := strings.Join(tipos, " "); got != "a gravacao gravacao b fim" {
		t.Fatalf("linha do tempo: %s", got)
	}
	if len(viu) != 2 || viu[0] || !viu[1] {
		t.Fatalf("avisos: %v", viu)
	}
	if _, err := os.Stat(filepath.Join(g.Pasta(), "audio.wav")); err == nil {
		t.Fatal("o áudio do trecho desligado não podia ser gravado")
	}
}

func TestGravadorPastaRepetida(t *testing.T) {
	raiz := t.TempDir()
	rel := novoRelogio()
	a := Novo(Opcoes{Raiz: raiz, Ligado: true, Agora: rel.agora})
	a.Evento("x", nil)
	b := Novo(Opcoes{Raiz: raiz, Ligado: true, Agora: rel.agora})
	b.Evento("x", nil)
	a.Fechar()
	b.Fechar()
	if a.Pasta() == b.Pasta() || !strings.HasSuffix(b.Pasta(), "_2") {
		t.Fatalf("duas sessões no mesmo segundo: %s e %s", a.Pasta(), b.Pasta())
	}
}

func criarSessao(t *testing.T, raiz, nome string, bytes int) {
	t.Helper()
	dir := filepath.Join(raiz, nome)
	if err := os.MkdirAll(filepath.Join(dir, "frames"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "frames", "000001.jpg"), make([]byte, bytes), 0o600); err != nil {
		t.Fatal(err)
	}
}

func existe(raiz, nome string) bool {
	_, err := os.Stat(filepath.Join(raiz, nome))
	return err == nil
}

func TestRetencaoPorIdade(t *testing.T) {
	raiz := t.TempDir()
	agora := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)
	criarSessao(t, raiz, "2026-12-10_08-00-00", 100) // 11 dias
	criarSessao(t, raiz, "2026-12-14_11-00-00", 100) // 7 dias e 1 h
	criarSessao(t, raiz, "2026-12-14_13-00-00", 100) // 6 dias e 23 h
	criarSessao(t, raiz, "2026-12-21_11-59-00", 100)
	criarSessao(t, raiz, "minhas-coisas", 100)       // não é sessão: fica
	criarSessao(t, raiz, "2020-01-01_00-00-00", 100) // velha, mas é a sessão em curso
	ap := Limpar(raiz, agora, 7, BytesPadrao, "2020-01-01_00-00-00")
	if len(ap) != 2 {
		t.Fatalf("apagou %v", ap)
	}
	for nome, fica := range map[string]bool{
		"2026-12-10_08-00-00": false, "2026-12-14_11-00-00": false,
		"2026-12-14_13-00-00": true, "2026-12-21_11-59-00": true,
		"minhas-coisas": true, "2020-01-01_00-00-00": true,
	} {
		if existe(raiz, nome) != fica {
			t.Errorf("%s: existe=%v, devia %v", nome, existe(raiz, nome), fica)
		}
	}
}

func TestRetencaoPorTamanho(t *testing.T) {
	raiz := t.TempDir()
	agora := time.Date(2026, 12, 21, 12, 0, 0, 0, time.Local)
	criarSessao(t, raiz, "2026-12-18_08-00-00", 400)
	criarSessao(t, raiz, "2026-12-19_08-00-00", 400)
	criarSessao(t, raiz, "2026-12-20_08-00-00", 400)
	criarSessao(t, raiz, "2026-12-21_08-00-00", 400)
	// teto de 900 bytes: saem as duas mais antigas
	ap := Limpar(raiz, agora, 7, 900, "2026-12-21_08-00-00")
	if len(ap) != 2 || ap[0] != "2026-12-18_08-00-00" || ap[1] != "2026-12-19_08-00-00" {
		t.Fatalf("apagou %v", ap)
	}
	if !existe(raiz, "2026-12-20_08-00-00") || !existe(raiz, "2026-12-21_08-00-00") {
		t.Fatal("apagou sessão recente demais")
	}
	// a sessão em curso fica mesmo passando do teto sozinha
	if ap := Limpar(raiz, agora, 7, 100, "2026-12-21_08-00-00"); len(ap) != 1 || !existe(raiz, "2026-12-21_08-00-00") {
		t.Fatalf("segunda passada apagou %v", ap)
	}
}

// hostFalso é um host de teste com painel.
type hostFalso struct {
	w, h     int
	cor      color.RGBA
	px, py   int
	cursores int
	marcas   int
	barra    string
	baloes   []string
	ctl      chan host.Controle
}

func (h *hostFalso) Tamanho() (int, int)                    { return h.w, h.h }
func (h *hostFalso) Capturar() (*image.RGBA, error)         { return tela(h.w, h.h, h.cor), nil }
func (h *hostFalso) Ponteiro() (int, int, error)            { return h.px, h.py, nil }
func (h *hostFalso) Mover(int, int) error                   { return nil }
func (h *hostFalso) Clicar(int, int, host.Botao, int) error { return nil }
func (h *hostFalso) Arrastar(int, int, int, int) error      { return nil }
func (h *hostFalso) Rolar(int, int, int, int) error         { return nil }
func (h *hostFalso) Digitar(string) error                   { return nil }
func (h *hostFalso) Teclas(string) error                    { return nil }
func (h *hostFalso) Abrir(string) error                     { return nil }
func (h *hostFalso) Cursor(int, int, bool)                  { h.cursores++ }
func (h *hostFalso) Marcar(host.Marca)                      { h.marcas++ }
func (h *hostFalso) Limpar()                                { h.marcas = 0 }
func (h *hostFalso) Barra(_ host.Estado, t string)          { h.barra = t }
func (h *hostFalso) Eventos() <-chan host.Evento            { return nil }
func (h *hostFalso) Fechar()                                {}

type hostComPainel struct{ hostFalso }

func (h *hostComPainel) Controles() <-chan host.Controle { return h.ctl }
func (h *hostComPainel) Balao(_, t string)               { h.baloes = append(h.baloes, t) }
func (h *hostComPainel) Silenciado(bool)                 {}
func (h *hostComPainel) PosicaoPainel() (int, int, int, int, bool) {
	return 100, 900, 600, 80, true
}

func TestEnvolverPreservaPainel(t *testing.T) {
	g := Novo(Opcoes{Raiz: t.TempDir(), Ligado: true})
	t.Cleanup(func() { g.Fechar(); g.EsperarVideo() })
	sem, _ := Envolver(&hostFalso{w: 100, h: 100}, g)
	if _, ok := sem.(host.Painel); ok {
		t.Fatal("host sem painel não pode ganhar painel ao ser envolvido")
	}
	real := &hostComPainel{hostFalso{w: 100, h: 100, ctl: make(chan host.Controle, 1)}}
	com, c := Envolver(real, g)
	pn, ok := com.(host.Painel)
	if !ok {
		t.Fatal("host com painel tem de continuar sendo painel")
	}
	real.ctl <- host.Controle{Tipo: host.Parar}
	if ct := <-pn.Controles(); ct.Tipo != host.Parar {
		t.Fatal("os controles do painel têm de passar pelo compositor")
	}
	pn.Balao("ouvi", "salva isso")
	com.Cursor(5, 5, true)
	com.Marcar(host.Marca{Tipo: host.Circulo, X1: 50, Y1: 50, X2: 10})
	com.Barra(host.Agindo, "clicando")
	if real.cursores != 1 || real.marcas != 1 || real.barra != "clicando" || len(real.baloes) != 1 {
		t.Fatalf("o compositor não repassou ao host real: %+v", real.hostFalso)
	}
	if c.Real() != host.Host(real) {
		t.Fatal("Real devolve o host por baixo")
	}
}

func TestComporDesenhaCursorPainelEMarcas(t *testing.T) {
	g := Novo(Opcoes{Raiz: t.TempDir(), Ligado: true})
	t.Cleanup(func() { g.Fechar(); g.EsperarVideo() })
	cinza := color.RGBA{128, 128, 128, 255}
	real := &hostComPainel{hostFalso{w: 2000, h: 1000, cor: cinza, px: 1500, py: 200}}
	h, c := Envolver(real, g)
	h.Cursor(400, 300, true)
	h.Marcar(host.Marca{Tipo: host.Circulo, X1: 1000, Y1: 500, X2: 100})
	h.Barra(host.Agindo, "clicando em Salvar")
	h.(host.Painel).Balao("ouvi", "salva o ticket")

	img, chave, tw, th, err := c.Quadro(1000)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 1000 || b.Dy() != 500 || tw != 2000 || th != 1000 {
		t.Fatalf("quadro %v, tela %dx%d", b, tw, th)
	}
	// cursor do Pilot: miolo preto logo abaixo da ponta, em (200,150) no quadro
	if p := pixel(img, 203, 160); p != corPreto {
		t.Errorf("miolo do cursor do Pilot em (203,160): %v", p)
	}
	// marca: traço de mão ciano a ~50 px do centro (500,250), em toda a volta
	for _, dir := range [][2]int{{1, 0}, {0, 1}, {-1, 0}, {0, -1}} {
		achou := false
		for d := 42; d <= 58 && !achou; d++ {
			achou = pixel(img, 500+dir[0]*d, 250+dir[1]*d) == corMarca
		}
		if !achou {
			t.Errorf("sem traço ciano do círculo na direção %v", dir)
		}
	}
	if p := pixel(img, 500, 250); p != cinza {
		t.Errorf("o centro do círculo fica livre: %v", p)
	}
	// painel no lugar real: (100,900)-(700,980) na tela = (50,450)-(350,490)
	if p := pixel(img, 200, 461); p != corPainel && p != corTexto {
		t.Errorf("pílula do painel em (200,461): %v", p)
	}
	// ponto vermelho de gravação à direita da pílula
	if p := pixel(img, 350-11-2, 470); p != corVermelho {
		t.Errorf("ponto vermelho em (337,470): %v", p)
	}
	// ponteiro real do usuário: seta branca em (750,100)
	if p := pixel(img, 752, 106); p != corBranco {
		t.Errorf("ponteiro do usuário em (752,106): %v", p)
	}
	// longe de tudo a tela segue intacta
	if p := pixel(img, 900, 40); p != cinza {
		t.Errorf("pixel livre: %v", p)
	}

	// a chave muda quando o cursor muda, e só então
	_, chave2, _, _, _ := c.Quadro(1000)
	if chave2 != chave {
		t.Error("nada mudou: a chave devia ser a mesma")
	}
	h.Cursor(410, 300, true)
	_, chave3, _, _, _ := c.Quadro(1000)
	if chave3 == chave {
		t.Error("o cursor mexeu: a chave devia mudar")
	}
	// com a gravação desligada o ponto vermelho some
	g.Ligar(false)
	img, _, _, _, _ = c.Quadro(1000)
	if p := pixel(img, 337, 470); p == corVermelho {
		t.Error("ponto vermelho aceso com a gravação desligada")
	}
	// Limpar tira as marcas do quadro
	h.Limpar()
	img, _, _, _, _ = c.Quadro(1000)
	if p := pixel(img, 550, 250); p != cinza {
		t.Errorf("a marca devia ter sumido: %v", p)
	}
}

func TestComporNaoRabiscaACaptura(t *testing.T) {
	g := Novo(Opcoes{Raiz: t.TempDir(), Ligado: true})
	t.Cleanup(func() { g.Fechar(); g.EsperarVideo() })
	orig := tela(200, 100, color.RGBA{9, 9, 9, 255})
	h := &capturaFixa{hostFalso: hostFalso{w: 200, h: 100}, img: orig}
	hh, c := Envolver(h, g)
	hh.Cursor(50, 50, true)
	img, _, _, _, err := c.Quadro(1280) // já cabe: Reduzir devolveria a própria captura
	if err != nil {
		t.Fatal(err)
	}
	if img == orig {
		t.Fatal("o quadro tem de ser uma cópia")
	}
	for i := 0; i < len(orig.Pix); i += 4 {
		if orig.Pix[i] != 9 {
			t.Fatal("a captura original foi alterada")
		}
	}
}

type capturaFixa struct {
	hostFalso
	img *image.RGBA
}

func (c *capturaFixa) Capturar() (*image.RGBA, error) { return c.img, nil }

func TestTextoSoASCII(t *testing.T) {
	if got := ascii("Ação: não, o outro…  ✓"); got != "Acao: nao, o outro...  ?" {
		t.Fatalf("ascii: %q", got)
	}
	img := tela(200, 30, corPreto)
	texto(img, 2, 2, "Olá", corBranco, 1)
	claros := 0
	for i := 0; i < len(img.Pix); i += 4 {
		if img.Pix[i] == 255 {
			claros++
		}
	}
	if claros < 20 {
		t.Fatalf("o texto desenhou só %d pixels", claros)
	}
	if got := cortar("abcdefghij", 7*6, 1); got != "abc..." {
		t.Fatalf("cortar: %q", got)
	}
}

// sessaoDeTeste grava uma sessão curta e completa.
func sessaoDeTeste(t *testing.T) string {
	t.Helper()
	rel := novoRelogio()
	g := Novo(Opcoes{Raiz: t.TempDir(), Ligado: true, Agora: rel.agora, Versao: "teste"})
	real := &hostComPainel{hostFalso{w: 1920, h: 1080, cor: color.RGBA{40, 60, 90, 255}, px: 900, py: 500}}
	h, c := Envolver(real, g)
	grava := func() {
		img, chave, tw, th, err := c.Quadro(640)
		if err != nil {
			t.Fatal(err)
		}
		g.Quadro(img, chave, tw, th)
	}
	grava()
	g.Evento("parcial", map[string]any{"texto": "abre os tickets"})
	rel.passar(400 * time.Millisecond)
	h.Cursor(300, 200, true)
	g.Evento("cursor_antecipado", map[string]any{"alvo": "Tickets", "origem": "mapa", "x": 300, "y": 200})
	grava()
	rel.passar(500 * time.Millisecond)
	g.Evento("clique", map[string]any{"x": 300, "y": 200, "acao": "click", "origem": "ouvido"})
	real.cor = color.RGBA{90, 60, 40, 255}
	grava()
	rel.passar(3 * time.Second)
	g.Evento("ouvi", map[string]any{"texto": "abre os tickets e salva"})
	g.Evento("tool", map[string]any{"nome": "act", "args": map[string]any{"action": "click", "x": 500, "y": 500}})
	g.Evento("tool_fim", map[string]any{"nome": "act", "ok": true, "modelo_ms": 800, "ferramenta_ms": 450})
	h.Barra(host.Pausado, "você mexeu no mouse")
	g.Evento("pausa", map[string]any{"motivo": "mouse", "duro": false})
	grava()
	g.Audio(make([]byte, 3200))
	rel.passar(time.Second)
	g.Fechar()
	return g.Pasta()
}

func TestResumir(t *testing.T) {
	dir := sessaoDeTeste(t)
	arqPNG, arqTxt, err := Resumir(dir, OpcoesResumo{})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(arqPNG)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() < 900 || b.Dy() < 400 {
		t.Fatalf("folha pequena demais: %v", b)
	}
	tx, err := os.ReadFile(arqTxt)
	if err != nil {
		t.Fatal(err)
	}
	// GRAVACAO_SAIDA=<pasta> guarda a folha para conferência visual
	if out := os.Getenv("GRAVACAO_SAIDA"); out != "" {
		if b, err := os.ReadFile(arqPNG); err == nil {
			_ = os.WriteFile(filepath.Join(out, "resumo.png"), b, 0o600)
			_ = os.WriteFile(filepath.Join(out, "resumo.txt"), tx, 0o600)
		}
	}
	s := string(tx)
	for _, quer := range []string{
		"sessão 2026-12-21_10-30-00", "4 quadros",
		`"abre os tickets e salva": cursor +400 ms; 1º clique +900 ms; ouvi (Live) +3900 ms`,
		"cursor_antecipado -> Tickets (300,200) [mapa]",
		"clique click (300,200) [ouvido]",
		"tool_fim act ok (modelo 800 ms, ferramenta 450 ms)",
		"pausa: mouse",
	} {
		if !strings.Contains(s, quer) {
			t.Errorf("resumo.txt sem %q\n%s", quer, s)
		}
	}
	if strings.Contains(s, "frame frames/") {
		t.Error("os quadros não entram na lista de eventos")
	}
}

func TestEscolherPriorizaCliques(t *testing.T) {
	var rs []Registro
	var qs []quadro
	for i := 0; i < 40; i++ {
		t0 := int64(i * 500)
		qs = append(qs, quadro{t0, "frames/x.jpg"})
		rs = append(rs, Registro{T: t0 + 10, Tipo: "modelo"})
	}
	rs = append(rs, Registro{T: 7010, Tipo: "clique"}, Registro{T: 12010, Tipo: "ouvi"})
	es := escolher(rs, qs, 6)
	if len(es) != 6 {
		t.Fatalf("escolheu %d quadros", len(es))
	}
	tem := map[string]bool{}
	for i, e := range es {
		if i > 0 && es[i-1].q >= e.q {
			t.Fatal("os quadros saem em ordem de tempo")
		}
		for _, m := range e.motivos {
			tem[m.Tipo] = true
		}
	}
	if !tem["clique"] || !tem["ouvi"] {
		t.Fatalf("clique e ouvi têm prioridade sobre o resto: %v", tem)
	}
}

func TestResumirSemTimeline(t *testing.T) {
	if _, _, err := Resumir(t.TempDir(), OpcoesResumo{}); err == nil {
		t.Fatal("pasta sem linha do tempo tem de dar erro")
	}
}

func TestVideoComFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg")
	}
	dir := sessaoDeTeste(t)
	if err := Video(dir); err != nil {
		t.Fatal(err)
	}
	i, err := os.Stat(filepath.Join(dir, "sessao.mp4"))
	if err != nil || i.Size() < 500 {
		t.Fatalf("sessao.mp4: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "frames.txt")); err == nil {
		t.Error("a lista temporária do ffmpeg devia ser apagada")
	}
}

func TestComporDesenhaSetaSublinhadoETique(t *testing.T) {
	g := Novo(Opcoes{Raiz: t.TempDir(), Ligado: true})
	t.Cleanup(func() { g.Fechar(); g.EsperarVideo() })
	cinza := color.RGBA{128, 128, 128, 255}
	h, c := Envolver(&hostFalso{w: 1000, h: 500, cor: cinza}, g)
	h.Marcar(host.Marca{Tipo: host.Seta, X1: 100, Y1: 400, X2: 400, Y2: 100})
	h.Marcar(host.Marca{Tipo: host.Sublinhado, X1: 600, Y1: 200, X2: 900, Y2: 200})
	h.Marcar(host.Marca{Tipo: host.Tique, X1: 700, Y1: 400, Texto: "Abrir o menu"})
	img, _, _, _, err := c.Quadro(1000)
	if err != nil {
		t.Fatal(err)
	}
	conta := func(x0, y0, x1, y1 int, cor color.RGBA) (n int) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if pixel(img, x, y) == cor {
					n++
				}
			}
		}
		return
	}
	if p := pixel(img, 400, 100); p != corMarca {
		t.Errorf("a ponta da seta chega no alvo (400,100): %v", p)
	}
	if n := conta(90, 90, 410, 410, corMarca); n < 800 {
		t.Errorf("seta ciano: %d pixels", n)
	}
	if n := conta(600, 190, 900, 210, corMarca); n < 600 {
		t.Errorf("sublinhado ciano: %d pixels", n)
	}
	if n := conta(680, 380, 720, 420, corVerde); n < 60 {
		t.Errorf("tique verde: %d pixels", n)
	}
	if n := conta(680, 380, 716, 420, corMarca); n != 0 {
		t.Errorf("o tique é verde, não ciano: %d pixels ciano", n)
	}
	// o item da lista fica à direita do tique
	if n := conta(720, 385, 900, 415, corMarca); n < 40 {
		t.Errorf("texto do item à direita do tique: %d pixels", n)
	}
	h.Limpar()
	img, _, _, _, _ = c.Quadro(1000)
	if n := conta(0, 0, 1000, 500, corMarca) + conta(0, 0, 1000, 500, corVerde); n != 0 {
		t.Errorf("limpar devia apagar os desenhos: %d pixels", n)
	}
}
