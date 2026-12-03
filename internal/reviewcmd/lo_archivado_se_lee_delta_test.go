// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre la
// base de `hoom review --delta` (CA-850): el registro con el que --delta
// encadena puede estar archivado (en el .hoom/archivo/ del arbol donde se
// buscan los registros: la raiz o el worktree de la tarea), y el registro
// nuevo queda suelto en .hoom/reviews/. Un registro archivado danado (sha256
// que no es el de su texto) no sirve para encadenar.
//
// Usa los fixtures de review_por_diferencia_helpers_test.go y
// review_aislada_helpers_test.go (raPATH, raInstalar, rdDeltaRepo, rdRevisar,
// rdCommit, rdRegistro...). Escritos desde el spec, sin leer la
// implementacion. Todo identificador lleva el prefijo lam.
package reviewcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type lamRegistro struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// lamArchivarReview mueve el registro de review id de dir al archivo de
// tarea archivo (relativo a dir) como una linea mas, con sus bytes tal cual
// y, si danar, con un sha256 que no es el de su texto.
func lamArchivarReview(t *testing.T, dir, archivo, id string, danar bool) {
	t.Helper()
	rel := ".hoom/" + RecordsDir + "/" + id + ".json"
	suelto := filepath.Join(dir, filepath.FromSlash(rel))
	raw, err := os.ReadFile(suelto)
	if err != nil {
		t.Fatalf("fixture: el registro %s esta suelto: %v", rel, err)
	}
	sum := sha256.Sum256(raw)
	h := hex.EncodeToString(sum[:])
	if danar {
		h = strings.Repeat("0", 64)
	}
	line, err := json.Marshal(lamRegistro{Ruta: rel, SHA256: h, Texto: string(raw)})
	if err != nil {
		t.Fatal(err)
	}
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
	b.Write(line)
	b.WriteByte('\n')
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(suelto); err != nil {
		t.Fatal(err)
	}
}

// lamSuelto exige que el registro id este suelto en dir.
func lamSuelto(t *testing.T, ca, dir, id string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, ".hoom", RecordsDir, id+".json")); err != nil {
		t.Fatalf("%s: el registro nuevo %s queda suelto en .hoom/%s/: %v", ca, id, RecordsDir, err)
	}
}

// CA-850: la review completa archivada (sola en su archivo de tarea, o entre
// otras lineas) es la base de --delta: el delta revisa desde su hasta,
// desde_review es su id, y el registro del delta queda suelto. El archivo
// de tarea commiteado o sin commitear da lo mismo.
func TestCA850_DeltaEncadenaConUnaReviewCompletaArchivada(t *testing.T) {
	const spec = ".hoom/specs/x.md"
	for _, commitear := range []bool{false, true} {
		bin := raPATH(t)
		root := rdDeltaRepo(t)
		cx := raInstalar(t, bin, "codex", "")
		// una review de otra tarea, archivada antes: la completa no es la linea 1
		otra, _ := rdRevisar(t, "CA-850", root, Options{Provider: "codex", Spec: ".hoom/specs/otra.md"})
		rdEsperarSegundo()
		r1, out := rdRevisar(t, "CA-850", root, Options{Provider: "codex", Spec: spec})
		if r1.Status != "revisado" || r1.RecordID == "" || r1.Cobertura != CoberturaCompleta || otra.RecordID == "" {
			t.Fatalf("CA-850: fixture: la review sin rango es completa y deja registro: %+v\n%s", r1, out)
		}
		h1 := rdSha(t, root, "HEAD")
		const archivo = ".hoom/archivo/2026/x.jsonl"
		lamArchivarReview(t, root, archivo, otra.RecordID, false)
		lamArchivarReview(t, root, archivo, r1.RecordID, false)
		if commitear {
			raCommit(t, root, "sella las reviews en el archivo de tarea")
		}
		rdEsperarSegundo()
		b := rdCommit(t, root, "B", map[string]string{"nuevo.go": "package app\n\n// MARCA-DEL-DELTA\nfunc Nuevo() {}\n"})

		r2, out := rdRevisar(t, "CA-850", root, Options{Provider: "codex", Spec: spec, Delta: true})
		if r2.Status != "revisado" || r2.RecordID == "" || cx.veces() != 3 {
			t.Fatalf("CA-850 (commiteado %v): --delta encuentra la review completa archivada y revisa: %+v\n%s", commitear, r2, out)
		}
		rec := rdRegistro(t, "CA-850", root, r2.RecordID)
		if rec.Cobertura != CoberturaDelta || rec.Desde != h1 || rec.Hasta != b || rec.DesdeReview != r1.RecordID {
			t.Fatalf("CA-850 (commiteado %v): el delta encadena con la completa archivada %s (desde %s): %+v\n%s",
				commitear, r1.RecordID, h1[:12], rec, out)
		}
		if ped := cx.pedido(t, 3); strings.Contains(ped, "MARCA-DE-ANTES") || !strings.Contains(ped, "MARCA-DEL-DELTA") {
			t.Fatalf("CA-850: el delta revisa solo lo nuevo desde el hasta de la archivada:\n%s", ped)
		}
		lamSuelto(t, "CA-850", root, r2.RecordID)
	}
}

// CA-850: con --task, los registros se buscan en el worktree de la tarea: una
// review completa archivada en el .hoom/archivo/ del worktree es la base del
// delta.
func TestCA850_DeltaConTareaEncadenaConLaArchivadaDelWorktree(t *testing.T) {
	bin := raPATH(t)
	root := raRepo(t, "")
	wt := cbTarea(t, root, "precios")
	raInstalar(t, bin, "codex", "")
	r1, out := rdRevisar(t, "CA-850", root, Options{Provider: "codex", Task: "precios"})
	if r1.Cobertura != CoberturaCompleta || r1.RecordID == "" {
		t.Fatalf("CA-850: fixture: la review sin rango de la tarea es completa: %+v\n%s", r1, out)
	}
	h1 := rdSha(t, wt, "HEAD")
	lamArchivarReview(t, wt, ".hoom/archivo/2026/precios.jsonl", r1.RecordID, false)
	rdEsperarSegundo()
	b := rdCommit(t, wt, "mas codigo", map[string]string{"t.go": "package app\n\nfunc T() {}\n"})
	r2, out := rdRevisar(t, "CA-850", root, Options{Provider: "codex", Task: "precios", Delta: true})
	rec := rdRegistro(t, "CA-850", wt, r2.RecordID)
	if rec.Cobertura != CoberturaDelta || rec.Desde != h1 || rec.Hasta != b || rec.DesdeReview != r1.RecordID || rec.Task != "precios" {
		t.Fatalf("CA-850: --delta --task encadena con la review archivada del worktree: %+v\n%s", rec, out)
	}
	lamSuelto(t, "CA-850", wt, r2.RecordID)
}

// CA-850 (hostil): la unica review completa esta archivada pero danada (su
// sha256 no es el de su texto): es un registro ilegible, no sirve de base, y
// --delta da su error de siempre sin pasadas ni registro.
func TestCA850_DeltaNoEncadenaConUnaArchivadaDanada(t *testing.T) {
	const spec = ".hoom/specs/x.md"
	bin := raPATH(t)
	root := rdDeltaRepo(t)
	cx := raInstalar(t, bin, "codex", "")
	r1, _ := rdRevisar(t, "CA-850", root, Options{Provider: "codex", Spec: spec})
	if r1.RecordID == "" || r1.Cobertura != CoberturaCompleta {
		t.Fatalf("CA-850: fixture: la review sin rango es completa: %+v", r1)
	}
	lamArchivarReview(t, root, ".hoom/archivo/2026/x.jsonl", r1.RecordID, true)
	rdEsperarSegundo()
	rdCommit(t, root, "B", map[string]string{"nuevo.go": "package app\n\nfunc Nuevo() {}\n"})
	raLimpio(t, "CA-850", root)
	veces, registros := cx.veces(), rdRegistrosEn(root)
	res, err, out := rdCorrer(t, "CA-850", root, Options{Provider: "codex", Spec: spec, Delta: true})
	rdNegada(t, "CA-850", "la completa archivada esta danada", root, cx, veces, registros, res, err, out, rdErrDelta("x"))
}
