package gravacao

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg" // os quadros gravados são JPEG
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
)

// O resumo existe para alguém (o agente Barroso, pelo scp) entender a sessão
// sem assistir a tudo: uma única imagem com os quadros dos momentos que
// importam e a linha do tempo, mais um texto com os eventos e os tempos.

// OpcoesResumo ajusta o contact sheet. Os zeros viram os padrões.
type OpcoesResumo struct {
	MaxQuadros int // quadros na folha (padrão 12)
	Colunas    int // padrão 3
	Largura    int // largura de cada quadro em pixels (padrão 512)
}

// peso ordena os eventos que merecem quadro: maior primeiro.
var peso = map[string]int{
	"clique": 9, "ouvi": 8, "pausa": 7, "stop": 7, "erro": 7, "desfez": 6,
	"alvo": 5, "cursor_antecipado": 4, "tool": 3, "digitado": 3, "modelo": 2, "titulo": 2,
}

func num(m map[string]any, k string) (float64, bool) {
	switch v := m[k].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

func txt(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// Descrever é a linha legível de um evento.
func Descrever(r Registro) string {
	d := r.Dados
	xy := func() string {
		x, okx := num(d, "x")
		y, oky := num(d, "y")
		if !okx || !oky {
			return ""
		}
		return fmt.Sprintf(" (%d,%d)", int(x), int(y))
	}
	switch r.Tipo {
	case "ouvi", "parcial", "modelo", "digitado", "titulo":
		return fmt.Sprintf("%s %q", r.Tipo, txt(d, "texto"))
	case "cursor_antecipado", "cursor_proximo":
		return fmt.Sprintf("%s -> %s%s [%s]", r.Tipo, txt(d, "alvo"), xy(), txt(d, "origem"))
	case "alvo":
		ms, _ := num(d, "ms")
		return fmt.Sprintf("alvo %s%s [%s, %d ms]", txt(d, "alvo"), xy(), txt(d, "origem"), int(ms))
	case "clique":
		s := "clique " + txt(d, "acao") + xy()
		if o := txt(d, "origem"); o != "" {
			s += " [" + o + "]"
		}
		if a := txt(d, "alvo"); a != "" {
			s += " " + a
		}
		return s
	case "tool":
		b, _ := json.Marshal(d["args"])
		return fmt.Sprintf("tool %s %s", txt(d, "nome"), b)
	case "tool_fim":
		mm, _ := num(d, "modelo_ms")
		fm, _ := num(d, "ferramenta_ms")
		ok := "ok"
		if v, tem := d["ok"].(bool); tem && !v {
			ok = "ERRO " + txt(d, "erro")
		}
		return fmt.Sprintf("tool_fim %s %s (modelo %d ms, ferramenta %d ms)", txt(d, "nome"), ok, int(mm), int(fm))
	case "pausa":
		return "pausa: " + txt(d, "motivo")
	case "frame":
		return "frame " + txt(d, "arquivo")
	}
	if len(d) == 0 {
		return r.Tipo
	}
	b, _ := json.Marshal(d)
	return r.Tipo + " " + string(b)
}

type escolhido struct {
	q       int // índice do quadro
	motivos []Registro
}

// escolher decide quais quadros entram na folha: os dos eventos de maior peso
// primeiro; sobrando espaço, quadros espalhados pela sessão.
func escolher(rs []Registro, qs []quadro, max int) []escolhido {
	if len(qs) == 0 {
		return nil
	}
	// o quadro que mostra o efeito de um evento é o primeiro gravado depois dele
	depois := func(t int64) int {
		i := sort.Search(len(qs), func(i int) bool { return qs[i].t >= t })
		if i == len(qs) {
			i = len(qs) - 1
		}
		return i
	}
	por := map[int]*escolhido{}
	var chaves []Registro
	for _, r := range rs {
		if peso[r.Tipo] > 0 {
			chaves = append(chaves, r)
		}
	}
	sort.SliceStable(chaves, func(i, j int) bool { return peso[chaves[i].Tipo] > peso[chaves[j].Tipo] })
	for _, r := range chaves {
		i := depois(r.T)
		if e := por[i]; e != nil {
			e.motivos = append(e.motivos, r)
			continue
		}
		if len(por) >= max {
			continue
		}
		por[i] = &escolhido{q: i, motivos: []Registro{r}}
	}
	// completa com quadros espalhados (o primeiro e o último sempre que couber)
	if falta := max - len(por); falta > 0 && len(qs) > len(por) {
		n := falta
		if n > len(qs) {
			n = len(qs)
		}
		for k := 0; k < n; k++ {
			i := 0
			if n > 1 {
				i = k * (len(qs) - 1) / (n - 1)
			}
			if por[i] == nil && len(por) < max {
				por[i] = &escolhido{q: i}
			}
		}
	}
	out := make([]escolhido, 0, len(por))
	for _, e := range por {
		sort.SliceStable(e.motivos, func(i, j int) bool { return e.motivos[i].T < e.motivos[j].T })
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].q < out[j].q })
	return out
}

func abrirQuadro(dir, arquivo string) (*image.RGBA, error) {
	f, err := os.Open(filepath.Join(dir, filepath.FromSlash(arquivo)))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	return rgba, nil
}

func lerMeta(dir string) Meta {
	var m Meta
	if b, err := os.ReadFile(filepath.Join(dir, "meta.json")); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

var corFaixa = map[string]color.RGBA{
	"parcial": corVerde, "ouvi": corVerde,
	"cursor_antecipado": corCiano, "cursor_proximo": corCiano, "alvo": corCiano,
	"tool": corAzul, "tool_fim": corAzul,
	"clique": corVermelho,
	"pausa":  corAmarelo, "stop": corAmarelo, "retomou": corAmarelo,
}

// faixas são as linhas da régua do tempo, de cima para baixo.
var faixas = []struct {
	nome  string
	tipos []string
}{
	{"fala", []string{"parcial", "ouvi"}},
	{"cursor", []string{"cursor_antecipado", "cursor_proximo", "alvo"}},
	{"tool", []string{"tool", "tool_fim"}},
	{"clique", []string{"clique"}},
	{"pausa", []string{"pausa", "stop", "retomou"}},
}

func seg(ms int64) string { return fmt.Sprintf("%.1fs", float64(ms)/1000) }

// Resumir gera resumo.png (folha de quadros-chave com a linha do tempo) e
// resumo.txt (eventos e tempos) dentro da pasta da sessão. Devolve os caminhos.
func Resumir(dir string, op OpcoesResumo) (string, string, error) {
	if op.MaxQuadros <= 0 {
		op.MaxQuadros = 12
	}
	if op.Colunas <= 0 {
		op.Colunas = 3
	}
	if op.Largura <= 0 {
		op.Largura = 512
	}
	rs, err := LerTimeline(dir)
	if err != nil {
		return "", "", fmt.Errorf("sem linha do tempo em %s: %w", dir, err)
	}
	if len(rs) == 0 {
		return "", "", fmt.Errorf("linha do tempo vazia em %s", dir)
	}
	meta := lerMeta(dir)
	qs := quadrosDe(rs)
	dur := rs[len(rs)-1].T
	if dur < 1 {
		dur = 1
	}

	arqTxt := filepath.Join(dir, "resumo.txt")
	if err := os.WriteFile(arqTxt, []byte(textoResumo(dir, rs, qs, meta)), 0o600); err != nil {
		return "", "", err
	}

	es := escolher(rs, qs, op.MaxQuadros)
	const margem, legenda, cabeca, regua = 10, 3*(fonteAlt+2) + 6, 40, 150
	cols := op.Colunas
	if len(es) < cols && len(es) > 0 {
		cols = len(es)
	}
	if cols < 1 {
		cols = 1
	}
	// a altura do quadro sai do primeiro que abrir
	th := op.Largura * 9 / 16
	imgs := make([]*image.RGBA, len(es))
	for i, e := range es {
		q, err := abrirQuadro(dir, qs[e.q].arquivo)
		if err != nil {
			continue
		}
		if q.Bounds().Dx() != op.Largura {
			q = escalar(q, op.Largura)
		}
		imgs[i] = q
		if i == 0 || th == op.Largura*9/16 {
			th = q.Bounds().Dy()
		}
	}
	linhas := (len(es) + cols - 1) / cols
	larg := cols*op.Largura + (cols+1)*margem
	if larg < 900 {
		larg = 900
	}
	alt := cabeca + linhas*(th+legenda+margem) + regua + margem
	folha := image.NewRGBA(image.Rect(0, 0, larg, alt))
	retangulo(folha, 0, 0, larg, alt, color.RGBA{0x14, 0x15, 0x17, 255})

	titulo := fmt.Sprintf("Barroso Pilot - sessao %s - %s - %d quadros - %d eventos", filepath.Base(dir), seg(dur), len(qs), len(rs)-len(qs))
	texto(folha, margem, 6, cortar(titulo, larg-2*margem, 2), corTexto, 2)

	for i, e := range es {
		x := margem + (i%cols)*(op.Largura+margem)
		y := cabeca + (i/cols)*(th+legenda+margem)
		q := qs[e.q]
		if img := imgs[i]; img != nil {
			draw.Draw(folha, image.Rect(x, y, x+op.Largura, y+th), img, img.Bounds().Min, draw.Src)
			// anel onde o Pilot clicou, em coordenadas da tela
			if meta.TelaW > 0 && meta.TelaH > 0 {
				for _, m := range e.motivos {
					if m.Tipo != "clique" {
						continue
					}
					cx, okx := num(m.Dados, "x")
					cy, oky := num(m.Dados, "y")
					if okx && oky {
						px := x + int(cx*float64(op.Largura)/float64(meta.TelaW))
						py := y + int(cy*float64(th)/float64(meta.TelaH))
						anel(folha, px, py, 12, 3, corVermelho)
					}
				}
			}
		} else {
			texto(folha, x+8, y+8, "(quadro ilegivel)", corApagado, 1)
		}
		etiqueta(folha, x, y, fmt.Sprintf("#%d %s", i+1, seg(q.t)), corPreto, corAmarelo, 1)
		ly := y + th + 3
		var ms []string
		for _, m := range e.motivos {
			ms = append(ms, seg(m.T)+" "+Descrever(m))
		}
		for k := 0; k < 3 && k < len(ms); k++ {
			s := ms[k]
			if k == 2 && len(ms) > 3 {
				s = fmt.Sprintf("%s (+%d)", s, len(ms)-3)
			}
			c := corTexto
			if cf, ok := corFaixa[e.motivos[k].Tipo]; ok {
				c = cf
			}
			texto(folha, x, ly+k*(fonteAlt+2), cortar(s, op.Largura, 1), c, 1)
		}
	}

	// régua do tempo
	ry := cabeca + linhas*(th+legenda+margem)
	rx0, rx1 := margem+60, larg-margem
	pos := func(t int64) int { return rx0 + int(float64(t)/float64(dur)*float64(rx1-rx0-1)) }
	passo := int64(1000)
	for _, p := range []int64{1000, 2000, 5000, 10000, 30000, 60000, 300000, 600000} {
		passo = p
		if dur/p <= 20 {
			break
		}
	}
	for t := int64(0); t <= dur; t += passo {
		x := pos(t)
		retangulo(folha, x, ry, x+1, ry+len(faixas)*18+4, color.RGBA{0x3A, 0x3B, 0x40, 255})
		texto(folha, x+2, ry+len(faixas)*18+6, fmt.Sprintf("%ds", t/1000), corApagado, 1)
	}
	// onde cada quadro da folha cai na régua
	yq := ry + len(faixas)*18 + 22
	for i, e := range es {
		x := pos(qs[e.q].t)
		retangulo(folha, x, ry, x+1, yq, corAmarelo)
		texto(folha, x+2, yq+(i%2)*(fonteAlt+1), fmt.Sprintf("#%d", i+1), corAmarelo, 1)
	}

	for i, f := range faixas {
		y := ry + i*18
		texto(folha, margem, y+2, f.nome, corApagado, 1)
		retangulo(folha, rx0, y+8, rx1, y+9, color.RGBA{0x2A, 0x2B, 0x2F, 255})
		for _, r := range rs {
			for _, tp := range f.tipos {
				if r.Tipo == tp {
					x := pos(r.T)
					retangulo(folha, x-1, y+1, x+2, y+16, corFaixa[tp])
				}
			}
		}
	}
	arqPNG := filepath.Join(dir, "resumo.png")
	f, err := os.Create(arqPNG)
	if err != nil {
		return "", "", err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(f, folha); err != nil {
		f.Close()
		return "", "", err
	}
	return arqPNG, arqTxt, f.Close()
}

// escalar leva a imagem à largura pedida (reduz por média; amplia por vizinho).
func escalar(src *image.RGBA, larg int) *image.RGBA {
	b := src.Bounds()
	if b.Dx() > larg {
		maior := larg
		if b.Dy() > b.Dx() {
			maior = larg * b.Dy() / b.Dx()
		}
		r := captura.Reduzir(src, maior)
		if r.Bounds().Dx() == larg {
			return r
		}
		src, b = r, r.Bounds()
	}
	alt := b.Dy() * larg / b.Dx()
	dst := image.NewRGBA(image.Rect(0, 0, larg, alt))
	for y := 0; y < alt; y++ {
		sy := b.Min.Y + y*b.Dy()/alt
		for x := 0; x < larg; x++ {
			sx := b.Min.X + x*b.Dx()/larg
			copy(dst.Pix[dst.PixOffset(x, y):dst.PixOffset(x, y)+4], src.Pix[src.PixOffset(sx, sy):src.PixOffset(sx, sy)+4])
		}
	}
	return dst
}

// textoResumo é o resumo.txt: cabeçalho, tempos por etapa e todos os eventos.
func textoResumo(dir string, rs []Registro, qs []quadro, meta Meta) string {
	var b strings.Builder
	dur := rs[len(rs)-1].T
	fmt.Fprintf(&b, "Barroso Pilot - sessão %s\n", filepath.Base(dir))
	fmt.Fprintf(&b, "início %s · duração %s · %d quadros · %d eventos\n", meta.Inicio, seg(dur), len(qs), len(rs)-len(qs))
	if meta.TelaW > 0 {
		fmt.Fprintf(&b, "tela %dx%d · quadro %dx%d · áudio %.1f s · resposta %.1f s · versão %s · %s\n",
			meta.TelaW, meta.TelaH, meta.QuadroW, meta.QuadroH, meta.AudioS, meta.RespostaS, meta.Versao, meta.Sistema)
	}

	cont := map[string]int{}
	for _, r := range rs {
		cont[r.Tipo]++
	}
	var tipos []string
	for t := range cont {
		tipos = append(tipos, t)
	}
	sort.Strings(tipos)
	b.WriteString("\nContagem: ")
	for i, t := range tipos {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s=%d", t, cont[t])
	}
	b.WriteString("\n\nTempos por pedido (do primeiro parcial da fala):\n")
	// um pedido começa no primeiro "parcial" depois de um "ouvi" (ou do início)
	ini, cur, cli := int64(-1), int64(-1), int64(-1)
	fala := ""
	fechar := func(ouvi int64) {
		if ini < 0 {
			return
		}
		linha := fmt.Sprintf("  %s %q:", seg(ini), fala)
		if cur >= 0 {
			linha += fmt.Sprintf(" cursor +%d ms;", cur-ini)
		}
		if cli >= 0 {
			linha += fmt.Sprintf(" 1º clique +%d ms;", cli-ini)
		}
		if ouvi >= 0 {
			linha += fmt.Sprintf(" ouvi (Live) +%d ms", ouvi-ini)
		}
		b.WriteString(linha + "\n")
		ini, cur, cli, fala = -1, -1, -1, ""
	}
	for _, r := range rs {
		switch r.Tipo {
		case "parcial":
			if ini < 0 {
				ini = r.T
			}
			fala = txt(r.Dados, "texto")
		case "cursor_antecipado":
			if ini >= 0 && cur < 0 {
				cur = r.T
			}
		case "clique":
			if ini >= 0 && cli < 0 {
				cli = r.T
			}
		case "ouvi":
			if ini < 0 {
				ini = r.T
			}
			if t := txt(r.Dados, "texto"); t != "" {
				fala = t
			}
			fechar(r.T)
		}
	}
	fechar(-1)

	b.WriteString("\nEventos:\n")
	for _, r := range rs {
		if r.Tipo == "frame" {
			continue
		}
		fmt.Fprintf(&b, "%9s  %s  %s\n", seg(r.T), r.Hora, Descrever(r))
	}
	return b.String()
}
