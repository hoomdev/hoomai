// Tests adversariales del spec .hoom/specs/lo-cerrado-se-archiva.md sobre la
// historia de la tarjeta (hallazgo d0bcab), escritos desde el spec y los
// helpers de este paquete, sin leer la implementacion:
//
//   - CA-873: boardcmd.TimelineFor da las mismas entradas antes y despues
//     cuando un registro se copia a un archivo de tarea en un commit y su
//     suelto se borra en el siguiente (el commit del borrado no toca el
//     archivo de tarea), y cuando el archivo de tarea se renombra despues del
//     sellado (no importa donde este hoy). El borrado de un suelto que no
//     quedo archivado con los mismos bytes sigue dando su entrada.
//
// Usa lamHistoria, lamArchivar y lamKindsCompletos de
// lo_archivado_se_lee_tarjeta_test.go y los helpers hi* de historia_test.go.
// Todo identificador lleva el prefijo lca.
package boardcmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// lcaMisma exige que dos historias tengan las mismas entradas (todos sus
// campos, en el mismo orden), las mismas notas y la misma card.
func lcaMisma(t *testing.T, caso string, antes, despues Timeline) {
	t.Helper()
	if a, b := lamJSON(t, antes.Entries), lamJSON(t, despues.Entries); a != b {
		t.Fatalf("CA-873: %s: TimelineFor da las mismas entradas:\nantes:\n%s\ndespues:\n%s", caso, hiListado(antes), hiListado(despues))
	}
	if !reflect.DeepEqual(antes.Notes, despues.Notes) {
		t.Fatalf("CA-873: %s: las notas no cambian: %q -> %q", caso, antes.Notes, despues.Notes)
	}
	if lamJSON(t, antes.Card) != lamJSON(t, despues.Card) {
		t.Fatalf("CA-873: %s: la card no cambia:\nantes:   %s\ndespues: %s", caso, lamJSON(t, antes.Card), lamJSON(t, despues.Card))
	}
}

// lcaRaiz arma la tarjeta precios en la raiz con su historia completa.
func lcaRaiz(t *testing.T, d0 time.Time) (string, []string, func(float64) time.Time) {
	t.Helper()
	root := bdRepo(t, "")
	h := func(n float64) time.Time { return d0.Add(time.Duration(n * float64(time.Hour))) }
	bdItemArchivo(t, root, bdSlug, "Precios", "")
	hiCommit(t, root, "alta del item de precios", h(0), hiHenry)
	rels := lamHistoria(t, root, h)
	return root, rels, h
}

func lcaBorrar(t *testing.T, dir string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
}

// CA-873: la aprobacion se copia al archivo de tarea en un commit (el suelto
// sigue) y su suelto se borra en el siguiente, que no toca el archivo de
// tarea: despues de cada commit, las mismas entradas que antes.
func TestCA873_AprobacionCopiadaYDespuesBorrada(t *testing.T) {
	root, rels, h := lcaRaiz(t, time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC))
	aprob := rels[0]
	if !strings.HasPrefix(aprob, ".hoom/approvals/") {
		t.Fatalf("fixture: el primer registro es la aprobacion: %s", aprob)
	}
	antes := hiTimeline(t, "CA-873", root)
	lamKindsCompletos(t, "aprobacion copiada", antes)

	lamArchivar(t, root, ".hoom/archivo/2026/precios.jsonl", false, aprob)
	hiCommit(t, root, "copia la aprobacion al archivo de tarea", h(8), hiAgente)
	lcaMisma(t, "despues de copiar la aprobacion", antes, hiTimeline(t, "CA-873", root))

	lcaBorrar(t, root, aprob)
	hiCommit(t, root, "borra la aprobacion suelta", h(9), hiHenry)
	lcaMisma(t, "despues de borrar el suelto en otro commit", antes, hiTimeline(t, "CA-873", root))
}

// CA-873 (hostil): todos los registros de la tarjeta se copian a un archivo
// de tarea con otro nombre (en cualquier archivo de tarea) en un commit, y
// sus sueltos se borran en dos commits siguientes: las mismas entradas.
func TestCA873_TodoCopiadoYBorradoEnCommitsSiguientes(t *testing.T) {
	root, rels, h := lcaRaiz(t, time.Date(2026, 9, 23, 10, 0, 0, 0, time.UTC))
	antes := hiTimeline(t, "CA-873", root)
	lamKindsCompletos(t, "todo copiado", antes)

	lamArchivar(t, root, ".hoom/archivo/2026/otro-nombre.jsonl", false, rels...)
	hiCommit(t, root, "copia todo", h(8), "")
	lcaMisma(t, "despues de copiar todo", antes, hiTimeline(t, "CA-873", root))

	mitad := len(rels) / 2
	lcaBorrar(t, root, rels[:mitad]...)
	hiCommit(t, root, "borra la mitad de los sueltos", h(9), hiAgente)
	lcaMisma(t, "despues de borrar la mitad", antes, hiTimeline(t, "CA-873", root))

	lcaBorrar(t, root, rels[mitad:]...)
	hiCommit(t, root, "borra el resto de los sueltos", h(10), hiHenry)
	lcaMisma(t, "despues de borrar el resto", antes, hiTimeline(t, "CA-873", root))
}

// CA-873: el archivo de tarea se renombra (a otro nombre y otro anio)
// despues del sellado: la historia sigue igual, aunque hoy el archivo este
// en otro lado y el commit del sellado lo tenga con su nombre de antes.
func TestCA873_ArchivoDeTareaRenombradoDespuesDelSellado(t *testing.T) {
	root, rels, h := lcaRaiz(t, time.Date(2026, 9, 24, 10, 0, 0, 0, time.UTC))
	antes := hiTimeline(t, "CA-873", root)
	lamKindsCompletos(t, "renombrado", antes)

	lamArchivar(t, root, ".hoom/archivo/2026/precios.jsonl", true, rels...)
	hiCommit(t, root, "sella precios", h(8), hiAgente)
	lcaMisma(t, "despues del sellado", antes, hiTimeline(t, "CA-873", root))

	if err := os.MkdirAll(filepath.Join(root, ".hoom", "archivo", "2025"), 0o755); err != nil {
		t.Fatal(err)
	}
	bdGit(t, root, "mv", ".hoom/archivo/2026/precios.jsonl", ".hoom/archivo/2025/precios-viejo.jsonl")
	hiCommit(t, root, "renombra el archivo de tarea", h(9), hiHenry)
	lcaMisma(t, "despues de renombrar el archivo de tarea", antes, hiTimeline(t, "CA-873", root))
}

// lcaNuevas son las entradas de despues que no estaban antes (comparadas
// por todos sus campos).
func lcaNuevas(t *testing.T, antes, despues Timeline) []TimelineEntry {
	t.Helper()
	habia := map[string]int{}
	for _, e := range antes.Entries {
		raw, _ := json.Marshal(e)
		habia[string(raw)]++
	}
	var out []TimelineEntry
	for _, e := range despues.Entries {
		raw, _ := json.Marshal(e)
		if habia[string(raw)] > 0 {
			habia[string(raw)]--
			continue
		}
		out = append(out, e)
	}
	return out
}

// lcaBorroAprobacion es la entrada que hoy da el borrado de la aprobacion
// suelta del spec (hallazgo d0bcab).
const lcaBorroAprobacion = "se borro una aprobacion del spec"

// CA-873: el borrado de un suelto que no esta archivado sigue entrando, como
// hoy: borrar en un commit la aprobacion suelta del spec, sin archivarla, da
// en la historia de despues una entrada nueva de aprobacion, `se borro una
// aprobacion del spec`, que antes no estaba.
func TestCA873_BorradoDeUnSueltoNoArchivadoSigueEntrando(t *testing.T) {
	root, rels, h := lcaRaiz(t, time.Date(2026, 9, 25, 10, 0, 0, 0, time.UTC))
	aprob := rels[0]
	if !strings.HasPrefix(aprob, ".hoom/approvals/") {
		t.Fatalf("fixture: el primer registro es la aprobacion: %s", aprob)
	}
	if _, err := os.Stat(filepath.Join(root, ".hoom", "archivo")); err == nil {
		t.Fatalf("fixture: no hay archivo de tarea: la aprobacion no esta archivada")
	}
	antes := hiTimeline(t, "CA-873", root)
	for _, e := range hiDeKind(antes, KindAprobacion) {
		if e.Plain == lcaBorroAprobacion {
			t.Fatalf("fixture: antes del borrado no hay entrada %q:\n%s", lcaBorroAprobacion, hiListado(antes))
		}
	}
	lcaBorrar(t, root, aprob)
	hiCommit(t, root, "borra la aprobacion suelta sin archivarla", h(8), hiHenry)
	despues := hiTimeline(t, "CA-873", root)
	for _, e := range lcaNuevas(t, antes, despues) {
		if e.Kind == KindAprobacion && e.Plain == lcaBorroAprobacion {
			return
		}
	}
	t.Fatalf("CA-873: el borrado de la aprobacion suelta que no esta archivada sigue dando su entrada %q:\nantes:\n%s\ndespues:\n%s",
		lcaBorroAprobacion, hiListado(antes), hiListado(despues))
}

// CA-873 (hostil): un suelto cuya copia archivada tiene OTROS bytes no quedo
// archivado: su borrado sigue dando su entrada.
func TestCA873_BorradoConUnaCopiaDistintaArchivadaSigueEntrando(t *testing.T) {
	root, rels, h := lcaRaiz(t, time.Date(2026, 9, 26, 10, 0, 0, 0, time.UTC))
	review := rels[len(rels)-1]
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(review)))
	if err != nil {
		t.Fatal(err)
	}
	otra := append(append([]byte{}, raw...), ' ')
	p := filepath.Join(root, ".hoom", "archivo", "2026", "precios.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, lamLinea(t, review, otra), 0o644); err != nil {
		t.Fatal(err)
	}
	hiCommit(t, root, "una copia distinta de la review", h(8), "")
	antes := hiTimeline(t, "CA-873", root)
	lcaBorrar(t, root, review)
	hiCommit(t, root, "borra la review suelta", h(9), hiHenry)
	despues := hiTimeline(t, "CA-873", root)
	if len(lcaNuevas(t, antes, despues)) == 0 {
		t.Fatalf("CA-873: el borrado de un suelto archivado con otros bytes sigue dando su entrada:\nantes:\n%s\ndespues:\n%s", hiListado(antes), hiListado(despues))
	}
}
