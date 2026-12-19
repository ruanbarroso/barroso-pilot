package agente

import (
	"math"
	"time"
)

// Porta decide quais blocos de áudio vão para a nuvem. Silêncio e ruído
// estável ficam de fora (custo e privacidade): abre quando a energia passa
// de max(piso, 2 x ruído de fundo), mantém aberta por `Cauda` depois da
// última fala e, ao abrir, entrega os blocos anteriores (pré-roll) para não
// cortar o começo da frase.
type Porta struct {
	Limiar float64       // RMS mínimo (PCM16); padrão 185
	Cauda  time.Duration // padrão 700 ms
	PreRol int           // blocos guardados; padrão 3

	aberta  bool
	ultima  time.Time
	pre     [][]byte
	ruido   []float64
	ruidoOK bool
}

// Resultado de uma decisão.
type Resultado struct {
	Enviar [][]byte // blocos a mandar agora, em ordem
	Abriu  bool     // a porta acabou de abrir (início de fala)
	Fechou bool     // a porta acabou de fechar (fim de fala)
}

// RMS de um bloco PCM s16le.
func RMS(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var soma float64
	for i := 0; i < n; i++ {
		v := float64(int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8))
		soma += v * v
	}
	return math.Sqrt(soma / float64(n))
}

// Bloco processa um bloco de áudio.
func (p *Porta) Bloco(agora time.Time, pcm []byte) Resultado {
	if p.Limiar == 0 {
		p.Limiar = 185
	}
	if p.Cauda == 0 {
		p.Cauda = 700 * time.Millisecond
	}
	if p.PreRol == 0 {
		p.PreRol = 3
	}
	r := RMS(pcm)
	lim := p.Limiar
	if p.ruidoOK {
		if v := 2 * p.piso(); v > lim {
			lim = v
		}
	}
	forte := r >= lim
	var out Resultado
	if forte {
		p.ultima = agora
		if !p.aberta {
			p.aberta = true
			out.Abriu = true
			out.Enviar = append(out.Enviar, p.pre...)
			p.pre = nil
		}
		out.Enviar = append(out.Enviar, pcm)
		return out
	}
	// Só o que não é fala alimenta a estimativa de ruído.
	p.ruido = append(p.ruido, r)
	if len(p.ruido) > 50 {
		p.ruido = p.ruido[1:]
	}
	p.ruidoOK = len(p.ruido) >= 10
	if p.aberta {
		out.Enviar = append(out.Enviar, pcm)
		if agora.Sub(p.ultima) >= p.Cauda {
			p.aberta = false
			out.Fechou = true
		}
		return out
	}
	p.pre = append(p.pre, pcm)
	if len(p.pre) > p.PreRol {
		p.pre = p.pre[1:]
	}
	return out
}

// piso é o percentil 20 das últimas amostras de ruído.
func (p *Porta) piso() float64 {
	c := append([]float64(nil), p.ruido...)
	for i := 1; i < len(c); i++ {
		for j := i; j > 0 && c[j] < c[j-1]; j-- {
			c[j], c[j-1] = c[j-1], c[j]
		}
	}
	return c[len(c)/5]
}
