// Package gravacao grava a sessão do Pilot em disco, só na máquina do usuário:
// uma linha do tempo dos eventos (timeline.jsonl), quadros da tela em baixa
// taxa com o cursor e o painel do Pilot compostos por cima, o áudio do
// microfone e o das respostas do modelo. Nada daqui sai da máquina: o pacote
// não fala com rede nenhuma.
//
// Layout de uma sessão, em <home>/sessoes/AAAA-MM-DD_HH-MM-SS/:
//
//	timeline.jsonl  uma linha JSON por evento: {t_ms, hora, tipo, dados}
//	frames/NNNNNN.jpg  quadros (~2 por segundo, só quando a tela muda)
//	audio.wav       microfone, PCM 16 kHz mono
//	resposta.wav    voz do modelo, PCM 24 kHz mono (se houver)
//	meta.json       início, fim, contagens
//	sessao.mp4      vídeo, se houver ffmpeg no PATH
package gravacao

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
)

// Taxas do áudio gravado.
const (
	TaxaMic      = 16000
	TaxaResposta = 24000
)

// Opcoes configura o gravador. Os zeros viram os padrões.
type Opcoes struct {
	// Raiz é a pasta das sessões (<home>/sessoes).
	Raiz string
	// Ligado é o estado inicial. Desligado, nada é criado em disco.
	Ligado bool
	// Intervalo entre quadros (padrão 500 ms, ~2 por segundo).
	Intervalo time.Duration
	// MaxLado é o maior lado do quadro gravado (padrão 1280).
	MaxLado int
	// Qualidade do JPEG (padrão 60).
	Qualidade int
	// Dias e MaxBytes são a retenção (padrão 7 dias e 2 GB).
	Dias     int
	MaxBytes int64
	// Video pede o sessao.mp4 ao fechar, se houver ffmpeg.
	Video bool
	// Versao vai para o meta.json.
	Versao string
	// Log recebe os avisos do gravador.
	Log func(formato string, args ...any)
	// Agora é o relógio (para teste).
	Agora func() time.Time
}

// Gravador grava uma sessão. Todos os métodos podem ser chamados de qualquer
// goroutine; com a gravação desligada eles não fazem nada.
type Gravador struct {
	op Opcoes

	mu       sync.Mutex
	ligado   bool
	fechado  bool
	dir      string
	t0       time.Time
	tl       *os.File
	mic      *wav
	resp     *wav
	quadros  int
	eventos  int
	fw, fh   int
	tw, th   int
	ultMini  captura.Miniatura
	ultChave string
	ultEm    time.Time
	falhou   bool
	video    chan struct{}
	aoMudar  func(bool)
}

// Novo cria o gravador. A pasta só nasce no primeiro dado gravado.
func Novo(op Opcoes) *Gravador {
	if op.Intervalo <= 0 {
		op.Intervalo = 500 * time.Millisecond
	}
	if op.MaxLado <= 0 {
		op.MaxLado = 1280
	}
	if op.Qualidade <= 0 {
		op.Qualidade = 60
	}
	if op.Dias == 0 {
		op.Dias = DiasPadrao
	}
	if op.MaxBytes == 0 {
		op.MaxBytes = BytesPadrao
	}
	if op.Agora == nil {
		op.Agora = time.Now
	}
	if op.Log == nil {
		op.Log = func(string, ...any) {}
	}
	return &Gravador{op: op, ligado: op.Ligado}
}

// AoMudar registra quem quer saber quando a gravação liga ou desliga (o ponto
// vermelho do painel).
func (g *Gravador) AoMudar(f func(ligado bool)) {
	g.mu.Lock()
	g.aoMudar = f
	g.mu.Unlock()
}

// Ligado diz se a gravação está ligada agora.
func (g *Gravador) Ligado() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.ligado && !g.fechado
}

// Pasta é a pasta da sessão, ou "" se nada foi gravado.
func (g *Gravador) Pasta() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dir
}

// Ligar liga ou desliga a gravação no meio da sessão. O que já foi gravado
// fica; a linha do tempo registra a troca.
func (g *Gravador) Ligar(ligar bool) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if g.fechado || g.ligado == ligar {
		g.mu.Unlock()
		return
	}
	if !ligar {
		g.escrever("gravacao", map[string]any{"ligada": false})
	}
	g.ligado = ligar
	if ligar {
		g.escrever("gravacao", map[string]any{"ligada": true})
	}
	f := g.aoMudar
	g.mu.Unlock()
	if f != nil {
		f(ligar)
	}
}

// abrir cria a pasta e os arquivos da sessão. Chamado com g.mu.
func (g *Gravador) abrir() bool {
	if g.dir != "" {
		return true
	}
	if g.falhou || g.op.Raiz == "" {
		return false
	}
	agora := g.op.Agora()
	nome := agora.Format(FormatoPasta)
	dir := filepath.Join(g.op.Raiz, nome)
	for i := 2; ; i++ {
		if _, err := os.Stat(dir); err != nil {
			break
		}
		dir = filepath.Join(g.op.Raiz, fmt.Sprintf("%s_%d", nome, i))
	}
	if err := os.MkdirAll(filepath.Join(dir, "frames"), 0o700); err != nil {
		g.falhou = true
		g.op.Log("gravação: não criou %s: %v", dir, err)
		return false
	}
	tl, err := os.OpenFile(filepath.Join(dir, "timeline.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		g.falhou = true
		g.op.Log("gravação: não criou a linha do tempo: %v", err)
		return false
	}
	g.dir, g.tl, g.t0 = dir, tl, agora
	// a retenção roda fora do caminho quente e nunca apaga a sessão em curso
	go func(raiz, manter string) {
		if ap := Limpar(raiz, agora, g.op.Dias, g.op.MaxBytes, manter); len(ap) > 0 {
			g.op.Log("gravação: retenção apagou %d sessão(ões) antiga(s)", len(ap))
		}
	}(g.op.Raiz, filepath.Base(dir))
	g.meta(time.Time{})
	g.op.Log("gravação: sessão em %s", dir)
	return true
}

// escrever põe uma linha na linha do tempo. Chamado com g.mu.
func (g *Gravador) escrever(tipo string, dados map[string]any) {
	if !g.ligado || g.fechado || !g.abrir() {
		return
	}
	agora := g.op.Agora()
	reg := struct {
		T     int64          `json:"t_ms"`
		Hora  string         `json:"hora"`
		Tipo  string         `json:"tipo"`
		Dados map[string]any `json:"dados,omitempty"`
	}{agora.Sub(g.t0).Milliseconds(), agora.Format("15:04:05.000"), tipo, dados}
	b, err := json.Marshal(reg)
	if err != nil {
		return
	}
	_, _ = g.tl.Write(append(b, '\n'))
	g.eventos++
}

// Evento registra um evento na linha do tempo.
func (g *Gravador) Evento(tipo string, dados map[string]any) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.escrever(tipo, dados)
	g.mu.Unlock()
}

// alinhar completa o WAV com silêncio até o instante atual da sessão, para o
// áudio ficar na mesma régua da linha do tempo mesmo com buracos (microfone
// mudo, gravação desligada por um trecho, modelo calado).
func (g *Gravador) alinhar(w *wav, chegando int) {
	quer := int64(g.op.Agora().Sub(g.t0).Seconds()*float64(w.taxa))*2 - int64(chegando)
	falta := quer - w.dados
	if falta < int64(w.taxa*2/5) { // menos de 200 ms: é só o ritmo dos blocos
		return
	}
	falta &^= 1
	zeros := make([]byte, 32*1024)
	for falta > 0 {
		n := int64(len(zeros))
		if falta < n {
			n = falta
		}
		if w.escrever(zeros[:n]) == 0 {
			return
		}
		falta -= n
	}
}

// Audio grava um bloco do microfone (PCM s16le 16 kHz mono).
func (g *Gravador) Audio(pcm []byte) {
	if g == nil || len(pcm) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ligado || g.fechado || !g.abrir() {
		return
	}
	if g.mic == nil {
		w, err := criarWAV(filepath.Join(g.dir, "audio.wav"), TaxaMic)
		if err != nil {
			return
		}
		g.mic = w
	}
	g.alinhar(g.mic, len(pcm))
	g.mic.escrever(pcm)
}

// AudioResposta grava a voz do modelo (PCM s16le 24 kHz mono).
func (g *Gravador) AudioResposta(pcm []byte) {
	if g == nil || len(pcm) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ligado || g.fechado || !g.abrir() {
		return
	}
	if g.resp == nil {
		w, err := criarWAV(filepath.Join(g.dir, "resposta.wav"), TaxaResposta)
		if err != nil {
			return
		}
		g.resp = w
	}
	// a resposta chega mais rápido do que toca: só completa o que faltar
	g.alinhar(g.resp, 0)
	g.resp.escrever(pcm)
}

// maxParado é o maior tempo sem gravar quadro quando a tela não muda.
const maxParado = 5 * time.Second

// Quadro grava um quadro já composto. chave resume o que o Pilot desenhou por
// cima (cursor, painel): com a tela e a chave iguais ao quadro anterior o
// quadro é pulado, até maxParado. tw e th são o tamanho real da tela.
func (g *Gravador) Quadro(img *image.RGBA, chave string, tw, th int) bool {
	if g == nil || img == nil {
		return false
	}
	mini := captura.NovaMiniatura(img)
	g.mu.Lock()
	if !g.ligado || g.fechado || !g.abrir() {
		g.mu.Unlock()
		return false
	}
	agora := g.op.Agora()
	if g.quadros > 0 && chave == g.ultChave && agora.Sub(g.ultEm) < maxParado && !captura.Mudou(g.ultMini, mini) {
		g.mu.Unlock()
		return false
	}
	g.quadros++
	n := g.quadros
	dir := g.dir
	g.ultMini, g.ultChave, g.ultEm = mini, chave, agora
	b := img.Bounds()
	g.fw, g.fh, g.tw, g.th = b.Dx(), b.Dy(), tw, th
	nome := fmt.Sprintf("frames/%06d.jpg", n)
	g.escrever("frame", map[string]any{"arquivo": nome})
	g.mu.Unlock()

	jpg, err := captura.JPEG(img, g.op.Qualidade)
	if err != nil {
		return false
	}
	return os.WriteFile(filepath.Join(dir, filepath.FromSlash(nome)), jpg, 0o600) == nil
}

// Rodar grava quadros no intervalo configurado até o contexto acabar. fonte
// devolve o quadro composto, a chave do que foi desenhado e o tamanho da tela.
func (g *Gravador) Rodar(ctx context.Context, fonte func(maxLado int) (*image.RGBA, string, int, int, error)) {
	t := time.NewTicker(g.op.Intervalo)
	defer t.Stop()
	for {
		if g.Ligado() {
			if img, chave, tw, th, err := fonte(g.op.MaxLado); err == nil {
				g.Quadro(img, chave, tw, th)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Meta é o conteúdo do meta.json.
type Meta struct {
	Inicio    string  `json:"inicio"`
	Fim       string  `json:"fim,omitempty"`
	DuracaoS  float64 `json:"duracao_s,omitempty"`
	Quadros   int     `json:"quadros"`
	Eventos   int     `json:"eventos"`
	AudioS    float64 `json:"audio_s"`
	RespostaS float64 `json:"resposta_s"`
	TelaW     int     `json:"tela_w,omitempty"`
	TelaH     int     `json:"tela_h,omitempty"`
	QuadroW   int     `json:"quadro_w,omitempty"`
	QuadroH   int     `json:"quadro_h,omitempty"`
	Versao    string  `json:"versao,omitempty"`
	Sistema   string  `json:"sistema"`
	Maquina   string  `json:"maquina,omitempty"`
	Video     string  `json:"video,omitempty"`
}

// meta escreve o meta.json. Chamado com g.mu e a pasta aberta.
func (g *Gravador) meta(fim time.Time) {
	m := Meta{
		Inicio: g.t0.Format(time.RFC3339), Quadros: g.quadros, Eventos: g.eventos,
		TelaW: g.tw, TelaH: g.th, QuadroW: g.fw, QuadroH: g.fh,
		Versao: g.op.Versao, Sistema: runtime.GOOS + "/" + runtime.GOARCH,
	}
	m.Maquina, _ = os.Hostname()
	if g.mic != nil {
		m.AudioS = g.mic.segundos()
	}
	if g.resp != nil {
		m.RespostaS = g.resp.segundos()
	}
	if !fim.IsZero() {
		m.Fim = fim.Format(time.RFC3339)
		m.DuracaoS = fim.Sub(g.t0).Seconds()
	}
	if _, err := os.Stat(filepath.Join(g.dir, "sessao.mp4")); err == nil {
		m.Video = "sessao.mp4"
	}
	if b, err := json.MarshalIndent(m, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(g.dir, "meta.json"), append(b, '\n'), 0o600)
	}
}

// Fechar termina a sessão: acerta os WAV, escreve o meta.json e, se pedido e
// houver ffmpeg, monta o sessao.mp4 em segundo plano (EsperarVideo aguarda).
func (g *Gravador) Fechar() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.fechado {
		return
	}
	if g.dir == "" {
		g.fechado = true
		return
	}
	g.escrever("fim", nil)
	g.fechado = true
	fim := g.op.Agora()
	if g.mic != nil {
		g.alinhar(g.mic, 0)
		g.mic.fechar()
	}
	if g.resp != nil {
		g.resp.fechar()
	}
	_ = g.tl.Close()
	g.meta(fim)
	g.op.Log("gravação: sessão fechada em %s (%d quadros, %d eventos)", g.dir, g.quadros, g.eventos)
	if g.op.Video && g.quadros > 0 {
		g.video = make(chan struct{})
		go func(dir string, pronto chan struct{}) {
			defer close(pronto)
			if err := Video(dir); err != nil {
				g.op.Log("gravação: sem vídeo: %v", err)
				return
			}
			g.mu.Lock()
			g.meta(fim)
			g.mu.Unlock()
		}(g.dir, g.video)
	}
}

// EsperarVideo aguarda o sessao.mp4 que Fechar começou a montar.
func (g *Gravador) EsperarVideo() {
	g.mu.Lock()
	c := g.video
	g.mu.Unlock()
	if c != nil {
		<-c
	}
}
