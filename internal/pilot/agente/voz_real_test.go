package agente

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/gateway"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/mapa"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ouvido"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/politica"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// micFala é um microfone que entrega silêncio até Tocar e depois a fala
// gravada, um bloco de 100 ms a cada 100 ms, como o microfone de verdade.
type micFala struct {
	mu     sync.Mutex
	pcm    []byte
	off    int
	inicio time.Time // instante em que a fala "começou a ser dita"
	parar  chan struct{}
}

const blocoMic = 3200 // 100 ms de PCM s16le 16 kHz mono

func (m *micFala) Iniciar(bloco func([]byte)) error {
	m.parar = make(chan struct{})
	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-m.parar:
				return
			case <-t.C:
			}
			b := make([]byte, blocoMic)
			m.mu.Lock()
			if m.pcm != nil && m.off < len(m.pcm) {
				if m.off == 0 {
					// O bloco entregue agora foi "dito" nos 100 ms anteriores.
					m.inicio = time.Now().Add(-100 * time.Millisecond)
				}
				m.off += copy(b, m.pcm[m.off:])
			}
			m.mu.Unlock()
			bloco(b)
		}
	}()
	return nil
}
func (m *micFala) Parar() { close(m.parar) }
func (m *micFala) Tocar(pcm []byte) {
	m.mu.Lock()
	m.pcm, m.off, m.inicio = pcm, 0, time.Time{}
	m.mu.Unlock()
}
func (m *micFala) Inicio() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inicio
}

// falaVoz descreve uma frase gravada em /tmp/fala e o que ela deve causar.
type falaVoz struct {
	cena   string // cena inicial
	passos []passoVoz
}

type passoVoz struct {
	palavra string // palavra da fala que deixa o alvo claro
	vez     int    // qual ocorrência dela (1 = primeira)
	cena    int    // índice da cena no gt.json
	q       string // nome do alvo no gt.json
	nome    string // cena em que o passo vale
	proxima string
}

var falasVoz = map[string]falaVoz{
	"salvar":   {"botoes", []passoVoz{{"Salvar", 1, 0, "o botão Salvar", "botoes", "botoes"}}},
	"longo":    {"botoes", []passoVoz{{"Baixar", 1, 0, "o botão Baixar", "botoes", "botoes"}}},
	"correcao": {"botoes", []passoVoz{{"Salvar", 1, 0, "o botão Salvar", "botoes", "botoes"}}},
	"dois": {"botoes", []passoVoz{
		{"Editar", 1, 0, "o botão Editar", "botoes", "botoes"},
		{"Excluir", 1, 0, "o botão Excluir", "botoes", "botoes"}}},
	"composto": {"botoes", []passoVoz{
		{"Tickets", 1, 0, "a aba Tickets na barra de abas do navegador", "botoes", "board"},
		{"Pendente", 1, 2, "o 2º ticket da coluna Pendente", "board", "form"},
		{"Nome", 1, 3, "o campo Nome", "form", "form"},
		{"Salvar", 1, 3, "o botão Salvar", "form", "form"}}},
}

// TestRealVoz mede o caminho inteiro por VOZ: toca uma fala gravada no
// microfone do agente em tempo real, com o Live, o ouvido, o mapa, a decisão e
// o localizador reais, sobre cenas sintéticas, e mede (a) quanto tempo depois
// do fim da palavra que deixa o alvo claro o cursor do Pilot chegou nele e
// (b) quando cada clique certo aconteceu.
//
//	PILOT_VOZ=salvar,longo,correcao,dois,composto PILOT_N=2 go test ./internal/pilot/agente -run TestRealVoz -v
//	PILOT_LIVE=<modelo Live>  PILOT_SEM_MAPA=1 (linha de base: sem ouvido, mapa e decisão)  PILOT_LOG=1
//	PILOT_VEL=deliberate|balanced|fast (clique antecipado; deliberate = só o modelo ao vivo clica)
func TestRealVoz(t *testing.T) {
	nomes := os.Getenv("PILOT_VOZ")
	if nomes == "" {
		t.Skip("PILOT_VOZ não definido")
	}
	n := 1
	if v, err := strconv.Atoi(os.Getenv("PILOT_N")); err == nil && v > 0 {
		n = v
	}
	var gt []struct {
		Img   string
		Alvos []struct {
			Q    string
			X, Y float64
		}
	}
	b, _ := os.ReadFile("/tmp/bench/gt.json")
	if err := json.Unmarshal(b, &gt); err != nil {
		t.Fatal(err)
	}
	pos := func(cena int, q string) (float64, float64) {
		for _, a := range gt[cena].Alvos {
			if a.Q == q {
				return a.X * 1.28, a.Y * 0.72
			}
		}
		t.Fatalf("alvo %q não existe na cena %d", q, cena)
		return 0, 0
	}
	cenas := map[string]*image.RGBA{"botoes": carregarJPG(t, "/tmp/bench/c0.jpg"), "board": carregarJPG(t, "/tmp/bench/c2.jpg"), "form": carregarJPG(t, "/tmp/bench/c3.jpg")}
	kb, _ := os.ReadFile("/tmp/.bkk")
	k := strings.TrimSpace(string(kb))
	gw := gateway.Novo("https://keys.barroso.tec.br/v1", k)
	modelo := os.Getenv("PILOT_LIVE")
	if modelo == "" {
		modelo = "barroso-live"
	}
	semMapa := os.Getenv("PILOT_SEM_MAPA") != ""
	var cursorMs, cliqueMs, passoMs []int
	certos, total := 0, 0
	for _, nome := range strings.Split(nomes, ",") {
		fv, ok := falasVoz[nome]
		if !ok {
			t.Fatalf("fala %q desconhecida", nome)
		}
		pcm, err := os.ReadFile("/tmp/fala/" + nome + ".pcm")
		if err != nil {
			t.Fatal(err)
		}
		var palavras []struct {
			T, F int
			P    string
		}
		pb, err := os.ReadFile("/tmp/fala/" + nome + ".json")
		if err != nil {
			t.Fatal(err)
		}
		_ = json.Unmarshal(pb, &palavras)
		fimPalavra := func(p string, vez int) int {
			for _, w := range palavras {
				if strings.EqualFold(strings.Trim(w.P, ".,!?"), p) {
					if vez--; vez == 0 {
						return w.F
					}
				}
			}
			t.Fatalf("palavra %q não está em %s.json", p, nome)
			return 0
		}
		fimFala := palavras[len(palavras)-1].F
		for r := 0; r < n; r++ {
			var passos []passoFluxo
			for _, p := range fv.passos {
				x, y := pos(p.cena, p.q)
				passos = append(passos, passoFluxo{p.q, p.nome, x, y, p.proxima})
			}
			h := &telaReativa{hostFalso: hostFalso{ev: make(chan host.Evento, 8)}, cenas: cenas, atual: fv.cena, passos: passos}
			mic := &micFala{}
			var mu sync.Mutex
			type linha struct {
				em  time.Time
				txt string
			}
			var logs []linha
			type evt struct {
				em    time.Time
				tipo  string
				dados map[string]any
			}
			var evs []evt
			var ag *Agente
			cfg := Config{Host: h, Mic: mic, Modo: politica.Dirige,
				Log: writerFunc(func(p []byte) {
					mu.Lock()
					logs = append(logs, linha{time.Now(), strings.TrimSpace(string(p))})
					mu.Unlock()
				}),
				Localizar: func(ctx context.Context, jpg []byte, alvo, contexto string) (float64, float64, bool, error) {
					p, ok, err := gw.ApontarRapido(ctx, jpg, alvo, contexto)
					return p.X, p.Y, ok, err
				},
				Evento: func(tipo string, d map[string]any) {
					mu.Lock()
					evs = append(evs, evt{time.Now(), tipo, d})
					mu.Unlock()
				},
			}
			cfg.Velocidade = VelocidadeDe(os.Getenv("PILOT_VEL"))
			ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
			var ov *ouvido.Ouvido
			if !semMapa {
				cfg.Mapear = func(ctx context.Context, jpg []byte) ([]mapa.Elemento, error) {
					return gw.Mapear(ctx, gateway.ModeloMapear, jpg)
				}
				cfg.Decidir = func(ctx context.Context, fala string, es []mapa.Elemento) (int, error) {
					return gw.Decidir(ctx, gateway.ModeloDecidir, fala, es)
				}
				ov = ouvido.Novo(ouvido.Config{Idioma: "pt-BR",
					Token: func(ctx context.Context) (string, string, error) {
						tok, err := gw.LiveToken(ctx, "barroso-stt-stream")
						return tok.Token, tok.Servido, err
					},
					OnParcial: func(s string) {
						if ag != nil {
							ag.AoParcial(s)
						}
					}})
				go ov.Run(ctx)
				cfg.Ouvido = ov
			}
			sc := sessao.Config{Chave: k, Modelo: modelo, Instrucao: ferramentas.Instrucao, Ferramentas: ferramentas.Declaracoes()}
			aberta := make(chan struct{}, 1)
			cfg.Abrir = func(ctx context.Context, ev sessao.Eventos, handle string) (Conn, error) {
				s, err := sessao.Abrir(ctx, sc, ev)
				if err == nil {
					select {
					case aberta <- struct{}{}:
					default:
					}
				}
				return s, err
			}
			ag = Novo(cfg)
			fimRun := make(chan struct{})
			go func() { _ = ag.Run(ctx); close(fimRun) }()
			select {
			case <-aberta:
			case <-ctx.Done():
				t.Fatal("a sessão ao vivo não abriu")
			}
			// Como no uso real: o usuário abre o Pilot e só depois fala. Espera
			// o mapa da tela e a sessão de transcrição ficarem prontos.
			pronto := time.Now()
			for ctx.Err() == nil {
				ag.mu.Lock()
				v := ag.ant.valido
				ag.mu.Unlock()
				if semMapa || (v && ov.Pronto()) {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			preparo := time.Since(pronto)
			time.Sleep(1500 * time.Millisecond)
			mic.Tocar(pcm)
			for mic.Inicio().IsZero() && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
			}
			t0 := mic.Inicio()
			h.mu2.Lock()
			h.t0 = t0
			h.mu2.Unlock()
			limite := t0.Add(time.Duration(fimFala)*time.Millisecond + 12*time.Second*time.Duration(len(passos)))
			for ctx.Err() == nil && time.Now().Before(limite) {
				h.mu2.Lock()
				feito := h.i >= len(passos)
				h.mu2.Unlock()
				if feito {
					time.Sleep(1500 * time.Millisecond) // pega clique a mais
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			cancel()
			<-fimRun

			h.mu2.Lock()
			marcos := append([]marcoFluxo(nil), h.marcos...)
			feitos := h.i
			h.mu2.Unlock()
			curs := h.cursores()
			var sb strings.Builder
			fmt.Fprintf(&sb, "VOZ %s #%d (%s%s): fala acaba em %d ms; preparo (mapa + ouvido) %d ms; passos %d/%d",
				nome, r+1, modelo, map[bool]string{true: ", SEM mapa/ouvido", false: ""}[semMapa], fimFala, preparo.Milliseconds(), feitos, len(passos))
			anterior := 0
			for i, p := range fv.passos {
				fp := fimPalavra(p.palavra, p.vez)
				px, py := passos[i].x, passos[i].y
				cur := -1
				for _, c := range curs {
					if c.vis && !c.em.Before(t0) && math.Hypot(float64(c.x)-px, float64(c.y)-py) < 28 {
						cur = int(c.em.Sub(t0).Milliseconds())
						break
					}
				}
				clk := -1
				for _, m := range marcos {
					if m.ok && m.passo == p.q {
						clk = int(m.em.Milliseconds())
						break
					}
				}
				total++
				fmt.Fprintf(&sb, "\n   passo %d %q: palavra %q acaba em %d ms", i+1, p.q, p.palavra, fp)
				if cur >= 0 {
					fmt.Fprintf(&sb, "; cursor no alvo em %d ms (%+d ms)", cur, cur-fp)
					if i == 0 {
						cursorMs = append(cursorMs, cur-fp)
					}
				} else {
					sb.WriteString("; cursor NÃO chegou ao alvo")
				}
				if clk >= 0 {
					certos++
					fmt.Fprintf(&sb, "; clique certo em %d ms (%+d ms da palavra, %+d ms do fim da fala)", clk, clk-fp, clk-fimFala)
					if i == 0 {
						cliqueMs = append(cliqueMs, clk-fp)
					} else if anterior > 0 {
						fmt.Fprintf(&sb, "; %d ms depois do passo anterior", clk-anterior)
						passoMs = append(passoMs, clk-anterior)
					}
					anterior = clk
				} else {
					sb.WriteString("; SEM clique certo")
				}
			}
			for _, m := range marcos {
				if !m.ok {
					fmt.Fprintf(&sb, "\n   clique ERRADO em %d ms em (%d,%d), esperando %q", m.em.Milliseconds(), m.x, m.y, m.passo)
				}
			}
			mu.Lock()
			for _, e := range evs {
				switch e.tipo {
				case "cursor_antecipado", "cursor_proximo", "alvo", "mapa", "clique", "clique_antecipado", "ja_feito", "segurado":
					fmt.Fprintf(&sb, "\n   %6d ms  %s %v", e.em.Sub(t0).Milliseconds(), e.tipo, e.dados)
				}
			}
			if os.Getenv("PILOT_LOG") != "" {
				for _, l := range logs {
					fmt.Fprintf(&sb, "\n   %6d ms  %s", l.em.Sub(t0).Milliseconds(), l.txt)
				}
			} else {
				for _, l := range logs {
					if strings.Contains(l.txt, "ouvi:") || strings.Contains(l.txt, "clique antecipado") || strings.Contains(l.txt, "segurado") || strings.Contains(l.txt, "tempos act") || strings.Contains(l.txt, "localizador levou") || strings.Contains(l.txt, "especulativo") || strings.Contains(l.txt, "esperarTela") {
						fmt.Fprintf(&sb, "\n   %6d ms  %s", l.em.Sub(t0).Milliseconds(), l.txt)
					}
				}
			}
			mu.Unlock()
			t.Log(sb.String())
			time.Sleep(3 * time.Second) // limite de 60 req/min da chave
		}
	}
	resumo := func(nome string, v []int) {
		if len(v) == 0 {
			t.Logf("RESUMO %s: sem amostras", nome)
			return
		}
		sort.Ints(v)
		t.Logf("RESUMO %s: n=%d  mín %d  p50 %d  máx %d ms", nome, len(v), v[0], v[len(v)/2], v[len(v)-1])
	}
	resumo("fim da palavra-alvo -> cursor no alvo (1º passo)", cursorMs)
	resumo("fim da palavra-alvo -> clique certo (1º passo)", cliqueMs)
	resumo("clique certo -> clique certo seguinte", passoMs)
	t.Logf("RESUMO cliques certos %d/%d", certos, total)
}
