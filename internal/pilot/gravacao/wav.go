package gravacao

import (
	"encoding/binary"
	"os"
)

// wav grava PCM s16le mono. O cabeçalho é escrito com tamanho zero e corrigido
// de tempos em tempos e ao fechar, para o arquivo servir mesmo se o processo
// morrer no meio da sessão.
type wav struct {
	f       *os.File
	taxa    int
	dados   int64
	acertou int64
}

func criarWAV(caminho string, taxa int) (*wav, error) {
	f, err := os.Create(caminho)
	if err != nil {
		return nil, err
	}
	w := &wav{f: f, taxa: taxa}
	if _, err := f.Write(w.cabecalho()); err != nil {
		f.Close()
		return nil, err
	}
	return w, nil
}

func (w *wav) cabecalho() []byte {
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+w.dados))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1) // PCM
	binary.LittleEndian.PutUint16(h[22:], 1) // mono
	binary.LittleEndian.PutUint32(h[24:], uint32(w.taxa))
	binary.LittleEndian.PutUint32(h[28:], uint32(w.taxa*2))
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(w.dados))
	return h
}

// escrever acrescenta amostras e devolve quantos bytes foram ao disco.
func (w *wav) escrever(pcm []byte) int {
	n, err := w.f.Write(pcm)
	if err != nil {
		return 0
	}
	w.dados += int64(n)
	// a cada ~10 s de áudio o cabeçalho volta a refletir o tamanho real
	if w.dados-w.acertou >= int64(w.taxa*2*10) {
		w.acertar()
	}
	return n
}

func (w *wav) acertar() {
	w.acertou = w.dados
	_, _ = w.f.WriteAt(w.cabecalho(), 0)
}

// segundos é a duração gravada.
func (w *wav) segundos() float64 {
	return float64(w.dados) / float64(w.taxa*2)
}

func (w *wav) fechar() {
	w.acertar()
	_ = w.f.Close()
}
