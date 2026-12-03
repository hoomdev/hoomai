// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre la
// tarjeta (boardcmd), escritos desde el spec y los helpers de este paquete,
// sin leer la implementacion:
//
//   - CA-848: el detalle de la tarjeta (DetailFor, sus paths) muestra la ruta
//     de un registro que solo existe archivado como `<archivo>:<linea>
//     (<ruta>)`; un registro suelto (o suelto y archivado con los mismos
//     bytes) se sigue mostrando como hoy, y la card no cambia.
//   - CA-849: TimelineFor da las mismas entradas (y las mismas notas, la
//     misma telemetria y la misma card) antes y despues de un commit que mueve
//     los veredictos, hallazgos, resoluciones, reviews y la aprobacion de la
//     tarjeta de sueltos a un archivo de tarea: ese commit no agrega ni quita
//     entradas. En el espacio de trabajo y en la raiz, todo de una vez o en
//     dos commits.
//
// El archivo de tarea lo arma el test: una linea por registro, un objeto con
// exactamente ruta, sha256 y texto (los bytes del suelto), terminada en \n,
// en .hoom/archivo/<AAAA>/<nombre>.jsonl. Todo identificador lleva el
// prefijo lam.
package boardcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// lamRegistro es una linea del archivo de tarea, con sus tres claves en el
// orden del contrato.
type lamRegistro struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// lamLinea es la linea del archivo de tarea del registro ruta con bytes raw.
func lamLinea(t *testing.T, ruta string, raw []byte) []byte {
	t.Helper()
	sum := sha256.Sum256(raw)
	line, err := json.Marshal(lamRegistro{Ruta: ruta, SHA256: hex.EncodeToString(sum[:]), Texto: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	return append(line, '\n')
}

// lamArchivar agrega al archivo de tarea archivo (relativo a dir, con
// barras) una linea por cada registro suelto rels (relativos a dir, con
// barras) con sus bytes tal cual y, si mover, borra el suelto. Devuelve la
// linea (desde 1) de cada registro.
func lamArchivar(t *testing.T, dir, archivo string, mover bool, rels ...string) map[string]int {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(archivo))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var b bytes.Buffer
	b.Write(prev)
	n := bytes.Count(prev, []byte("\n"))
	lineas := map[string]int{}
	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("fixture: el registro suelto %s existe: %v", rel, err)
		}
		b.Write(lamLinea(t, rel, raw))
		n++
		lineas[rel] = n
	}
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if mover {
		for _, rel := range rels {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
		}
	}
	return lineas
}

// lamForma es como se muestra un registro que solo existe archivado.
func lamForma(archivo string, linea int, ruta string) string {
	return fmt.Sprintf("%s:%d (%s)", archivo, linea, ruta)
}

// lamAprobacion es la ruta (relativa a dir) de la aprobacion de la tarjeta.
func lamAprobacion(t *testing.T, dir string) string {
	t.Helper()
	entradas, _ := os.ReadDir(filepath.Join(dir, ".hoom", "approvals"))
	var out string
	for _, e := range entradas {
		if strings.HasPrefix(e.Name(), bdSlug+"_") {
			if out != "" {
				t.Fatalf("fixture: una sola aprobacion de %s en %s", bdSlug, dir)
			}
			out = ".hoom/approvals/" + e.Name()
		}
	}
	if out == "" {
		t.Fatalf("fixture: no encontre la aprobacion de %s en %s", bdSlug, dir)
	}
	return out
}

func lamJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// ---------------------------------------------------------------- CA-848

// lamTarjetaEnRaiz arma la tarjeta precios con la raiz como arbol de
// evidencia: spec aprobado, un veredicto completo verde, un hallazgo
// resuelto y un registro de review, todo commiteado. Devuelve las rutas de
// sus registros (aprobacion, veredicto, hallazgo, resolucion, review).
func lamTarjetaEnRaiz(t *testing.T) (root string, rels []string, v *verdict.Verdict) {
	t.Helper()
	root = bdRepo(t, "findings:\n  block_on: high\n")
	bdItemArchivo(t, root, bdSlug, "Precios", "")
	bdEscribir(t, root, bdSpec, bdSpecTexto("- CA-1: algo. [verifica: true]", true))
	bdAprobar(t, root, bdSlug)
	v = bdVeredictoDisco(t, root, bdSpec, bdT0, false, bdGatesVerdes())
	f, err := finding.Register(root, "main", finding.Draft{Severity: "low", Lens: "risk", Description: "de la tarjeta",
		Author: "reviewer", Task: bdSlug})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := finding.Resolve(root, f.ID, finding.StatusRefuted, "TestPrecios lo refuta", "writer"); err != nil {
		t.Fatal(err)
	}
	rv := reviewcmd.Record{ID: "20260922T150405_ab12cd", CreatedAt: bdT0.Add(time.Hour), Task: bdSlug, Spec: bdSpec,
		VerdictID: v.ID, Verdict: "green", Lenses: reviewcmd.Lentes, Findings: []string{}}
	bdReviewDisco(t, root, rv)
	bdCommitear(t, root, "la tarjeta con su evidencia")
	rels = []string{lamAprobacion(t, root), ".hoom/verdicts/" + v.ID + ".json", ".hoom/findings/" + f.ID + ".json",
		".hoom/findings/" + f.ID + ".res.json", ".hoom/reviews/" + rv.ID + ".json"}
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("fixture: el registro %s existe suelto: %v", rel, err)
		}
	}
	return root, rels, v
}

// CA-848: con todos los registros de la tarjeta solo archivados, los paths
// del detalle los muestran como `<archivo>:<linea> (<ruta>)`, con la linea
// de cada uno; el detalle trae el mismo veredicto, la misma aprobacion, los
// mismos hallazgos y reviews, y la misma card que con todo suelto.
func TestCA848_DetalleMuestraLaRutaDeLoArchivado(t *testing.T) {
	root, rels, v := lamTarjetaEnRaiz(t)
	now := bdT0.Add(48 * time.Hour)
	suelto, err := DetailFor(root, "main", "high", bdSlug, now, false)
	if err != nil {
		t.Fatalf("CA-848: DetailFor con todo suelto: %v", err)
	}
	if suelto.Paths.Verdict != rels[1] || suelto.Paths.Approval != rels[0] {
		t.Fatalf("CA-848: con todo suelto, las rutas son las de hoy: %+v", suelto.Paths)
	}

	const archivo = ".hoom/archivo/2026/precios.jsonl"
	lin := lamArchivar(t, root, archivo, true, rels...)
	bdCommitear(t, root, "sella la tarjeta")
	d, err := DetailFor(root, "main", "high", bdSlug, now, false)
	if err != nil {
		t.Fatalf("CA-848: DetailFor con todo archivado: %v", err)
	}
	p := d.Paths
	if want := lamForma(archivo, lin[rels[0]], rels[0]); p.Approval != want {
		t.Fatalf("CA-848: paths.approval de una aprobacion archivada es %q, fue %q", want, p.Approval)
	}
	if want := lamForma(archivo, lin[rels[1]], rels[1]); p.Verdict != want {
		t.Fatalf("CA-848: paths.verdict de un veredicto archivado es %q, fue %q", want, p.Verdict)
	}
	quiereF := []string{lamForma(archivo, lin[rels[2]], rels[2]), lamForma(archivo, lin[rels[3]], rels[3])}
	got := append([]string{}, p.Findings...)
	sort.Strings(got)
	sort.Strings(quiereF)
	if !reflect.DeepEqual(got, quiereF) {
		t.Fatalf("CA-848: paths.findings de un hallazgo y su resolucion archivados son %q, fueron %q", quiereF, p.Findings)
	}
	if want := []string{lamForma(archivo, lin[rels[4]], rels[4])}; !reflect.DeepEqual(p.Reviews, want) {
		t.Fatalf("CA-848: paths.reviews de una review archivada es %q, fue %q", want, p.Reviews)
	}
	if p.Item != suelto.Paths.Item || p.Spec != suelto.Paths.Spec || p.Dir != suelto.Paths.Dir {
		t.Fatalf("CA-848: lo que no se archiva (item, spec, dir) sigue igual: %+v vs %+v", p, suelto.Paths)
	}
	if d.Verdict == nil || d.Verdict.ID != v.ID || d.Spec.Approval == nil || len(d.Reviews) != 1 || len(d.Findings) != 1 ||
		d.Findings[0].Status != finding.StatusRefuted {
		t.Fatalf("CA-848: lo archivado se lee como lo suelto: veredicto, aprobacion, review y el hallazgo resuelto: %+v", d)
	}
	if a, b := lamJSON(t, d.Card), lamJSON(t, suelto.Card); a != b {
		t.Fatalf("CA-848: la card no cambia por archivar:\nsuelto:    %s\narchivado: %s", b, a)
	}
	if lamJSON(t, d.Verdict) != lamJSON(t, suelto.Verdict) || lamJSON(t, d.Findings) != lamJSON(t, suelto.Findings) ||
		lamJSON(t, d.Reviews) != lamJSON(t, suelto.Reviews) || d.Fingerprint != suelto.Fingerprint {
		t.Fatalf("CA-848: el veredicto, los hallazgos, las reviews y la huella del detalle no cambian por archivar")
	}
}

// CA-848: un registro suelto se sigue mostrando como hoy aunque otros esten
// archivados; y uno que esta suelto Y archivado con los mismos bytes no
// "solo existe archivado": se muestra con su ruta suelta.
func TestCA848_DetalleConSueltosYArchivados(t *testing.T) {
	root, rels, _ := lamTarjetaEnRaiz(t)
	now := bdT0.Add(48 * time.Hour)
	const archivo = ".hoom/archivo/2026/mitad.jsonl"
	// el veredicto y la review se mueven; la aprobacion se copia (suelta y
	// archivada, mismos bytes); el hallazgo y su resolucion quedan sueltos
	lin := lamArchivar(t, root, archivo, true, rels[1], rels[4])
	lamArchivar(t, root, archivo, false, rels[0])
	bdCommitear(t, root, "archiva la mitad")
	d, err := DetailFor(root, "main", "high", bdSlug, now, false)
	if err != nil {
		t.Fatalf("CA-848: DetailFor: %v", err)
	}
	p := d.Paths
	if p.Approval != rels[0] {
		t.Fatalf("CA-848: la aprobacion suelta (y archivada con los mismos bytes) se muestra suelta, %q: %q", rels[0], p.Approval)
	}
	if want := lamForma(archivo, lin[rels[1]], rels[1]); p.Verdict != want {
		t.Fatalf("CA-848: paths.verdict del veredicto que solo existe archivado es %q, fue %q", want, p.Verdict)
	}
	if want := []string{lamForma(archivo, lin[rels[4]], rels[4])}; !reflect.DeepEqual(p.Reviews, want) {
		t.Fatalf("CA-848: paths.reviews de la review archivada es %q, fue %q", want, p.Reviews)
	}
	quiereF := []string{rels[2], rels[3]}
	got := append([]string{}, p.Findings...)
	sort.Strings(got)
	sort.Strings(quiereF)
	if !reflect.DeepEqual(got, quiereF) {
		t.Fatalf("CA-848: los hallazgos sueltos se muestran como hoy %q, fueron %q", quiereF, p.Findings)
	}
	for _, s := range append([]string{p.Approval}, p.Findings...) {
		if strings.Contains(s, ".jsonl") {
			t.Fatalf("CA-848: un registro suelto nunca se muestra con la forma de lo archivado: %q", s)
		}
	}
}

// ---------------------------------------------------------------- CA-849

// lamHistoria arma en dir (la raiz o el espacio de trabajo) la evidencia de
// la tarjeta, cada una en su commit con fecha de autor fija: spec,
// aprobacion, veredictos (completo verde, parcial y completo rojo), dos
// hallazgos, una resolucion y dos reviews. Devuelve las rutas de los
// registros, relativas a dir.
func lamHistoria(t *testing.T, dir string, h func(float64) time.Time) []string {
	t.Helper()
	bdEscribir(t, dir, bdSpec, hiSpecV1)
	hiCommit(t, dir, "spec de precios", h(1), "")
	aprob := hiAprobar(t, dir, bdSlug, hiFirmante, h(2))
	hiCommit(t, dir, "aprobacion del spec", h(2), hiHenry)
	v1 := hiVeredicto(t, dir, bdSpec, h(3), false, 30, bdGatesVerdes())
	v2 := hiVeredicto(t, dir, bdSpec, h(3).Add(time.Minute), true, 30, hiGates("test", verdict.StatusPass))
	v3 := hiVeredicto(t, dir, bdSpec, h(3).Add(2*time.Minute), false, 30, hiGates("test", verdict.StatusFail))
	bdEscribir(t, dir, "precios.go", "package app\n")
	hiCommit(t, dir, "veredictos de precios", h(3), "")
	fa := hiHallazgo(t, dir, "high", bdSlug)
	fb := hiHallazgo(t, dir, "medium", bdSlug)
	hiCommit(t, dir, "hallazgos de la revision", h(4), "")
	hiResolver(t, dir, fa, finding.StatusRefuted)
	hiCommit(t, dir, "resolucion del hallazgo", h(5), "")
	rv4 := hiReview(t, dir, "20260920T140000_aaaaaa", bdSlug, reviewcmd.Lentes)
	hiCommit(t, dir, "review de 4 lentes", h(6), hiAgente)
	rv1 := hiReview(t, dir, "20260920T150000_cccccc", bdSlug, []string{"risk"})
	hiCommit(t, dir, "review de una lente", h(7), "")
	rels := []string{aprob}
	for _, v := range []*verdict.Verdict{v1, v2, v3} {
		rels = append(rels, ".hoom/verdicts/"+v.ID+".json")
	}
	rels = append(rels, ".hoom/findings/"+fa+".json", ".hoom/findings/"+fb+".json", ".hoom/findings/"+fa+".res.json",
		".hoom/reviews/"+rv4+".json", ".hoom/reviews/"+rv1+".json")
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("fixture: el registro %s existe suelto: %v", rel, err)
		}
	}
	return rels
}

// lamMismaHistoria exige que dos historias tengan las mismas entradas (todos
// sus campos, en el mismo orden), las mismas notas, la misma telemetria, el
// mismo medidor y la misma card.
func lamMismaHistoria(t *testing.T, caso string, antes, despues Timeline) {
	t.Helper()
	if a, b := lamJSON(t, antes.Entries), lamJSON(t, despues.Entries); a != b {
		t.Fatalf("CA-849: %s: el commit que mueve los registros a un archivo de tarea no agrega ni quita entradas:\nantes:\n%s\ndespues:\n%s",
			caso, hiListado(antes), hiListado(despues))
	}
	if !reflect.DeepEqual(antes.Notes, despues.Notes) || antes.Telemetry != despues.Telemetry {
		t.Fatalf("CA-849: %s: las notas y la telemetria no cambian: %q %+v -> %q %+v", caso, antes.Notes, antes.Telemetry, despues.Notes, despues.Telemetry)
	}
	if lamJSON(t, antes.Meter) != lamJSON(t, despues.Meter) || lamJSON(t, antes.Card) != lamJSON(t, despues.Card) {
		t.Fatalf("CA-849: %s: el medidor y la card no cambian:\nantes:   %s\ndespues: %s", caso, lamJSON(t, antes.Card), lamJSON(t, despues.Card))
	}
}

// lamKindsCompletos exige que la historia de antes traiga entradas de todos
// los kinds de registro: si no, comparar no prueba nada.
func lamKindsCompletos(t *testing.T, caso string, tl Timeline) {
	t.Helper()
	for _, k := range []string{KindAprobacion, KindVeredicto, KindHallazgo, KindResolucion, KindReview} {
		if len(hiDeKind(tl, k)) == 0 {
			t.Fatalf("CA-849: %s: fixture: la historia de antes trae entradas %s:\n%s", caso, k, hiListado(tl))
		}
	}
}

// CA-849: en el espacio de trabajo de la tarea, un commit (con su fecha de
// autor, de otro autor) mueve TODOS los registros de la tarjeta a un archivo
// de tarea: TimelineFor da las mismas entradas antes y despues.
func TestCA849_LaHistoriaNoCambiaAlArchivarEnElEspacioDeTrabajo(t *testing.T) {
	root := bdRepo(t, "")
	d0 := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	h := func(n float64) time.Time { return d0.Add(time.Duration(n * float64(time.Hour))) }
	bdItemArchivo(t, root, bdSlug, "Precios", "")
	hiCommit(t, root, "alta del item de precios", h(0), hiHenry)
	wt := bdWorktree(t, root, bdSlug)
	rels := lamHistoria(t, wt, h)

	antes := hiTimeline(t, "CA-849", root)
	lamKindsCompletos(t, "espacio de trabajo", antes)
	lamArchivar(t, wt, ".hoom/archivo/2026/precios.jsonl", true, rels...)
	hiCommit(t, wt, "sella la tarea: los registros pasan al archivo de tarea", h(8), hiAgente)
	despues := hiTimeline(t, "CA-849", root)
	lamMismaHistoria(t, "espacio de trabajo, todo de una vez", antes, despues)
}

// CA-849: en la raiz (sin espacio de trabajo), en dos commits: primero la
// mitad de los registros a un archivo de tarea y despues el resto a otro (de
// otro anio). Despues de cada uno, las mismas entradas que antes.
func TestCA849_LaHistoriaNoCambiaAlArchivarEnLaRaizEnDosCommits(t *testing.T) {
	root := bdRepo(t, "")
	d0 := time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC)
	h := func(n float64) time.Time { return d0.Add(time.Duration(n * float64(time.Hour))) }
	bdItemArchivo(t, root, bdSlug, "Precios", "")
	hiCommit(t, root, "alta del item de precios", h(0), hiHenry)
	rels := lamHistoria(t, root, h)

	antes := hiTimeline(t, "CA-849", root)
	lamKindsCompletos(t, "raiz", antes)
	mitad := len(rels) / 2
	lamArchivar(t, root, ".hoom/archivo/2026/precios.jsonl", true, rels[:mitad]...)
	hiCommit(t, root, "archiva la mitad", h(8), "")
	medio := hiTimeline(t, "CA-849", root)
	lamMismaHistoria(t, "raiz, despues de la mitad", antes, medio)

	lamArchivar(t, root, ".hoom/archivo/2027/precios-2.jsonl", true, rels[mitad:]...)
	hiCommit(t, root, "archiva el resto", h(9), hiHenry)
	despues := hiTimeline(t, "CA-849", root)
	lamMismaHistoria(t, "raiz, despues del resto", antes, despues)
}
