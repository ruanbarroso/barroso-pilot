package ouvido

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// tom devolve n blocos de 20 ms com amplitude fixa (onda quadrada).
func tom(n int, amp int16) []byte {
	b := make([]byte, n*BlocoBytes)
	for i := 0; i < len(b)/2; i++ {
		v := amp
		if i%2 == 1 {
			v = -amp
		}
		b[2*i], b[2*i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	return b
}

// cortes passa o áudio pelo fatiador e devolve em que ms cada fatia fechou.
func cortes(f *Fatiador, pcm []byte) []int {
	var out []int
	for p := 0; p+BlocoBytes <= len(pcm); p += BlocoBytes {
		if f.Bloco(pcm[p : p+BlocoBytes]) {
			out = append(out, (p/BlocoBytes+1)*20)
		}
	}
	return out
}

func TestFatiadorCortaNoVale(t *testing.T) {
	// 300 ms de voz, 60 ms de pausa, 300 ms de voz, 60 ms de pausa.
	pcm := append(tom(15, 3000), tom(3, 20)...)
	pcm = append(pcm, tom(15, 3000)...)
	pcm = append(pcm, tom(3, 20)...)
	got := cortes(&Fatiador{}, pcm)
	// O primeiro bloco de pausa depois do mínimo fecha a fatia.
	if len(got) != 2 || got[0] != 320 || got[1] != 680 {
		t.Fatalf("cortes = %v, queria [320 680]", got)
	}
}

func TestFatiadorTetoSemVale(t *testing.T) {
	// 2 s de voz contínua: sem vale, corta à força a cada 600 ms.
	got := cortes(&Fatiador{}, tom(100, 3000))
	if len(got) != 3 || got[0] != 600 || got[1] != 1200 || got[2] != 1800 {
		t.Fatalf("cortes = %v, queria [600 1200 1800]", got)
	}
}

func TestFatiadorNaoCortaSilencio(t *testing.T) {
	// 2 s de silêncio e depois uma palavra: nenhuma fatia vazia, e a fatia da
	// palavra conta a partir do começo da voz.
	pcm := append(tom(100, 20), tom(15, 3000)...)
	pcm = append(pcm, tom(5, 20)...)
	got := cortes(&Fatiador{}, pcm)
	if len(got) != 1 || got[0] != 2320 {
		t.Fatalf("cortes = %v, queria [2320]", got)
	}
}

func TestFatiadorRuidoDeFundo(t *testing.T) {
	// Microfone com chiado de RMS 400 (acima do vale fixo) entre as palavras.
	// No começo o fatiador ainda não conhece o piso e corta no teto; depois
	// de 500 ms o limiar sobe com o piso e a pausa volta a valer como vale.
	var pcm []byte
	for i := 0; i < 3; i++ {
		pcm = append(pcm, tom(15, 4000)...)
		pcm = append(pcm, tom(3, 400)...)
	}
	got := cortes(&Fatiador{}, pcm)
	if len(got) != 2 || got[0] != 600 || got[1] != 1040 {
		t.Fatalf("cortes = %v, queria [600 1040]", got)
	}
}

// falso imita o servidor de transcrição: responde ao setup de cada conexão e,
// a cada activityEnd, devolve o próximo grupo de quadros.
type falso struct {
	srv     *httptest.Server
	mu      sync.Mutex
	quadros [][]string
	n       int
	conexao int
	visto   []string // "c<conexão>:<mensagem>"
}

func novoFalso(t *testing.T, quadros [][]string) *falso {
	f := &falso{quadros: quadros}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		c.SetReadLimit(4 << 20)
		f.mu.Lock()
		f.conexao++
		id := f.conexao
		f.mu.Unlock()
		ctx := r.Context()
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			var m map[string]json.RawMessage
			_ = json.Unmarshal(raw, &m)
			if _, ok := m["setup"]; ok {
				f.anota(id, "setup:"+string(m["setup"]))
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))
				continue
			}
			var ri map[string]json.RawMessage
			_ = json.Unmarshal(m["realtimeInput"], &ri)
			for k := range ri {
				f.anota(id, k)
				if k != "activityEnd" {
					continue
				}
				f.mu.Lock()
				var qs []string
				if f.n < len(f.quadros) {
					qs = f.quadros[f.n]
					f.n++
				}
				f.mu.Unlock()
				for _, q := range qs {
					_ = c.Write(ctx, websocket.MessageText, []byte(q))
				}
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *falso) anota(id int, s string) {
	f.mu.Lock()
	f.visto = append(f.visto, fmt.Sprintf("c%d:%s", id, s))
	f.mu.Unlock()
}

// vistos devolve as mensagens recebidas, sem o áudio.
func (f *falso) vistos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, v := range f.visto {
		if !strings.HasSuffix(v, ":audio") {
			out = append(out, v)
		}
	}
	return out
}

// ouvidoDeTeste liga um ouvido ao servidor falso e junta as parciais.
type coletor struct {
	mu sync.Mutex
	ps []string
}

func (c *coletor) parciais() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.ps...)
}

func ouvidoDeTeste(t *testing.T, f *falso) (*Ouvido, *coletor) {
	c := &coletor{}
	o := Novo(Config{
		Token:     func(context.Context) (string, string, error) { return "t", "gemini-transcribe-live-1", nil },
		URL:       func(string) string { return "ws" + strings.TrimPrefix(f.srv.URL, "http") },
		OnParcial: func(s string) { c.mu.Lock(); c.ps = append(c.ps, s); c.mu.Unlock() },
		Intervalo: time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go o.Run(ctx)
	espera(t, o.Pronto)
	return o, c
}

func final(s string) string {
	return `{"serverContent":{"inputTranscription":{"text":"` + s + `","languageCode":"pt"}}}`
}

func interino(s string) string {
	return `{"serverContent":{"interimInputTranscription":{"text":"` + s + `"}}}`
}

const fimAtividade = `{"serverContent":{},"voiceActivity":{"type":"ACTIVITY_END","audioOffset":"1s"}}`

func TestOuvidoJuntaAsFatias(t *testing.T) {
	f := novoFalso(t, [][]string{{final("Clica no")}, {final(" botão salvar.")}})
	o, c := ouvidoDeTeste(t, f)

	o.Audio(tom(10, 3000)) // fora de uma fala: ignorado
	o.Inicio()
	// Blocos de 100 ms, como o microfone entrega: voz, pausa, voz.
	o.Audio(tom(5, 3000))
	o.Audio(tom(5, 3000))
	o.Audio(tom(5, 3000))
	o.Audio(tom(5, 20))
	o.Audio(tom(5, 3000))
	o.Fim()
	espera(t, func() bool { return len(c.parciais()) == 2 })
	if ps := c.parciais(); ps[0] != "Clica no" || ps[1] != "Clica no botão salvar." {
		t.Fatalf("parciais = %q", ps)
	}
	v := f.vistos()
	if !strings.Contains(v[0], `"disabled":true`) {
		t.Fatalf("setup sem detecção desligada: %s", v[0])
	}
	// Uma fatia fechada no vale e a última fechada pelo Fim, na conexão 1.
	var c1 []string
	for _, x := range v {
		if strings.HasPrefix(x, "c1:") && !strings.Contains(x, "setup") {
			c1 = append(c1, strings.TrimPrefix(x, "c1:"))
		}
	}
	if got := strings.Join(c1, ","); got != "activityStart,activityEnd,activityStart,activityEnd" {
		t.Fatalf("sequência = %s", got)
	}
}

// O texto interino da fatia chega antes do final e é reescrito; uma fatia que
// fecha sem texto final fica com o interino; e o texto final que chega depois
// substitui tudo o que era palpite, sem duplicar a frase.
func TestOuvidoFinalSubstituiOPalpite(t *testing.T) {
	f := novoFalso(t, [][]string{
		{interino("Clica"), interino("Clica no"), interino("Clica no"), fimAtividade},
		{interino("botão"), interino("botão salgar"), fimAtividade, final("Clica no botão salvar.")},
	})
	o, c := ouvidoDeTeste(t, f)
	o.Inicio()
	o.Audio(tom(15, 3000))
	o.Audio(tom(5, 20))
	o.Audio(tom(5, 3000))
	o.Fim()
	quer := []string{"Clica", "Clica no", "Clica no botão", "Clica no botão salgar", "Clica no botão salvar."}
	espera(t, func() bool { return len(c.parciais()) >= len(quer) })
	time.Sleep(50 * time.Millisecond)
	if ps := c.parciais(); strings.Join(ps, "|") != strings.Join(quer, "|") {
		t.Fatalf("parciais = %q, queria %q", ps, quer)
	}
	if o.Texto() != "Clica no botão salvar." {
		t.Fatalf("texto = %q", o.Texto())
	}
}

// Cada fala com texto usa uma conexão nova (sem o histórico da anterior), e o
// texto atrasado da fala antiga não chega a quem ouve a nova.
func TestOuvidoSessaoNovaPorFala(t *testing.T) {
	f := novoFalso(t, [][]string{{final("Clica no botão cancelar.")}, {final("Abre a aba tickets.")}})
	o, c := ouvidoDeTeste(t, f)
	o.Inicio()
	o.Audio(tom(10, 3000))
	o.Fim()
	espera(t, func() bool { return len(c.parciais()) == 1 })
	espera(t, o.Pronto) // a reserva já foi reposta
	o.Inicio()
	if o.Texto() != "" {
		t.Fatalf("texto não zerou: %q", o.Texto())
	}
	o.Audio(tom(10, 3000))
	o.Fim()
	espera(t, func() bool { return len(c.parciais()) == 2 })
	if ps := c.parciais(); ps[1] != "Abre a aba tickets." {
		t.Fatalf("parciais = %q", ps)
	}
	var inicios []string
	for _, x := range f.vistos() {
		if strings.HasSuffix(x, ":activityStart") {
			inicios = append(inicios, x)
		}
	}
	if len(inicios) != 2 || inicios[0] == inicios[1] {
		t.Fatalf("as duas falas deviam usar conexões diferentes: %v", inicios)
	}
}

// Microfone que abriu por um ruído (fala sem texto) não gasta sessão: a
// seguinte usa a mesma conexão.
func TestOuvidoRuidoReusaSessao(t *testing.T) {
	f := novoFalso(t, [][]string{{fimAtividade}, {final("Abre a aba tickets.")}})
	o, c := ouvidoDeTeste(t, f)
	o.Inicio()
	o.Audio(tom(10, 3000))
	o.Fim()
	time.Sleep(100 * time.Millisecond)
	o.Inicio()
	o.Audio(tom(10, 3000))
	o.Fim()
	espera(t, func() bool { return len(c.parciais()) == 1 })
	var inicios []string
	for _, x := range f.vistos() {
		if strings.HasSuffix(x, ":activityStart") {
			inicios = append(inicios, x)
		}
	}
	if len(inicios) != 2 || inicios[0] != inicios[1] {
		t.Fatalf("o ruído devia reusar a conexão: %v", inicios)
	}
}

func espera(t *testing.T, ok func() bool) {
	t.Helper()
	for fim := time.Now().Add(3 * time.Second); time.Now().Before(fim); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("condição não chegou em 3 s")
}
