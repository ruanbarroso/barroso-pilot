package gravacao

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Registro é uma linha da linha do tempo.
type Registro struct {
	T     int64          `json:"t_ms"`
	Hora  string         `json:"hora"`
	Tipo  string         `json:"tipo"`
	Dados map[string]any `json:"dados,omitempty"`
}

// LerTimeline lê o timeline.jsonl de uma sessão. Linhas quebradas (processo
// morto no meio da escrita) são puladas.
func LerTimeline(dir string) ([]Registro, error) {
	f, err := os.Open(filepath.Join(dir, "timeline.jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Registro
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r Registro
		if json.Unmarshal(sc.Bytes(), &r) == nil && r.Tipo != "" {
			out = append(out, r)
		}
	}
	return out, sc.Err()
}

// quadro é um quadro gravado e o instante dele.
type quadro struct {
	t       int64
	arquivo string
}

func quadrosDe(rs []Registro) []quadro {
	var qs []quadro
	for _, r := range rs {
		if r.Tipo != "frame" {
			continue
		}
		if a, _ := r.Dados["arquivo"].(string); a != "" {
			qs = append(qs, quadro{r.T, a})
		}
	}
	return qs
}

// ErrSemFFmpeg diz que não há ffmpeg no PATH.
var ErrSemFFmpeg = errors.New("ffmpeg não encontrado no PATH")

// Video monta o sessao.mp4 da pasta com o ffmpeg do PATH: os quadros no tempo
// em que foram gravados e o áudio do microfone. Sem ffmpeg devolve
// ErrSemFFmpeg e a sessão fica só com os quadros.
func Video(dir string) error {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		return ErrSemFFmpeg
	}
	rs, err := LerTimeline(dir)
	if err != nil {
		return err
	}
	qs := quadrosDe(rs)
	if len(qs) == 0 {
		return errors.New("sessão sem quadros")
	}
	fim := qs[len(qs)-1].t + 500
	if u := rs[len(rs)-1].T; u > fim {
		fim = u
	}
	var b strings.Builder
	for i, q := range qs {
		prox := fim
		if i+1 < len(qs) {
			prox = qs[i+1].t
		}
		d := float64(prox-q.t) / 1000
		if d < 0.04 {
			d = 0.04
		}
		fmt.Fprintf(&b, "file '%s'\nduration %.3f\n", q.arquivo, d)
	}
	// o demuxer concat ignora a duração do último item se ele não se repetir
	fmt.Fprintf(&b, "file '%s'\n", qs[len(qs)-1].arquivo)
	lista := filepath.Join(dir, "frames.txt")
	if err := os.WriteFile(lista, []byte(b.String()), 0o600); err != nil {
		return err
	}
	defer os.Remove(lista)

	args := []string{"-y", "-loglevel", "error", "-f", "concat", "-safe", "0", "-i", "frames.txt"}
	if i, err := os.Stat(filepath.Join(dir, "audio.wav")); err == nil && i.Size() > 44 {
		args = append(args, "-i", "audio.wav", "-c:a", "aac", "-b:a", "64k")
	}
	args = append(args, "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-r", "10",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "30", "-pix_fmt", "yuv420p", "sessao.mp4")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, ff, args...)
	cmd.Dir = dir
	ocultar(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(filepath.Join(dir, "sessao.mp4"))
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return fmt.Errorf("ffmpeg: %v: %s", err, msg)
	}
	return nil
}
