package agente

import (
	"math"
	"testing"
	"time"
)

func tom(amp float64) []byte {
	b := make([]byte, 3200)
	for i := 0; i < 1600; i++ {
		v := int16(amp * math.Sin(float64(i)/5))
		b[2*i], b[2*i+1] = byte(uint16(v)), byte(uint16(v)>>8)
	}
	return b
}

func TestPorta(t *testing.T) {
	var p Porta
	t0 := time.Now()
	var enviados, abriu, fechou int
	passo := func(i int, amp float64) {
		r := p.Bloco(t0.Add(time.Duration(i)*100*time.Millisecond), tom(amp))
		enviados += len(r.Enviar)
		if r.Abriu {
			abriu++
		}
		if r.Fechou {
			fechou++
		}
	}
	for i := 0; i < 10; i++ { // silêncio: nada vai
		passo(i, 20)
	}
	if enviados != 0 {
		t.Fatalf("silêncio enviou %d", enviados)
	}
	for i := 10; i < 15; i++ { // fala
		passo(i, 3000)
	}
	if abriu != 1 || enviados < 5+3 {
		t.Fatalf("abriu=%d enviados=%d (esperava pré-roll)", abriu, enviados)
	}
	for i := 15; i < 30; i++ {
		passo(i, 20)
	}
	if fechou != 1 {
		t.Fatalf("fechou=%d", fechou)
	}
}
