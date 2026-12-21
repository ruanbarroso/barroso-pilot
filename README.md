# Barroso Pilot

Copiloto de computador por voz, no estilo do Skydive da OpenAI, usando os modelos do [Barroso Keys](https://keys.barroso.tec.br) (gateway BK) com a sua chave `bk-...`. Você fala, o Pilot vê a tela, mostra onde clicar e, se você deixar, faz. Código aberto, licença MIT.

Projeto independente. Não é afiliado, patrocinado nem endossado pela OpenAI.

## Como usar

Dois toques rápidos em Ctrl+Alt (esquerdos) abrem a sessão; dois toques de novo fecham. Fale normalmente.

| Modo | O que faz |
|---|---|
| `guia` | Aponta e desenha na tela. Nunca clica nem digita. |
| `simulacao` | Mostra o que faria, sem executar. |
| `dirige` (padrão) | Clica, digita e rola sem pedir confirmação (YOLO): se você pediu para enviar, apagar ou pagar, ele faz. Você para com Stop, Esc duas vezes ou mexendo no mouse. Senha, login e CAPTCHA continuam com você. |
| `cauteloso` | Igual ao `dirige`, mas pede "sim" falado (ou Enter) antes de enviar, pagar, apagar e bloqueia comandos perigosos. Ative com `"pilot_mode": "cauteloso"` no `config.json`. |

Esc duas vezes para tudo. Mexer no mouse ou digitar durante uma ação pausa o Pilot. O modo vem de `pilot_mode` em `~/.barroso-pilot/config.json` ou de `--modo`. `barroso-pilot --pilot` abre uma sessão agora, sem atalho. O ditado antigo continua em `--ditado`.

## O que funciona hoje

- Linux em sessão X11: ouvir, ver a tela, apontar, clicar, digitar, rolar, overlay e barra de estado. Provado em Xvfb com um app de teste (pedido falado, clique real, confirmação falada, modo guia, digitação).
- Windows: o host (captura, mouse, teclado, overlay, observação do usuário) existe e passou em teste automático no Windows 11, só contra uma janela de teste. A sessão completa com o gateway ainda não foi provada.
- macOS: o host está escrito e compila, mas ainda não rodou num Mac (tela bloqueada na hora do teste; exige permissões de Gravação de Tela, Acessibilidade e Monitoramento de Entrada). Não provado.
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
