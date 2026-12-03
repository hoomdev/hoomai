package verdict

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/hoomfs"
)

// UltimoCompleto is LatestComplete(LoadAllWithWarnings(projectDir)) without
// reading every verdict (lo-cerrado-no-cuesta, hoom check desde el mas
// nuevo). A verdict hoom wrote is named after the second of its created_at
// (EsNombre), so the names are walked from the newest to the oldest one
// second at a time, and the walk stops at the first second that has a
// complete verdict it could read; inside that second created_at decides, as
// in LatestComplete (a tie goes to the later name, as LoadAllWithWarnings'
// stable order does).
//
// When some file in .hoom/verdicts has a name that is not EsNombre, or a
// verdict read does not carry in its name the second of its created_at, it
// reads them all, as before. alguno says whether any verdict was read (all
// of them partial when ref is nil); warnings are only those of the files it
// got to read, in LoadAllWithWarnings' words.
func UltimoCompleto(projectDir string) (ref *Verdict, alguno bool, warnings []string, err error) {
	ref, alguno, warnings, ok, err := ultimoPorNombre(projectDir)
	if err != nil || ok {
		return ref, alguno, warnings, err
	}
	all, warnings, err := LoadAllWithWarnings(projectDir)
	if err != nil {
		return nil, false, nil, err
	}
	return LatestComplete(all), len(all) > 0, warnings, nil
}

// ultimoPorNombre is UltimoCompleto's walk by names; ok false when it has to
// read them all. The archived verdicts of the task files enter the walk by
// their names, as the loose ones (lo-archivado-se-lee): the reference is the
// one LatestComplete gives over the union.
func ultimoPorNombre(projectDir string) (ref *Verdict, alguno bool, warnings []string, ok bool, err error) {
	a := archivo.Leer(projectDir)
	r, err := hoomfs.AbrirRuta(projectDir, ".hoom", "verdicts")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r = nil
	case err != nil:
		return nil, false, nil, false, err
	default:
		defer r.Close()
	}
	sueltos := map[string]bool{}
	var nombres []string
	if r != nil {
		entries, err := hoomfs.ListarEn(r)
		if err != nil {
			return nil, false, nil, false, err
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if !EsNombre(e.Name()) {
				return nil, false, nil, false, nil
			}
			sueltos[e.Name()] = true
			nombres = append(nombres, e.Name())
		}
	}
	for _, n := range a.Nombres("verdicts") {
		if !EsNombre(n) {
			return nil, false, nil, false, nil
		}
		if !sueltos[n] {
			nombres = append(nombres, n)
		}
	}
	// leer is the verdict that counts for nombre: the loose one or the
	// archived record (archivo.Archivados.Resolver)
	leer := func(nombre string) ([]byte, error) {
		var e archivo.Entrada
		var avisos []string
		if sueltos[nombre] {
			raw, err := hoomfs.LeerRegularEn(r, nombre, maxVerdict)
			e, avisos = a.Resolver("verdicts", nombre, &hoomfs.Entrada{Nombre: nombre, Contenido: raw, Err: err}, maxVerdict)
		} else {
			e, avisos = a.Resolver("verdicts", nombre, nil, maxVerdict)
		}
		warnings = append(warnings, avisos...)
		return e.Contenido, e.Err
	}
	sort.Sort(sort.Reverse(sort.StringSlice(nombres)))
	for i := 0; i < len(nombres); {
		seg := nombres[i][:len(idFecha)]
		j := i
		var mejor *Verdict
		mejorNombre := ""
		for ; j < len(nombres) && nombres[j][:len(idFecha)] == seg; j++ {
			raw, err := leer(nombres[j])
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("veredicto ilegible %s: %v", nombres[j], err))
				continue
			}
			var v Verdict
			if err := json.Unmarshal(raw, &v); err != nil {
				warnings = append(warnings, fmt.Sprintf("veredicto ilegible %s: %v", nombres[j], err))
				continue
			}
			if v.CreatedAt.UTC().Format(idFecha) != seg {
				return nil, false, nil, false, nil
			}
			alguno = true
			if v.IsPartial() {
				continue
			}
			if mejor == nil || v.CreatedAt.After(mejor.CreatedAt) ||
				(v.CreatedAt.Equal(mejor.CreatedAt) && nombres[j] > mejorNombre) {
				mejor, mejorNombre = &v, nombres[j]
			}
		}
		if mejor != nil {
			sort.Strings(warnings) // in name order, as LoadAllWithWarnings
			return mejor, true, warnings, true, nil
		}
		i = j
	}
	sort.Strings(warnings)
	return nil, alguno, warnings, true, nil
}
