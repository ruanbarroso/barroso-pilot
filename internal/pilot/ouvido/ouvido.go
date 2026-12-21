// Package ouvido entrega o texto da fala ENQUANTO ela acontece.
//
// A sessão Live principal só devolve a transcrição em um bloco, depois que o
// turno fecha (medido: a parcial única chega junto com o fim da fala). Para o
// cursor reagir no meio da frase o Pilot mantém sessões à parte, só de
// transcrição, com a detecção automática de atividade DESLIGADA: quem fecha
// cada "atividade" é o cliente, em fatias curtas cortadas num vale de energia
// entre palavras. O servidor devolve um texto interino da fatia em curso a
// cada ~250 ms e, quando a fatia fecha, o texto final dela.
//
// Cada fala usa uma sessão NOVA. Medido: reaproveitando a sessão, o
// transcritor passa a completar a frase pelo contexto das falas anteriores
// ("botão salvar" chegou 0,9 s ANTES de ser dito, ao repetir uma frase), o
// que moveria o cursor para um alvo que o usuário não pediu. Como abrir uma
// sessão custa ~0,9 s, há sempre uma de reserva já aberta.
//
// O que sai daqui é só texto para casar com o mapa de elementos da tela; a
// decisão de agir continua sendo do modelo Live.
package ouvido

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ruanbarroso/barroso-pilot/internal/transcribe"
)

// BlocoBytes é o grão em que a energia é medida: 20 ms de PCM s16le 16 kHz.
const BlocoBytes = 640

const blocoDur = 20 * time.Millisecond

// Fatiador decide onde cortar a fala em fatias. Corta no primeiro vale de
// energia depois de Min (para não partir uma palavra ao meio) e, sem vale, à
// força em Max. Fatia sem voz nenhuma não é cortada: mandar silêncio para
// transcrever só gasta chamada e convida o modelo a inventar texto.
type Fatiador struct {
	Min  time.Duration // padrão 250 ms
	Max  time.Duration // padrão 600 ms
	Vale float64       // RMS abaixo do qual o bloco é vale; padrão 250

	dur  time.Duration
	voz  bool
	piso []float64 // RMS dos blocos recentes, para o piso de ruído
}

func (f *Fatiador) padroes() {
	if f.Min == 0 {
		f.Min = 250 * time.Millisecond
	}
	if f.Max == 0 {
		f.Max = 600 * time.Millisecond
	}
	if f.Vale == 0 {
		f.Vale = 250
	}
}

// limiar é o RMS abaixo do qual um bloco conta como vale: o fixo, ou 2,5 x o
// bloco mais quieto dos últimos 3 s quando o microfone tem ruído de fundo
// acima disso (senão um ambiente barulhento nunca teria vale). O teto de
// metade do pico recente impede que um trecho só de voz, sem pausa nenhuma,
// empurre o limiar para cima da própria voz.
func (f *Fatiador) limiar() float64 {
	lim := f.Vale
	if len(f.piso) >= 25 {
		m, pico := f.piso[0], f.piso[0]
		for _, v := range f.piso {
			m, pico = min(m, v), max(pico, v)
		}
		if v := min(2.5*m, pico/2); v > lim {
			lim = v
		}
	}
	return lim
}

// Bloco recebe 20 ms de áudio e diz se a fatia termina depois dele.
func (f *Fatiador) Bloco(pcm []byte) bool {
	f.padroes()
	r := rms(pcm)
	lim := f.limiar()
	f.piso = append(f.piso, r)
	if len(f.piso) > 150 {
		f.piso = f.piso[1:]
	}
	f.dur += blocoDur
	vale := r < lim
	if !vale {
		f.voz = true
	}
	if !f.voz {
		// Só silêncio até aqui: a fatia ainda não começou de verdade.
		f.dur = 0
		return false
	}
	if (f.dur >= f.Min && vale) || f.dur >= f.Max {
		f.dur, f.voz = 0, false
		return true
	}
	return false
}

// Zerar começa uma fatia nova (início de fala).
func (f *Fatiador) Zerar() { f.dur, f.voz = 0, false }

func rms(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var soma float64
	for i := 0; i < n; i++ {
		v := float64(int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8))
		soma += v * v
	}
	return math.Sqrt(soma / float64(n))
}

// Config do ouvido.
type Config struct {
	// Token devolve o token efêmero e o modelo REAL da sessão de transcrição.
	Token func(ctx context.Context) (token, modeloReal string, err error)
	// OnParcial recebe o texto da fala em curso cada vez que ele muda. O texto
	// pode ENCOLHER ou ser reescrito: o interino é um palpite que o texto
	// final da fatia corrige. Não pode bloquear.
	OnParcial func(texto string)
	Log       func(format string, args ...any)
	Min, Max  time.Duration
	Vale      float64
	// Intervalo é o mínimo entre dois pedidos de token (padrão 1,5 s): o
	// gateway limita as requisições por minuto e o microfone pode abrir a
	// cada ruído.
	Intervalo time.Duration
	// Validade é quanto uma sessão fica aberta sem uso antes de ser trocada
	// (padrão 4 min; o servidor encerra sessões velhas).
	Validade time.Duration
	// Instrucao é a instrução de sistema da sessão e Idioma, o código de
	// idioma da transcrição (ex.: "pt-BR"). Uma sessão nova não tem contexto
	// e, sem dica nenhuma, pode ouvir a primeira fatia em outro idioma
	// (medido: "Clica na aba" virou russo e hebraico).
	Instrucao string
	Idioma    string
	// Depurar manda ao Log cada quadro do servidor (diagnóstico de latência).
	Depurar bool
	// URL troca o endereço da sessão (testes).
	URL func(token string) string
}

// sessao é uma conexão de transcrição e o texto da fala que passou por ela.
type sessao struct {
	n      int
	conn   *websocket.Conn
	cancel context.CancelFunc
	fila   chan []byte
	aberta time.Time
	morta  bool

	// firme é o texto final das fatias; fechadas, o interino das fatias que
	// fecharam sem texto final ainda; interino, o da fatia em curso (o
	// servidor o reescreve inteiro a cada ~250 ms).
	firme    string
	fechadas []string
	interino string
}

func (s *sessao) texto() string {
	t := s.firme
	for _, f := range s.fechadas {
		t = junta(t, f)
	}
	return junta(t, s.interino)
}

// enviar põe a mensagem na fila sem bloquear; com a fila cheia a mensagem se
// perde (áudio atrasado não ajuda ninguém).
func (s *sessao) enviar(m []byte) {
	select {
	case s.fila <- m:
	default:
	}
}

// Ouvido mantém as sessões de transcrição. Run abre a reserva e a repõe;
// Inicio/Audio/Fim vêm do laço do microfone e nunca bloqueiam.
type Ouvido struct {
	cfg   Config
	pedir chan struct{} // acorda Run para repor a reserva

	mu      sync.Mutex
	reserva *sessao
	fala    *sessao // sessão da fala em curso (ou da última)
	falando bool
	fat     Fatiador
	resto   []byte
	seq     int
}

// Novo cria o ouvido; Run abre a primeira sessão.
func Novo(cfg Config) *Ouvido {
	if cfg.Intervalo == 0 {
		cfg.Intervalo = 1500 * time.Millisecond
	}
	if cfg.Validade == 0 {
		cfg.Validade = 4 * time.Minute
	}
	return &Ouvido{
		cfg:   cfg,
		pedir: make(chan struct{}, 1),
		fat:   Fatiador{Min: cfg.Min, Max: cfg.Max, Vale: cfg.Vale},
	}
}

func (o *Ouvido) log(format string, args ...any) {
	if o.cfg.Log != nil {
		o.cfg.Log(format, args...)
	}
}

// Pronto diz se há sessão aberta para a próxima fala.
func (o *Ouvido) Pronto() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.reserva != nil || o.reusavel(o.fala)
}

// reusavel diz se a sessão da última fala serve para a próxima: viva, nova e
// sem texto nenhum (o microfone abriu por um ruído). Sem texto não há
// contexto para contaminar a fala seguinte, e trocar de sessão a cada ruído
// gastaria um token por estalo de teclado.
func (o *Ouvido) reusavel(s *sessao) bool {
	return s != nil && !s.morta && s.texto() == "" && time.Since(s.aberta) < o.cfg.Validade
}

// Texto é o que já foi transcrito da fala em curso.
func (o *Ouvido) Texto() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.fala == nil {
		return ""
	}
	return o.fala.texto()
}

// junta cola dois pedaços com um espaço. As fatias vêm soltas (", por favor",
// "botão baixar."); quem casa com a tela normaliza pontuação e caixa.
func junta(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return a + b
	}
	return a + " " + b
}

func (o *Ouvido) acordar() {
	select {
	case o.pedir <- struct{}{}:
	default:
	}
}

// Run mantém uma sessão de reserva aberta até o contexto acabar.
func (o *Ouvido) Run(ctx context.Context) {
	defer func() {
		o.mu.Lock()
		r, f := o.reserva, o.fala
		o.reserva = nil
		o.mu.Unlock()
		for _, s := range []*sessao{r, f} {
			if s != nil {
				s.cancel()
			}
		}
	}()
	espera := 500 * time.Millisecond
	var ultimo time.Time
	dormir := func(d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	for ctx.Err() == nil {
		o.mu.Lock()
		r := o.reserva
		o.mu.Unlock()
		if r != nil {
			idade := time.Since(r.aberta)
			if idade < o.cfg.Validade {
				select {
				case <-ctx.Done():
					return
				case <-o.pedir:
				case <-time.After(o.cfg.Validade - idade):
				}
				continue
			}
			// Venceu sem uso: troca antes que o servidor a derrube.
			o.mu.Lock()
			if o.reserva == r {
				o.reserva = nil
			}
			o.mu.Unlock()
			r.cancel()
		}
		if d := o.cfg.Intervalo - time.Since(ultimo); d > 0 && !dormir(d) {
			return
		}
		ultimo = time.Now()
		s, modelo, err := o.abrir(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			o.log("ouvido: sessão não abriu (%v); nova tentativa em %v", err, espera)
			if !dormir(espera) {
				return
			}
			if espera < 10*time.Second {
				espera *= 2
			}
			continue
		}
		espera = 500 * time.Millisecond
		o.mu.Lock()
		if o.falando && o.fala == nil {
			// A fala começou sem sessão pronta: o resto dela ainda vale.
			o.fala = s
			s.enviar(msgInicio)
		} else {
			o.reserva = s
		}
		o.mu.Unlock()
		o.log("ouvido: sessão %d aberta em %d ms (%s)", s.n, time.Since(ultimo).Milliseconds(), modelo)
	}
}

var (
	msgInicio = marshal(map[string]any{"realtimeInput": map[string]any{"activityStart": map[string]any{}}})
	msgFim    = marshal(map[string]any{"realtimeInput": map[string]any{"activityEnd": map[string]any{}}})
)

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// abrir conecta, configura e deixa a sessão lendo e escrevendo.
func (o *Ouvido) abrir(ctx context.Context) (*sessao, string, error) {
	if o.cfg.Token == nil {
		return nil, "", errors.New("ouvido sem fonte de token")
	}
	dctx, cancelDial := context.WithTimeout(ctx, 15*time.Second)
	defer cancelDial()
	tok, modelo, err := o.cfg.Token(dctx)
	if err != nil {
		return nil, "", err
	}
	url := transcribe.URLDaSessao(tok)
	if o.cfg.URL != nil {
		url = o.cfg.URL(tok)
	}
	conn, _, err := websocket.Dial(dctx, url, nil)
	if err != nil {
		return nil, "", err
	}
	conn.SetReadLimit(4 << 20)
	setup := transcribe.MensagemSetup(modelo, o.cfg.Instrucao)
	if o.cfg.Idioma != "" {
		setup["setup"].(map[string]any)["inputAudioTranscription"] = map[string]any{
			"languageCodes": []string{o.cfg.Idioma}}
	}
	// Sem detecção automática: é o cliente que fecha cada fatia. Com ela
	// ligada o modelo só devolve o texto quando decide que a fala acabou.
	setup["setup"].(map[string]any)["realtimeInputConfig"] = map[string]any{
		"automaticActivityDetection": map[string]any{"disabled": true}}
	if err := conn.Write(dctx, websocket.MessageText, marshal(setup)); err != nil {
		conn.CloseNow()
		return nil, "", err
	}
	_, raw, err := conn.Read(dctx)
	if err != nil {
		conn.CloseNow()
		return nil, "", err
	}
	if !strings.Contains(string(raw), "setupComplete") {
		conn.CloseNow()
		r := string(raw)
		if len(r) > 200 {
			r = r[:200]
		}
		return nil, "", errors.New("sessão de transcrição sem setupComplete: " + r)
	}
	sctx, cancel := context.WithCancel(ctx)
	o.mu.Lock()
	o.seq++
	s := &sessao{n: o.seq, conn: conn, cancel: cancel, fila: make(chan []byte, 256), aberta: time.Now()}
	o.mu.Unlock()
	go o.ler(sctx, s)
	go o.escrever(sctx, s)
	return s, modelo, nil
}

// caiu tira a sessão de uso. Se era a reserva, Run abre outra.
func (o *Ouvido) caiu(s *sessao, err error) {
	o.mu.Lock()
	ja := s.morta
	s.morta = true
	eraReserva := o.reserva == s
	if eraReserva {
		o.reserva = nil
	}
	o.mu.Unlock()
	if ja {
		return
	}
	s.cancel()
	s.conn.CloseNow()
	if eraReserva {
		o.log("ouvido: sessão %d de reserva caiu (%v)", s.n, err)
		o.acordar()
	}
}

func (o *Ouvido) escrever(ctx context.Context, s *sessao) {
	for {
		select {
		case <-ctx.Done():
			o.caiu(s, ctx.Err())
			return
		case m := <-s.fila:
			if err := s.conn.Write(ctx, websocket.MessageText, m); err != nil {
				o.caiu(s, err)
				return
			}
		}
	}
}

func (o *Ouvido) ler(ctx context.Context, s *sessao) {
	for {
		_, raw, err := s.conn.Read(ctx)
		if err != nil {
			o.caiu(s, err)
			return
		}
		var q struct {
			ServerContent *struct {
				InputTranscription *struct {
					Text string `json:"text"`
				} `json:"inputTranscription"`
				Interim *struct {
					Text string `json:"text"`
				} `json:"interimInputTranscription"`
			} `json:"serverContent"`
			VoiceActivity *struct {
				Type string `json:"type"`
			} `json:"voiceActivity"`
			GoAway *struct{} `json:"goAway"`
		}
		if o.cfg.Depurar {
			var c bytes.Buffer
			if json.Compact(&c, raw) != nil {
				c.Write(raw)
			}
			r := c.String()
			if len(r) > 170 {
				r = r[:170]
			}
			o.log("ouvido %d < %s %s", s.n, time.Now().Format("05.000"), r)
		}
		if json.Unmarshal(raw, &q) != nil {
			continue
		}
		if q.GoAway != nil {
			// O servidor avisou que vai fechar: sai já, para a reserva ser
			// reposta antes da próxima fala.
			o.caiu(s, errors.New("goAway"))
			return
		}
		o.mu.Lock()
		antes := s.texto()
		if sc := q.ServerContent; sc != nil {
			if sc.Interim != nil && strings.TrimSpace(sc.Interim.Text) != "" {
				s.interino = strings.TrimSpace(sc.Interim.Text)
			}
			if sc.InputTranscription != nil && strings.TrimSpace(sc.InputTranscription.Text) != "" {
				// O texto final vale por TUDO o que ainda era palpite: quando
				// o servidor pula o final de uma fatia, o seguinte traz o
				// texto das duas (medido).
				s.firme = junta(s.firme, sc.InputTranscription.Text)
				s.fechadas, s.interino = nil, ""
			}
		}
		// Fatia fechada sem texto final: o interino que ficou é o texto dela
		// até o final chegar.
		if q.VoiceActivity != nil && s.interino != "" {
			s.fechadas, s.interino = append(s.fechadas, s.interino), ""
		}
		agora := s.texto()
		atual := o.fala == s
		o.mu.Unlock()
		// Texto de uma fala que já foi substituída não interessa a ninguém.
		if atual && agora != antes && agora != "" && o.cfg.OnParcial != nil {
			o.cfg.OnParcial(agora)
		}
	}
}

// Inicio marca o começo de uma fala e abre a primeira fatia numa sessão sem
// histórico.
func (o *Ouvido) Inicio() {
	o.mu.Lock()
	ant := o.fala
	var s *sessao
	if o.reusavel(ant) {
		s, ant = ant, nil
	} else {
		s, o.reserva = o.reserva, nil
	}
	o.fala = s
	o.falando = true
	o.resto = nil
	o.fat.Zerar()
	o.mu.Unlock()
	if ant != nil {
		ant.cancel()
	}
	if s != nil {
		s.enviar(msgInicio)
	}
	o.acordar()
}

// Audio recebe PCM s16le 16 kHz mono da fala em curso, em blocos de qualquer
// tamanho. Fora de uma fala (antes de Inicio ou depois de Fim) é ignorado.
func (o *Ouvido) Audio(pcm []byte) {
	o.mu.Lock()
	s := o.fala
	if !o.falando || s == nil {
		o.mu.Unlock()
		return
	}
	buf := append(o.resto, pcm...)
	var msgs [][]byte
	ini := 0
	for p := 0; p+BlocoBytes <= len(buf); p += BlocoBytes {
		if o.fat.Bloco(buf[p : p+BlocoBytes]) {
			msgs = append(msgs, msgAudio(buf[ini:p+BlocoBytes]), msgFim, msgInicio)
			ini = p + BlocoBytes
		}
	}
	inteiro := len(buf) - len(buf)%BlocoBytes
	if inteiro > ini {
		msgs = append(msgs, msgAudio(buf[ini:inteiro]))
	}
	o.resto = append([]byte(nil), buf[inteiro:]...)
	o.mu.Unlock()
	for _, m := range msgs {
		s.enviar(m)
	}
}

// Fim fecha a fala: a última fatia é transcrita com o que tiver. A sessão
// fica aberta para entregar esse resto e só é trocada na fala seguinte.
func (o *Ouvido) Fim() {
	o.mu.Lock()
	era := o.falando
	o.falando = false
	resto := o.resto
	o.resto = nil
	s := o.fala
	o.mu.Unlock()
	if !era || s == nil {
		return
	}
	if len(resto) > 0 {
		s.enviar(msgAudio(resto))
	}
	s.enviar(msgFim)
}

func msgAudio(pcm []byte) []byte {
	return marshal(map[string]any{"realtimeInput": map[string]any{"audio": map[string]string{
		"data": base64.StdEncoding.EncodeToString(pcm), "mimeType": transcribe.MimePCM}}})
}
