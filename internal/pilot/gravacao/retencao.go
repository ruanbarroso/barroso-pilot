package gravacao

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// FormatoPasta é o nome da pasta de uma sessão: AAAA-MM-DD_HH-MM-SS.
const FormatoPasta = "2006-01-02_15-04-05"

// Limites padrão da retenção.
const (
	DiasPadrao  = 7
	BytesPadrao = int64(2) << 30
)

type sessaoDisco struct {
	nome   string
	quando time.Time
	bytes  int64
}

// dataDaPasta lê a data do nome. Só pastas com nome de sessão entram na
// retenção: nada que o usuário tenha posto ali por conta própria é apagado.
func dataDaPasta(nome string) (time.Time, bool) {
	if len(nome) < len(FormatoPasta) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(FormatoPasta, nome[:len(FormatoPasta)], time.Local)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func tamanhoPasta(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if i, err := d.Info(); err == nil {
			total += i.Size()
		}
		return nil
	})
	return total
}

func listar(raiz string) []sessaoDisco {
	es, err := os.ReadDir(raiz)
	if err != nil {
		return nil
	}
	var out []sessaoDisco
	for _, e := range es {
		if !e.IsDir() {
			continue
		}
		t, ok := dataDaPasta(e.Name())
		if !ok {
			continue
		}
		out = append(out, sessaoDisco{nome: e.Name(), quando: t, bytes: tamanhoPasta(filepath.Join(raiz, e.Name()))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].quando.Before(out[j].quando) })
	return out
}

// Limpar aplica a retenção em raiz: apaga as sessões com mais de dias dias e,
// enquanto o total passar de maxBytes, as mais antigas. A pasta manter (a
// sessão em curso) nunca é apagada. Devolve os nomes apagados.
func Limpar(raiz string, agora time.Time, dias int, maxBytes int64, manter string) []string {
	var apagadas []string
	var ficam []sessaoDisco
	var total int64
	corte := agora.Add(-time.Duration(dias) * 24 * time.Hour)
	for _, s := range listar(raiz) {
		if s.nome != manter && dias > 0 && s.quando.Before(corte) {
			if os.RemoveAll(filepath.Join(raiz, s.nome)) == nil {
				apagadas = append(apagadas, s.nome)
				continue
			}
		}
		ficam = append(ficam, s)
		total += s.bytes
	}
	if maxBytes <= 0 {
		return apagadas
	}
	for _, s := range ficam {
		if total <= maxBytes {
			break
		}
		if s.nome == manter {
			continue
		}
		if os.RemoveAll(filepath.Join(raiz, s.nome)) == nil {
			apagadas = append(apagadas, s.nome)
			total -= s.bytes
		}
	}
	return apagadas
}
