// Package host define o que o Pilot precisa do sistema operacional: ver a
// tela, agir com mouse e teclado, desenhar por cima de tudo e observar o
// usuário. Cada SO implementa Host em internal/plataforma (NovoHost).
//
// Todas as coordenadas deste pacote são PIXELS da tela principal, origem no
// canto superior esquerdo. A grade 0-1000 que o modelo usa é convertida pelo
// agente, nunca pelo host.
package host

import "image"

// Botao do mouse.
type Botao int

const (
	Esquerdo Botao = iota
	Direito
	Meio
)

// Tela captura a tela e injeta entrada. Os métodos de entrada são chamados
// por uma goroutine de cada vez.
type Tela interface {
	// Tamanho da tela principal em pixels.
	Tamanho() (w, h int)
	// Capturar devolve a tela inteira agora. Pode incluir o overlay.
	Capturar() (*image.RGBA, error)
	// Ponteiro é a posição atual do mouse.
	Ponteiro() (x, y int, err error)
	Mover(x, y int) error
	// Clicar clica `vezes` vezes (1 = clique, 2 = duplo) em x,y.
	Clicar(x, y int, b Botao, vezes int) error
	Arrastar(x1, y1, x2, y2 int) error
	// Rolar gira a roda em x,y. dy > 0 desce, dx > 0 vai para a direita;
	// as unidades são "cliques" da roda.
	Rolar(x, y, dx, dy int) error
	// Digitar escreve o texto como teclas (ou colando, se for mais seguro).
	Digitar(texto string) error
	// Teclas pressiona uma combinação como "ctrl+a", "Return", "alt+Tab".
	Teclas(combo string) error
	// Abrir abre um aplicativo, arquivo ou URL pelo meio padrão do SO.
	Abrir(alvo string) error
}

// Tipo de marca desenhada sobre a tela.
type TipoMarca int

const (
	Circulo TipoMarca = iota // centro (X1,Y1), raio em X2
	Caixa                    // retângulo (X1,Y1)-(X2,Y2)
	Seta                     // de (X1,Y1) para (X2,Y2)
	Texto                    // legenda em (X1,Y1)
)

// Marca é uma anotação que fica na tela até Limpar.
type Marca struct {
	Tipo           TipoMarca
	X1, Y1, X2, Y2 int
	Texto          string
}

// Estado da barra de controle.
type Estado int

const (
	Ocioso Estado = iota
	Ouvindo
	Pensando
	Verificando // "verificando esta ação por segurança"
	Agindo
	Pausado
	Confirmar
	Erro
)

// Overlay desenha por cima de tudo sem capturar o mouse nem o foco.
type Overlay interface {
	// Cursor mostra (ou esconde) o marcador de onde o agente está agindo.
	Cursor(x, y int, visivel bool)
	Marcar(m Marca)
	// Limpar tira todas as marcas (não o cursor nem a barra).
	Limpar()
	// Barra atualiza a barra de controle (topo, centro).
	Barra(e Estado, texto string)
}

// TipoEvento de entrada do usuário.
type TipoEvento int

const (
	TeclaDesceu TipoEvento = iota
	BotaoDesceu
	Rolou
	Moveu
)

// Evento é uma ação do USUÁRIO. Eventos que o próprio Pilot injeta são
// descartados pelo host.
type Evento struct {
	Tipo  TipoEvento
	Tecla string // "escape", "enter" ou "outra"; só em TeclaDesceu
	X, Y  int    // posição do ponteiro
}

// Entrada observa teclado e mouse do usuário globalmente, sem tomar foco.
type Entrada interface {
	Eventos() <-chan Evento
}

// Host junta tudo.
type Host interface {
	Tela
	Overlay
	Entrada
	Fechar()
}
