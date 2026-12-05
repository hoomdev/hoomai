package itemcmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/sellado"
)

// Traslado is what sealing the task slug in root moved and git does not
// have yet (lo-cerrado-se-archiva, findings 57e0df and e7f0f9): its task
// file, .hoom/archivo/<AAAA>/<slug>.jsonl in any year, when it has something
// uncommitted, and the loose files deleted from the tree whose record it
// holds with the bytes they have in HEAD. Also the loose files of the task
// deleted from the tree whose record a task file of HEAD already holds with
// those bytes, whatever its name (finding 42cf1c): sealing only deleted
// them. Saving the card commits them together, so the move is never left
// half in git.
//
// A line of the task file not in HEAD that is a record of another task, of
// none, or no record at all is an error that names it: saving a card never
// commits evidence of another one. The task of a line is read from its own
// bytes, not from the copy that wins in the union (finding 4f3f50).
func Traslado(root, slug string) ([]string, error) {
	if !archivo.EsNombreDeTarea(slug) {
		return nil, nil
	}
	base := filepath.Join(root, ".hoom", archivo.Dir)
	anios, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(anios, func(i, j int) bool { return anios[i].Name() < anios[j].Name() })
	var out []string
	var u *sellado.Union
	leer := func() error {
		var err error
		if u == nil {
			u, err = sellado.Leer(root)
		}
		return err
	}
	var candidatas []archivo.Linea // archived records whose loose file may be gone
	for _, a := range anios {
		if !a.IsDir() || !archivo.EsArchivoDeTarea(a.Name(), slug+".jsonl") {
			continue
		}
		rel := ".hoom/" + archivo.Dir + "/" + a.Name() + "/" + slug + ".jsonl"
		abs := filepath.Join(root, filepath.FromSlash(rel))
		fi, err := os.Lstat(abs)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("el archivo de tarea %s no es un archivo regular", rel)
		}
		f, err := hoomfs.AbrirRegular(abs)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		_, err = buf.ReadFrom(f)
		f.Close()
		if err != nil {
			return nil, err
		}
		raw := buf.Bytes()
		enHead, existe, err := gitx.ShowFile(root, "HEAD", rel)
		if err != nil {
			return nil, err
		}
		lineas, ilegibles := archivo.LeerLineas(raw)
		if !existe || !bytes.Equal(enHead, raw) {
			// what is new in it has to be the card's
			viejas := map[string]bool{}
			if existe {
				for _, l := range bytes.Split(enHead, []byte("\n")) {
					viejas[string(l)] = true
				}
			}
			todas := bytes.Split(raw, []byte("\n"))
			var ajenas []string
			for _, n := range ilegibles {
				if !viejas[string(todas[n-1])] {
					ajenas = append(ajenas, fmt.Sprintf("%s:%d (ilegible)", rel, n))
				}
			}
			for _, l := range lineas {
				if viejas[string(todas[l.Num-1])] {
					continue
				}
				if err := leer(); err != nil {
					return nil, err
				}
				if t := u.TareaDeRegistro(l.Ruta, l.Texto); t != slug {
					de := "de ninguna tarea"
					if t != "" {
						de = "de " + t
					}
					ajenas = append(ajenas, fmt.Sprintf("%s:%d (%s, %s)", rel, l.Num, l.Ruta, de))
				}
			}
			if len(ajenas) > 0 {
				return nil, fmt.Errorf("el archivo de tarea %s tiene lineas sin commitear que no son de la tarjeta %s: %s; no se guarda nada",
					rel, slug, strings.Join(ajenas, ", "))
			}
			out = append(out, rel)
		}
		candidatas = append(candidatas, lineas...)
	}
	// and the ones of the task that a task file of HEAD holds, any name
	enHead, err := sellado.LineasEnHead(root)
	if err != nil {
		return nil, err
	}
	for _, l := range enHead {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(l.Ruta))); !errors.Is(err, fs.ErrNotExist) {
			continue // its loose file is there: nothing to commit
		}
		if err := leer(); err != nil {
			return nil, err
		}
		if u.TareaDeRegistro(l.Ruta, l.Texto) == slug {
			candidatas = append(candidatas, l)
		}
	}
	// the loose files that left the tree with the bytes of HEAD
	var idas []archivo.Linea
	var rutas []string
	for _, l := range candidatas {
		if !l.Sano {
			continue
		}
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(l.Ruta))); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		idas = append(idas, l)
		rutas = append(rutas, l.Ruta)
	}
	if len(idas) == 0 {
		return out, nil
	}
	sueltos, err := sellado.BytesEnHead(root, rutas)
	if err != nil {
		return nil, err
	}
	for _, l := range idas {
		if suelto, ok := sueltos[l.Ruta]; ok && bytes.Equal(suelto, l.Texto) && !contiene(out, l.Ruta) {
			out = append(out, l.Ruta)
		}
	}
	return out, nil
}

func contiene(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
