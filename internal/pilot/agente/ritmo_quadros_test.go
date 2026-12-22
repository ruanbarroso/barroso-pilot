package agente

import (
	"testing"
	"time"
)

func TestRitmoQuadros(t *testing.T) {
	casos := []struct {
		fps                  float64
		ativo, parado, passo time.Duration
	}{
		{0, time.Second, 2 * time.Second, 500 * time.Millisecond},
		{-3, time.Second, 2 * time.Second, 500 * time.Millisecond},
		{0.2, time.Second, 2 * time.Second, 500 * time.Millisecond},
		{1, time.Second, 2 * time.Second, 500 * time.Millisecond},
		{2, 500 * time.Millisecond, 2 * time.Second, 250 * time.Millisecond},
		{4, 250 * time.Millisecond, 2 * time.Second, 125 * time.Millisecond},
		{30, 250 * time.Millisecond, 2 * time.Second, 125 * time.Millisecond},
	}
	for _, c := range casos {
		a, p, s := ritmoQuadros(c.fps)
		if a != c.ativo || p != c.parado || s != c.passo {
			t.Errorf("ritmoQuadros(%v) = %v %v %v; quer %v %v %v", c.fps, a, p, s, c.ativo, c.parado, c.passo)
		}
	}
}
