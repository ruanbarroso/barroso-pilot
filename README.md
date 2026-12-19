# Barroso Pilot

Assistente de voz que usa os modelos do [Barroso Keys](https://keys.barroso.tec.br) (gateway BK). Código aberto, licença MIT.

Projeto independente. Não é afiliado, patrocinado nem endossado pela OpenAI.

> Estado: pré-lançamento (`-bp.N`). O binário já instala, atualiza e fala com o gateway. A visão de tela e o modo guia estão em desenvolvimento.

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
