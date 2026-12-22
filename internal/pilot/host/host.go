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
	Circulo    TipoMarca = iota // centro (X1,Y1), raio em X2
	Caixa                       // retângulo (X1,Y1)-(X2,Y2)
	Seta                        // de (X1,Y1) para (X2,Y2)
	Texto                       // legenda em (X1,Y1)
	Sublinhado                  // risco de (X1,Y1) a (X2,Y2), por baixo de um texto
	Tique                       // "certo" de checklist com o centro em (X1,Y1); Texto vai à direita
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

// TipoControle é o que o usuário pediu pelo painel interativo do Pilot.
type TipoControle int

const (
	// Parar cancela a tarefa em curso (não a sessão).
	Parar TipoControle = iota
	// Digitado é uma mensagem escrita no campo do painel (Controle.Texto).
	Digitado
	// Silenciar liga ou desliga o microfone (Controle.Ligado = silenciado).
	Silenciar
	// Gravar liga (Ligado) ou desliga a gravação local da sessão.
	Gravar
	// Encerrar fecha a sessão de voz (o botão de onda sonora do painel).
	Encerrar
	// Velocidade passa para a velocidade seguinte (Equilibrado, Rápido,
	// Deliberado).
	Velocidade
	// LimparDesenhos: o usuário clicou no X que aparece sobre os desenhos.
	LimparDesenhos
)

// Controle é um pedido vindo do painel.
type Controle struct {
	Tipo   TipoControle
	Texto  string
	Ligado bool
}

// Painel é a extensão OPCIONAL do Host para quem tem uma janela de controle
// própria e clicável (hoje só o Windows): Stop, mudo do microfone, campo de
// texto e balões de resposta. O agente descobre por type assertion; sem ela
// tudo continua na Barra.
type Painel interface {
	// Controles entrega os cliques do usuário no painel.
	Controles() <-chan Controle
	// Balao mostra (ou atualiza, se a chave já existe) uma cápsula de texto
	// abaixo da barra. Fica no máximo 3 e some sozinha depois de um tempo.
	Balao(chave, texto string)
	// Silenciado reflete no painel se o microfone está mudo.
	Silenciado(mudo bool)
}

// PainelTitulo é opcional no host: mostra na pílula o título da tarefa em
// curso, ao lado de "Ouvindo" ou "Trabalhando". Vazio tira o título.
type PainelTitulo interface {
	Titulo(t string)
}

// PainelRitmo é opcional no host: mostra a velocidade em uso. barras vai de 1
// (Deliberado) a 3 (Rápido).
type PainelRitmo interface {
	Ritmo(barras int, nome string)
}

// AppFrontal é opcional no host: diz qual app está em primeiro plano, para o
// filtro de apps permitidos e negados (config app_allow e app_deny). bundle é o
// id do pacote no macOS; nome é o nome do app (macOS) ou do executável
// (Windows, Linux). Devolve erro quando o SO não informa.
type AppFrontal interface {
	AppEmFoco() (bundle, nome string, err error)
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
