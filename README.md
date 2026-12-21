# Barroso Pilot

Copiloto de computador por voz, no estilo do Skydive da OpenAI, usando os modelos do [Barroso Keys](https://keys.barroso.tec.br) (gateway BK) com a sua chave `bk-...`. Você fala, o Pilot vê a tela, mostra onde clicar e, se você deixar, faz. Código aberto, licença MIT.

Projeto independente. Não é afiliado, patrocinado nem endossado pela OpenAI.

## Como usar

Ctrl+Shift+Space (Windows e macOS) ou dois toques rápidos em Ctrl+Alt (esquerdos) abrem a sessão; o mesmo atalho fecha. Fale normalmente.

| Modo | O que faz |
|---|---|
| `guia` | Aponta e desenha na tela. Nunca clica nem digita. |
| `simulacao` | Mostra o que faria, sem executar. |
| `dirige` (padrão) | Clica, digita e rola sem pedir confirmação (YOLO): se você pediu para enviar, apagar ou pagar, ele faz. Você para com Stop, Esc duas vezes ou mexendo no mouse. Senha, login e CAPTCHA continuam com você. |
| `cauteloso` | Igual ao `dirige`, mas pede "sim" falado (ou Enter) antes de enviar, pagar, apagar e bloqueia comandos perigosos. Ative com `"pilot_mode": "cauteloso"` no `config.json`. |

Esc duas vezes para tudo. Mexer no mouse ou digitar durante uma ação pausa o Pilot. O modo vem de `pilot_mode` em `~/.barroso-pilot/config.json` ou de `--modo`. `barroso-pilot --pilot` abre uma sessão agora, sem atalho. O ditado antigo continua em `--ditado`.

## Gravação da sessão

Enquanto a sessão do Pilot está aberta, ele grava o que aconteceu **só no seu computador**. Nada da gravação vai para o gateway nem para modelo nenhum: o pacote `internal/pilot/gravacao` não fala com a rede.

Cada sessão vira uma pasta em `~/.barroso-pilot/sessoes/AAAA-MM-DD_HH-MM-SS/` (no Windows, `%USERPROFILE%\.barroso-pilot\sessoes\...`):

| Arquivo | Conteúdo |
|---|---|
| `timeline.jsonl` | Uma linha JSON por evento, com `t_ms` desde o início: `parcial` (fala em curso), `ouvi`, `cursor_antecipado`, `alvo`, `tool` e `tool_fim` (com `modelo_ms` e `ferramenta_ms`), `clique`, `pausa` (inclui Stop), `retomou`, `modelo`, `digitado`, `mudo`, `gravacao`, `frame`, `fim`. |
| `frames/NNNNNN.jpg` | A tela a ~2 quadros por segundo (maior lado 1280, JPEG 60), só quando algo muda. O cursor do Pilot, as marcas, o painel e o ponteiro do mouse são desenhados por cima, porque as janelas do Pilot ficam fora da captura de tela. |
| `audio.wav` | Microfone, 16 kHz mono, alinhado ao tempo da sessão (silêncio com o microfone mudo). |
| `resposta.wav` | Voz do modelo, 24 kHz mono, quando houver. |
| `meta.json` | Início, fim, tamanho da tela, contagens. |
| `sessao.mp4` | Vídeo com o áudio, montado ao fechar a sessão se houver `ffmpeg` no PATH. Sem ffmpeg ficam só os quadros. |

- Indicador: ponto vermelho no painel enquanto grava. Clicar nele desliga ou religa a gravação.
- Por voz: "para de gravar" / "pare a gravação" desliga; "volta a gravar" / "grava a sessão" liga.
- Para nunca gravar: `"session_recording": false` em `~/.barroso-pilot/config.json`.
- Retenção: ao abrir uma sessão, as com mais de 7 dias são apagadas, e as mais antigas também enquanto o total passar de 2 GB.

Para ver uma sessão de relance:

```
barroso-pilot --sessao-resumo <pasta da sessão>     # ou: --sessao-resumo ultima
```

Gera na pasta `resumo.png` (folha com os quadros dos momentos que importam, o clique marcado e uma régua do tempo) e `resumo.txt` (tempos por pedido e todos os eventos). No Windows o binário não tem console: os caminhos gerados (ou o erro) ficam em `resumo.log` na mesma pasta.

Buscar a sessão de outro computador (é assim que o agente Barroso olha o que houve no PC do Ruan):

```
ssh ruanb@100.78.20.116 'powershell -c "& \"C:\Program Files\Barroso Pilot\barroso-pilot.exe\" --sessao-resumo ultima | Out-Null; (Get-ChildItem $env:USERPROFILE\.barroso-pilot\sessoes | Sort-Object Name | Select-Object -Last 1).Name"'
scp ruanb@100.78.20.116:C:/Users/ruanb/.barroso-pilot/sessoes/<pasta>/resumo.png .
scp ruanb@100.78.20.116:C:/Users/ruanb/.barroso-pilot/sessoes/<pasta>/resumo.txt .
scp -r ruanb@100.78.20.116:C:/Users/ruanb/.barroso-pilot/sessoes/<pasta> .     # a sessão inteira
```

## Comandos de voz, velocidade e desenhos

Alguns comandos são atendidos no próprio computador, sem esperar o modelo. Só valem quando são a fala inteira (uma frase curta), para não disparar no meio de um pedido:

| Você diz | O que acontece |
|---|---|
| "para", "pare", "stop", "chega" | Pausa na hora o que estiver fazendo. |
| "limpa", "limpa a tela", "apaga os desenhos" | Apaga os desenhos da tela. |
| "desfaz" | Envia Ctrl+Z (Cmd+Z no macOS). |
| "modo rápido", "modo equilibrado", "modo deliberado", "mais devagar" | Troca a velocidade. |

Na fala parcial o comando espera 400 ms para ter certeza de que a frase acabou; no fim da fala vale na hora.

Clique antecipado: no modo `dirige`, quando o alvo do primeiro clique já está claro no que você está falando, o Pilot clica sem esperar o fim da frase. Se você se corrigir ("não, o outro"), ele cancela. Ações arriscadas (apagar, enviar, pagar) sempre esperam o fim da fala.

Velocidade, em `"speed"` no `config.json` ou pelo botão de três barras do painel (Windows):

| `speed` | Clique antecipado |
|---|---|
| `fast` | 150 ms depois de o alvo ficar claro. |
| `balanced` (padrão) | 350 ms. |
| `deliberate` | Nunca: espera você terminar de falar. |

A velocidade só muda esse tempo de espera, não o ritmo do modelo.

Painel (Windows): a pílula mostra o estado e o título da tarefa em 2 a 4 palavras ("Trabalhando · Abrir configurações"). O botão de onda sonora encerra a sessão de voz. O ponto vermelho liga e desliga a gravação.

Desenhos: círculo, seta e sublinhado em traço de mão ciano, e um tique verde para itens concluídos. No Windows, ao chegar com o mouse perto dos desenhos aparece um X no canto; clicar nele apaga os desenhos e o clique não chega ao aplicativo. No Linux e no macOS os desenhos são os mesmos, sem o X nem os botões novos do painel.

## O que funciona hoje

- Linux em sessão X11: ouvir, ver a tela, apontar, clicar, digitar, rolar, overlay e barra de estado. Provado em Xvfb com um app de teste (pedido falado, clique real, confirmação falada, modo guia, digitação).
- Windows: o host (captura, mouse, teclado, overlay, observação do usuário) existe e passou em teste automático no Windows 11, só contra uma janela de teste. A sessão completa com o gateway ainda não foi provada.
- macOS (Mac mini, macOS 27, Apple Silicon): instala (`--install`), as permissões de Gravação de Tela, Acessibilidade e Monitoramento de Entrada são liberadas pelos diálogos do próprio macOS, o atalho global sobe e a sessão em modo guia abre, conecta ao gateway e grava quadros e eventos. Corrigidos nessa validação: alerta de erro fora da thread principal derrubava o processo, e `kCFAllocatorDefault` é NULL no macOS novo. Não provado: voz de ponta a ponta, porque esse Mac mini não tem dispositivo de entrada de áudio (`AudioQueueStart` falha com OSStatus -66680); falta também testar com microfone, overlay e cliques reais.
- Wayland: não suportado.
- Esc 2x e pausa por mouse estão cobertos por testes automáticos com um host simulado. Não foram provados com mouse e teclado físicos.

Site e instaladores: https://pilot.barroso.tec.br

## Instalar

Você precisa de uma chave do gateway (`bk-...`). Cada pessoa usa a própria.

### macOS

```sh
curl -fsSL -o barroso-pilot https://github.com/ruanbarroso/barroso-pilot/releases/latest/download/barroso-pilot-darwin-arm64
chmod +x barroso-pilot
PILOT_API_KEY=bk-... ./barroso-pilot --install
```

Em Mac Intel troque `darwin-arm64` por `darwin-amd64`.

### Linux (sessão X11)

```sh
sudo apt install xdotool xclip pulseaudio-utils
curl -fsSL -o barroso-pilot https://github.com/ruanbarroso/barroso-pilot/releases/latest/download/barroso-pilot-linux-amd64
chmod +x barroso-pilot
PILOT_API_KEY=bk-... ./barroso-pilot --install
```

Em ARM troque `linux-amd64` por `linux-arm64`.

### Windows

Baixe `barroso-pilot-windows-amd64.exe` (ou `-arm64`) da [última release](https://github.com/ruanbarroso/barroso-pilot/releases/latest) e rode em um terminal de Administrador:

```powershell
$env:PILOT_API_KEY = "bk-..."
.\barroso-pilot-windows-amd64.exe --install
```

O SmartScreen pode avisar, porque o binário não é assinado. Confira o hash com `SHA256SUMS`, publicado em cada release.

## Compilar

```sh
go build ./cmd/barroso-pilot
go test ./...
```

## Licença

MIT. Veja `LICENSE`.
