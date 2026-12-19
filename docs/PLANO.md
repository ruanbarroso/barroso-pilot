# Plano do Pilot (copiloto estilo Skydive)

Núcleo em `internal/pilot`: `sessao` (WebSocket Live do gateway, modelo `barroso-live`), `agente` (laço de frames, áudio, ferramentas, pausa), `politica` (modos, risco, Esc 2x, árbitro do mouse), `captura`, `ferramentas` (act, point, draw, clear, say, check, done) e `host` (interface por SO). A implementação por SO fica em `internal/plataforma`.

## Feito
- Linux X11: captura, XTest, observação de entrada do usuário por XInput2, overlay e barra.
- Modos guia, simulação e dirige; confirmação falada ou por Enter; Esc 2x; pausa por mouse e teclado.

## Falta
1. Windows (`SendInput`, GDI/DXGI, janela em camadas) e macOS (CGEvent, ScreenCaptureKit, NSWindow), cada um atrás da interface `host.Host`.
2. Prova com entrada física (uinput) de Esc 2x e da pausa por mouse.
3. Wayland (portais de captura e entrada remota).
