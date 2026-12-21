package sessao_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/ferramentas"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/sessao"
)

// TestSondaVoz mede, com fala de verdade transmitida em tempo real, quando cada
// modelo Live devolve a transcrição parcial e a primeira chamada de ferramenta.
// É a medida que importa para "agir enquanto o usuário fala": os tempos saem
// relativos ao início e ao fim da fala.
//
//	PILOT_VOZ=/tmp/fala/salvar.pcm PILOT_MODELOS=barroso-live,gemini-3.8-live \
//	PILOT_CENA=/tmp/bench/c0.jpg go test ./internal/pilot/sessao -run TestSondaVoz -v
func TestSondaVoz(t *testing.T) {
	arq := os.Getenv("PILOT_VOZ")
	if arq == "" {
		t.Skip("PILOT_VOZ não definido")
	}
	pcm, err := os.ReadFile(arq)
	if err != nil {
		t.Fatal(err)
	}
	cena := os.Getenv("PILOT_CENA")
	if cena == "" {
		cena = "/tmp/bench/c0.jpg"
	}
	jpg, err := os.ReadFile(cena)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := os.ReadFile("/tmp/.bkk")
	modelos := strings.Split(os.Getenv("PILOT_MODELOS"), ",")
	if os.Getenv("PILOT_MODELOS") == "" {
		modelos = []string{"barroso-live"}
	}
	durFala := time.Duration(len(pcm)/32) * time.Millisecond
	for i, m := range modelos {
		if i > 0 {
			time.Sleep(3 * time.Second) // respeita o limite por minuto da chave
		}
		t.Run(m, func(t *testing.T) { sondarVoz(t, strings.TrimSpace(string(kb)), m, jpg, pcm, durFala) })
	}
}

func sondarVoz(t *testing.T, chave, modelo string, jpg, pcm []byte, durFala time.Duration) {
	var (
		mu     sync.Mutex
		inicio time.Time // início da fala
		linhas []string
		chamou = make(chan struct{}, 1)
		fim    = make(chan struct{}, 1)
		s      *sessao.Sessao
	)
	marca := func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		if inicio.IsZero() {
			linhas = append(linhas, "   (antes da fala) "+fmt.Sprintf(f, a...))
			return
		}
		d := time.Since(inicio)
		linhas = append(linhas, fmt.Sprintf("  %5d ms (fim%+5d) %s", d.Milliseconds(), (d-durFala).Milliseconds(), fmt.Sprintf(f, a...)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	abre := time.Now()
	s, err := sessao.Abrir(ctx, sessao.Config{Chave: chave, Modelo: modelo,
		Instrucao: ferramentas.Instrucao, Ferramentas: ferramentas.Declaracoes()}, sessao.Eventos{
		OnFala:    func(x string) { marca("ouviu %q", x) },
		OnLegenda: func(x string) { marca("disse %q", x) },
		OnChamada: func(c sessao.Chamada) {
			marca("CHAMADA %s %v", c.Nome, c.Args)
			select {
			case chamou <- struct{}{}:
			default:
			}
			go s.Resposta(context.Background(), c, map[string]any{"ok": true}, nil)
		},
		OnInterrompido: func() { marca("interrompido") },
		OnFimTurno: func() {
			marca("fim do turno")
			select {
			case fim <- struct{}{}:
			default:
			}
		},
		OnFim: func(err error) { marca("conexão fechou: %v", err) },
	})
	if err != nil {
		t.Logf("%s: não abriu: %v", modelo, err)
		return
	}
	defer s.Fechar()
	t.Logf("%s: aberta em %d ms, servido por %q, fala de %d ms", modelo, time.Since(abre).Milliseconds(), s.Servido, durFala.Milliseconds())
	_ = s.Quadro(ctx, jpg)
	const bloco = 3200 // 100 ms
	zeros := make([]byte, bloco)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for i := 0; i < 10; i++ { // 1 s de silêncio antes: o modelo vê a tela
		<-tick.C
		_ = s.Audio(ctx, zeros)
	}
	mu.Lock()
	inicio = time.Now()
	mu.Unlock()
	for o := 0; o < len(pcm); o += bloco {
		f := min(o+bloco, len(pcm))
		_ = s.Audio(ctx, pcm[o:f])
		<-tick.C
	}
	limite := time.After(9 * time.Second)
	viu := false
laço:
	for {
		select {
		case <-tick.C:
			_ = s.Audio(ctx, zeros)
		case <-chamou:
			viu = true
		case <-fim:
			if viu {
				break laço
			}
		case <-limite:
			break laço
		case <-s.Fim():
			break laço
		}
	}
	mu.Lock()
	defer mu.Unlock()
	t.Log("\n" + strings.Join(linhas, "\n"))
}
