package agente

import "time"

// Limites do ritmo de vídeo. O padrão (fps 0) é o de sempre: até 1 quadro por
// segundo enquanto há atividade e 1 a cada 2 s parado. O Gemini Live recebe
// os quadros como JPEG avulsos por websocket (realtimeInput.video); WebRTC ou
// H.264 dependeriam do servidor e não são possíveis por esse canal, então o
// ganho de fluidez vem de mandar mais JPEGs, só quando a tela mudou.
const (
	fpsMin = 1.0
	fpsMax = 4.0
)

// ritmoQuadros devolve o intervalo mínimo entre quadros com atividade, parado e
// o passo do relógio do laço. fps fora de 0 é limitado a fpsMin..fpsMax.
func ritmoQuadros(fps float64) (ativo, parado, passo time.Duration) {
	if fps <= 0 {
		return time.Second, 2 * time.Second, 500 * time.Millisecond
	}
	if fps < fpsMin {
		fps = fpsMin
	}
	if fps > fpsMax {
		fps = fpsMax
	}
	ativo = time.Duration(float64(time.Second) / fps)
	parado = 2 * time.Second
	passo = ativo / 2
	if passo > 500*time.Millisecond {
		passo = 500 * time.Millisecond
	}
	return ativo, parado, passo
}
