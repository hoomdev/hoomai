// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre
// `hoom task done` (CA-850): en un worktree de tarea con sus hallazgos medium
// archivados (en el .hoom/archivo/ del worktree), el tope de
// findings.max_pendientes cuenta igual que con los sueltos: niega con el
// mismo texto un medium por encima del tope y deja pasar en el borde, y una
// resolucion archivada cierra como una suelta. El .hoom/archivo/ del
// checkout principal no es el arbol de la tarea.
//
// Usa los fixtures de ciclo_de_review_acotado_test.go (crLista, crHallazgo,
// crReadyTope, crReadyOK). Escritos desde el spec, sin leer la
// implementacion. Todo identificador lleva el prefijo lam.
package taskcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hoomdev/hoomai/internal/finding"
)

// lamArchivo es el archivo de tarea de estos tests, relativo al arbol.
const lamArchivo = ".hoom/archivo/2026/precios.jsonl"

type lamRegistro struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// lamArchivar mueve los registros sueltos rels (relativos a dir, con barras)
// al archivo de tarea de dir: una linea por registro con sus bytes tal cual,
// y borra el suelto.
func lamArchivar(t *testing.T, dir string, rels ...string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(lamArchivo))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.Write(prev)
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("fixture: el registro suelto %s existe: %v", rel, err)
		}
		sum := sha256.Sum256(raw)
		line, err := json.Marshal(lamRegistro{Ruta: rel, SHA256: hex.EncodeToString(sum[:]), Texto: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
}

func lamHallazgoRel(id string) string   { return ".hoom/findings/" + id + ".json" }
func lamResolucionRel(id string) string { return ".hoom/findings/" + id + ".res.json" }

// lamTres registra en wt tres medium abiertos (de la tarea, de otra y sin
// tarea) y un low de la tarea, y archiva los que archivar elige por indice
// (0 el propio, 1 el de otra, 2 el sin tarea).
func lamTres(t *testing.T, wt string, archivar ...int) {
	t.Helper()
	ids := []string{
		crHallazgo(t, wt, "medium", crSlug).ID,
		crHallazgo(t, wt, "medium", "otra").ID,
		crHallazgo(t, wt, "medium", "").ID,
	}
	crHallazgo(t, wt, "low", crSlug) // un low no cuenta
	var rels []string
	for _, i := range archivar {
		rels = append(rels, lamHallazgoRel(ids[i]))
	}
	if len(rels) > 0 {
		lamArchivar(t, wt, rels...)
	}
}

// CA-850: los tres medium archivados en el worktree de la tarea, con tope 2:
// Ready y task done niegan con el mismo texto que con los sueltos (3 medium,
// tope 2); --force lo salta.
func TestCA850_TaskDoneNiegaSobreElTopeConLosMediumArchivados(t *testing.T) {
	root, _ := crLista(t, "findings:\n  block_on: high\n  max_pendientes: 2\n", func(wt string) {
		lamTres(t, wt, 0, 1, 2)
	})
	crReadyTope(t, "CA-850", root, 3, 2)
	if err := Done(root, crSlug, "main", true); err != nil {
		t.Fatalf("CA-850: --force salta el tope tambien con lo archivado: %v", err)
	}
}

// CA-850: el borde: con tope 3 y los tres medium archivados, pasa y task
// done cierra, como con los sueltos.
func TestCA850_TaskDoneEnElBordeDelTopeConLosMediumArchivados(t *testing.T) {
	root, _ := crLista(t, "findings:\n  block_on: high\n  max_pendientes: 3\n", func(wt string) {
		lamTres(t, wt, 0, 1, 2)
	})
	crReadyOK(t, "CA-850", root)
	if err := Done(root, crSlug, "main", false); err != nil {
		t.Fatalf("CA-850: con 3 medium y tope 3, task done cierra con lo archivado: %v", err)
	}
}

// CA-850: archivados en parte (el propio archivado y los otros sueltos, o al
// reves) se cuentan juntos: 3 medium con tope 2 niega igual; con tope 3
// pasa.
func TestCA850_TaskDoneCuentaSueltosYArchivadosJuntos(t *testing.T) {
	for _, c := range []struct {
		nombre   string
		archivar []int
	}{
		{"el propio archivado", []int{0}},
		{"los ajenos archivados", []int{1, 2}},
	} {
		root, _ := crLista(t, "findings:\n  block_on: high\n  max_pendientes: 2\n", func(wt string) {
			lamTres(t, wt, c.archivar...)
		})
		crReadyTope(t, "CA-850 ("+c.nombre+")", root, 3, 2)
		root, _ = crLista(t, "findings:\n  block_on: high\n  max_pendientes: 3\n", func(wt string) {
			lamTres(t, wt, c.archivar...)
		})
		crReadyOK(t, "CA-850 ("+c.nombre+")", root)
	}
}

// CA-850: una resolucion archivada cierra el medium propio (archivado o
// suelto) como una suelta: con tope 0 la tarea pasa porque ya no tiene un
// medium abierto propio. Y una resolucion suelta cierra un medium propio
// archivado.
func TestCA850_TaskDoneConLaResolucionArchivada(t *testing.T) {
	for _, c := range []struct {
		nombre               string
		hallazgo, resolucion bool // archivar cada uno
	}{
		{"hallazgo y resolucion archivados", true, true},
		{"hallazgo suelto, resolucion archivada", false, true},
		{"hallazgo archivado, resolucion suelta", true, false},
	} {
		root, _ := crLista(t, "findings:\n  block_on: high\n  max_pendientes: 0\n", func(wt string) {
			crHallazgo(t, wt, "medium", "otra")
			propio := crHallazgo(t, wt, "medium", crSlug)
			if _, err := finding.Resolve(wt, propio.ID, "corregido", "el commit abc lo arregla", "Ana"); err != nil {
				t.Fatal(err)
			}
			var rels []string
			if c.hallazgo {
				rels = append(rels, lamHallazgoRel(propio.ID))
			}
			if c.resolucion {
				rels = append(rels, lamResolucionRel(propio.ID))
			}
			lamArchivar(t, wt, rels...)
		})
		crReadyOK(t, "CA-850 ("+c.nombre+")", root)
		if err := Done(root, crSlug, "main", false); err != nil {
			t.Fatalf("CA-850 (%s): task done cierra: un medium propio resuelto no cuenta: %v", c.nombre, err)
		}
	}
}

// CA-850: el tope lee el .hoom/archivo/ del arbol de la tarea, no el del
// checkout principal: dos medium archivados en la raiz no cuentan.
func TestCA850_TaskDoneNoLeeElArchivoDeLaRaiz(t *testing.T) {
	root, _ := crLista(t, "findings:\n  block_on: high\n  max_pendientes: 1\n", func(wt string) {
		crHallazgo(t, wt, "medium", crSlug)
	})
	a := crHallazgo(t, root, "medium", "otra")
	b := crHallazgo(t, root, "medium", "")
	lamArchivar(t, root, lamHallazgoRel(a.ID), lamHallazgoRel(b.ID))
	crReadyOK(t, "CA-850", root)
}
