package gravacao

import (
	"fmt"
	"image"
	"image/color"
	"sync"
	"time"

	"github.com/ruanbarroso/barroso-pilot/internal/pilot/captura"
	"github.com/ruanbarroso/barroso-pilot/internal/pilot/host"
)

// As janelas do Pilot (overlay e painel) são excluídas da captura de tela de
// propósito, para o modelo não ver o próprio cursor. A gravação precisa do
// contrário: mostrar o que o usuário viu. Por isso o Compositor fica entre o
// agente e o host, repassa tudo e guarda o que o Pilot mandou desenhar; na hora
// do quadro ele redesenha por cima da captura o cursor do Pilot, as marcas, o
// painel e o ponteiro real do usuário.

// posicaoPainel é opcional no host: onde o painel está na tela.
type posicaoPainel interface {
	PosicaoPainel() (x, y, w, h int, ok bool)
}

type balao struct {
	chave, texto string
	ate          time.Time
}

// vidaBalao acompanha a vida dos balões do overlay.
const vidaBalao = 14 * time.Second

// Compositor é um host.Host que repassa tudo ao host real e lembra o que o
// Pilot desenhou.
type Compositor struct {
	host.Host
	g *Gravador

	mu     sync.Mutex
	cx, cy int
	cvis   bool
	marcas []host.Marca
	estado host.Estado
	texto  string
	titulo string
	baloes []balao
	mudo   bool
}

// comPainel é o Compositor de um host que tem painel.
type comPainel struct {
	*Compositor
	pn host.Painel
}

// Envolver devolve o host que o agente deve usar e o Compositor por trás dele.
// O resultado só é host.Painel se o host real for.
func Envolver(h host.Host, g *Gravador) (host.Host, *Compositor) {
	c := &Compositor{Host: h, g: g}
	if pn, ok := h.(host.Painel); ok {
		return &comPainel{Compositor: c, pn: pn}, c
	}
	return c, c
}

// Real devolve o host por baixo do Compositor.
func (c *Compositor) Real() host.Host { return c.Host }

func (c *Compositor) Cursor(x, y int, visivel bool) {
	c.mu.Lock()
	c.cx, c.cy, c.cvis = x, y, visivel
	c.mu.Unlock()
	c.Host.Cursor(x, y, visivel)
}

func (c *Compositor) Marcar(m host.Marca) {
	c.mu.Lock()
	c.marcas = append(c.marcas, m)
	c.mu.Unlock()
	c.Host.Marcar(m)
}

func (c *Compositor) Limpar() {
	c.mu.Lock()
	c.marcas = nil
	c.mu.Unlock()
	c.Host.Limpar()
}

func (c *Compositor) Barra(e host.Estado, t string) {
	c.mu.Lock()
	c.estado, c.texto = e, t
	c.mu.Unlock()
	c.Host.Barra(e, t)
}

func (c *comPainel) Controles() <-chan host.Controle { return c.pn.Controles() }

func (c *comPainel) Balao(chave, texto string) {
	c.anotarBalao(chave, texto)
	c.pn.Balao(chave, texto)
}

func (c *comPainel) Silenciado(mudo bool) {
	c.mu.Lock()
	c.mudo = mudo
	c.mu.Unlock()
	c.pn.Silenciado(mudo)
}

func (c *Compositor) anotarBalao(chave, texto string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.baloes {
		if c.baloes[i].chave == chave {
			c.baloes = append(c.baloes[:i], c.baloes[i+1:]...)
			break
		}
	}
	if texto == "" {
		return
	}
	c.baloes = append(c.baloes, balao{chave, texto, time.Now().Add(vidaBalao)})
	if len(c.baloes) > 3 {
		c.baloes = c.baloes[len(c.baloes)-3:]
	}
}

// Titulo guarda o título da tarefa mostrado na pílula e o repassa ao painel
// do host real, se ele tiver um.
func (c *Compositor) Titulo(t string) {
	c.mu.Lock()
	c.titulo = t
	c.mu.Unlock()
	if p, ok := c.Host.(host.PainelTitulo); ok {
		p.Titulo(t)
	}
}

// Ritmo repassa a velocidade em uso ao painel do host real.
func (c *Compositor) Ritmo(barras int, nome string) {
	if p, ok := c.Host.(host.PainelRitmo); ok {
		p.Ritmo(barras, nome)
	}
}

// Rotulo é o nome do estado mostrado na pílula gravada.
func Rotulo(e host.Estado) string {
	switch e {
	case host.Ouvindo:
		return "Ouvindo"
	case host.Pensando:
		return "Pensando"
	case host.Verificando:
		return "Verificando"
	case host.Agindo:
		return "Agindo"
	case host.Pausado:
		return "Pausado"
	case host.Confirmar:
		return "Confirmar"
	case host.Erro:
		return "Erro"
	}
	return "Pronto"
}

func corEstado(e host.Estado) color.RGBA {
	switch e {
	case host.Ouvindo:
		return corVerde
	case host.Pensando, host.Verificando:
		return corAmarelo
	case host.Agindo:
		return corAzul
	case host.Pausado, host.Confirmar:
		return corAmarelo
	case host.Erro:
		return corVermelho
	}
	return corApagado
}

// setaPilot é o polígono do cursor do Pilot, o mesmo do overlay.
var setaPilot = []image.Point{{0, 0}, {0, 31}, {8, 24}, {14, 38}, {21, 35}, {15, 22}, {25, 22}}

// seta desenha o polígono do cursor com a ponta em (x, y), na escala k.
func seta(img *image.RGBA, x, y int, k float64, miolo, borda color.RGBA, esp int) {
	pts := make([]image.Point, len(setaPilot))
	for i, p := range setaPilot {
		pts[i] = image.Point{x + int(float64(p.X)*k+0.5), y + int(float64(p.Y)*k+0.5)}
	}
	contorno(img, pts, esp, borda)
	poligono(img, pts, miolo)
}

// estadoQuadro é a cópia do que precisa ser desenhado num quadro.
type estadoQuadro struct {
	cx, cy       int
	cvis         bool
	marcas       []host.Marca
	estado       host.Estado
	texto        string
	titulo       string
	baloes       []string
	mudo         bool
	px, py       int
	ptem         bool
	painel       image.Rectangle
	painelTem    bool
	gravando     bool
	telaW, telaH int
}

func (c *Compositor) foto() estadoQuadro {
	c.mu.Lock()
	e := estadoQuadro{cx: c.cx, cy: c.cy, cvis: c.cvis, estado: c.estado, texto: c.texto, titulo: c.titulo, mudo: c.mudo}
	e.marcas = append(e.marcas, c.marcas...)
	agora := time.Now()
	vivos := c.baloes[:0]
	for _, b := range c.baloes {
		if agora.Before(b.ate) {
			vivos = append(vivos, b)
			e.baloes = append(e.baloes, b.texto)
		}
	}
	c.baloes = vivos
	c.mu.Unlock()
	e.telaW, e.telaH = c.Host.Tamanho()
	if x, y, err := c.Host.Ponteiro(); err == nil {
		e.px, e.py, e.ptem = x, y, true
	}
	if p, ok := c.Host.(posicaoPainel); ok {
		if x, y, w, h, tem := p.PosicaoPainel(); tem && w > 0 && h > 0 {
			e.painel, e.painelTem = image.Rect(x, y, x+w, y+h), true
		}
	}
	e.gravando = c.g.Ligado()
	return e
}

func (e *estadoQuadro) chave() string {
	// o ponteiro entra em passos de 8 px: tremor de mão não vira quadro novo
	return fmt.Sprintf("%d,%d,%v|%d|%d|%s|%s|%v|%v|%d,%d|%v|%v",
		e.cx, e.cy, e.cvis, len(e.marcas), e.estado, e.texto, e.titulo, e.baloes, e.mudo, e.px/8, e.py/8, e.painel, e.gravando)
}

// Quadro captura a tela, reduz ao maior lado pedido e compõe o que o Pilot
// desenhou. Devolve também a chave do que foi composto e o tamanho da tela.
func (c *Compositor) Quadro(maxLado int) (*image.RGBA, string, int, int, error) {
	tela, err := c.Host.Capturar()
	if err != nil {
		return nil, "", 0, 0, err
	}
	e := c.foto()
	b := tela.Bounds()
	if e.telaW <= 0 || e.telaH <= 0 {
		e.telaW, e.telaH = b.Dx(), b.Dy()
	}
	img := captura.Reduzir(tela, maxLado)
	if img == tela {
		// Reduzir devolve a própria imagem quando ela já cabe: não rabiscar a
		// captura de quem a entregou
		cp := image.NewRGBA(b)
		copy(cp.Pix, tela.Pix)
		img = cp
	}
	Compor(img, e)
	return img, e.chave(), e.telaW, e.telaH, nil
}

// Compor desenha sobre img (a tela já reduzida) o estado do Pilot.
func Compor(img *image.RGBA, e estadoQuadro) {
	b := img.Bounds()
	if e.telaW <= 0 || e.telaH <= 0 {
		return
	}
	k := float64(b.Dx()) / float64(e.telaW)
	fx := func(x int) int { return b.Min.X + int(float64(x)*k+0.5) }
	fy := func(y int) int { return b.Min.Y + int(float64(y)*float64(b.Dy())/float64(e.telaH)+0.5) }
	esp := int(4*k + 0.5)
	if esp < 2 {
		esp = 2
	}

	for _, m := range e.marcas {
		switch m.Tipo {
		case host.Circulo:
			r := int(float64(m.X2)*k + 0.5)
			anel(img, fx(m.X1), fy(m.Y1), r, esp+2, corPreto)
			anel(img, fx(m.X1), fy(m.Y1), r, esp, corMarca)
		case host.Caixa:
			x0, y0, x1, y1 := fx(m.X1), fy(m.Y1), fx(m.X2), fy(m.Y2)
			for _, s := range [][4]int{{x0, y0, x1, y0}, {x1, y0, x1, y1}, {x1, y1, x0, y1}, {x0, y1, x0, y0}} {
				linha(img, s[0], s[1], s[2], s[3], esp+2, corPreto)
			}
			for _, s := range [][4]int{{x0, y0, x1, y0}, {x1, y0, x1, y1}, {x1, y1, x0, y1}, {x0, y1, x0, y0}} {
				linha(img, s[0], s[1], s[2], s[3], esp, corMarca)
			}
		case host.Seta:
			x0, y0, x1, y1 := fx(m.X1), fy(m.Y1), fx(m.X2), fy(m.Y2)
			linha(img, x0, y0, x1, y1, esp+2, corPreto)
			linha(img, x0, y0, x1, y1, esp, corMarca)
			disco(img, x1, y1, esp+3, corPreto)
			disco(img, x1, y1, esp+1, corMarca)
		case host.Texto:
			etiqueta(img, fx(m.X1), fy(m.Y1), m.Texto, corBranco, corMarca, 1)
		}
	}

	// painel: no lugar real quando o host diz onde está; senão, embaixo à direita
	alt := 22
	rot := Rotulo(e.estado)
	if e.titulo != "" {
		rot += " - " + e.titulo
	}
	if e.texto != "" {
		rot += ": " + e.texto
	}
	if e.mudo {
		rot += " [mic mudo]"
	}
	var px0, py0, px1 int
	if e.painelTem {
		px0, py0, px1 = fx(e.painel.Min.X), fy(e.painel.Min.Y), fx(e.painel.Max.X)
		if h := fy(e.painel.Max.Y) - py0; h > alt {
			py0 += (h - alt) / 2
		}
		rot = cortar(rot, px1-px0-52, 1)
	} else {
		rot = cortar(rot, b.Dx()/2, 1)
		w := larguraTexto(rot, 1) + 52
		px1 = b.Max.X - 12
		px0 = px1 - w
		py0 = b.Max.Y - alt - 12
	}
	capsula(img, px0, py0, px1, py0+alt, alt/2, corPainel)
	disco(img, px0+alt/2, py0+alt/2, 5, corEstado(e.estado))
	texto(img, px0+alt+2, py0+(alt-fonteAlt)/2, rot, corTexto, 1)
	if e.gravando {
		disco(img, px1-alt/2-2, py0+alt/2, 5, corVermelho)
	}

	// balões (o que foi ouvido e o que o modelo disse), empilhados acima do painel
	by := py0 - 4
	for i := len(e.baloes) - 1; i >= 0; i-- {
		t := cortar(e.baloes[i], b.Dx()*2/3, 1)
		w := larguraTexto(t, 1) + 8
		x := px1 - w
		if x < b.Min.X+4 {
			x = b.Min.X + 4
		}
		by -= fonteAlt + 6
		if by < b.Min.Y {
			break
		}
		etiqueta(img, x, by, t, corTexto, corPainel, 1)
	}

	// ponteiro real do usuário: seta branca pequena, como a do sistema
	if e.ptem {
		seta(img, fx(e.px), fy(e.py), 0.5*k+0.25, corBranco, corPreto, 2)
	}
	// cursor do Pilot: a seta preta de contorno branco do overlay
	if e.cvis {
		kc := k
		if kc < 0.6 {
			kc = 0.6
		}
		seta(img, fx(e.cx), fy(e.cy), kc, corPreto, corBranco, esp)
	}
}
