// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md por el
// binario real (CA-845): agregar, cambiar o borrar un archivo de tarea
// (.hoom/archivo/<AAAA>/<nombre>.jsonl), sin commitear y commiteado, no
// cambia la huella del veredicto de `hoom verify --json`
// (git.change_fingerprint) ni entra en sus archivos del cambio, no suma a
// tamano.producto ni a tamano.pruebas, y SI suma sus lineas a tamano.hoom.
//
// Los registros de los archivos de tarea son de verdad: hallazgos cerrados
// que arma el binario (finding add + finding resolve), cuyos .json y
// .res.json sueltos se pasan a un archivo de tarea con su sha256 y se
// borran. Asi el archivo de tarea es valido y no cambia lo que verify
// decide.
//
// Usa los helpers de quien_cierra_test.go (qcHoom, qcCorrer, qcGit),
// verify_en_el_entorno_test.go (veeRepo, veeGate, veeEscribir) y
// ciclo_de_review_acotado_test.go (crHallazgoSev). Escritos desde el spec,
// sin leer la implementacion. Todo identificador lleva el prefijo lax.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	laxverdict "github.com/hoomdev/hoomai/internal/verdict"
)

const (
	laxPrevia = ".hoom/archivo/2026/previa.jsonl"
	laxBorrar = ".hoom/archivo/2026/borrar.jsonl"
	laxNueva  = ".hoom/archivo/2026/nueva.jsonl"
)

// laxLineaDe es la linea de archivo de tarea del archivo suelto rel de dir:
// las tres claves en el orden del contrato, terminada en "\n".
func laxLineaDe(t *testing.T, dir, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("fixture: leer %s: %v", rel, err)
	}
	sum := sha256.Sum256(raw)
	b, err := json.Marshal(struct {
		Ruta   string `json:"ruta"`
		SHA256 string `json:"sha256"`
		Texto  string `json:"texto"`
	}{rel, hex.EncodeToString(sum[:]), string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// laxCerrados registra n hallazgos low con el binario, los cierra como
// refutados, y devuelve sus 2n lineas de archivo de tarea; los sueltos se
// borran.
func laxCerrados(t *testing.T, bin, dir string, n int) string {
	t.Helper()
	var b strings.Builder
	for i := 0; i < n; i++ {
		id := crHallazgoSev(t, bin, dir, "low", "app.go")
		if r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "resolve", id, "--as", "refutado",
			"--evidence", "el test TestPrecio lo tumba"); r.exit != 0 {
			t.Fatalf("fixture: finding resolve salio %d\n%s", r.exit, r.todo())
		}
		for _, rel := range []string{".hoom/findings/" + id + ".json", ".hoom/findings/" + id + ".res.json"} {
			b.WriteString(laxLineaDe(t, dir, rel))
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
		}
	}
	return b.String()
}

// laxVerify corre `hoom verify --json`, decodifica el veredicto y borra
// .hoom/verdicts (el veredicto suelto de una corrida no tiene que contar en
// la siguiente).
func laxVerify(t *testing.T, ca, caso, bin, dir string) (qcSalida, laxverdict.Verdict) {
	t.Helper()
	r := qcCorrer(t, bin, dir, qcSinCorrida, "verify", "--json")
	var v laxverdict.Verdict
	if err := json.Unmarshal([]byte(r.stdout), &v); err != nil {
		t.Fatalf("%s (%s): hoom verify --json da el veredicto: %v\n%s", ca, caso, err, r.todo())
	}
	if v.Tamano == nil {
		t.Fatalf("%s (%s): el veredicto trae tamano: %s", ca, caso, r.stdout)
	}
	if err := os.RemoveAll(filepath.Join(dir, ".hoom", "verdicts")); err != nil {
		t.Fatal(err)
	}
	return r, v
}

// CA-845: por el binario, cada operacion sobre un archivo de tarea (agregar,
// cambiar, borrar), primero sin commitear y despues commiteada: la huella
// del veredicto es la misma, sus archivos del cambio no traen
// .hoom/archivo/, producto y pruebas no cambian, y tamano.hoom suma
// exactamente las lineas agregadas o borradas del archivo de tarea.
func TestCA845_VerifySumaElArchivoDeTareaSoloAlTamanoHoom(t *testing.T) {
	const ca = "CA-845"
	veeSaltar(t)
	bin := qcHoom(t)
	dir := veeRepo(t, "", veeGate("test", "true"))
	veeEscribir(t, dir, laxPrevia, laxCerrados(t, bin, dir, 1), 0o644)
	veeEscribir(t, dir, laxBorrar, laxCerrados(t, bin, dir, 2), 0o644)
	qcGit(t, dir, "add", "-A")
	qcGit(t, dir, "commit", "-q", "-m", "la base trae archivos de tarea")
	qcGit(t, dir, "checkout", "-q", "-b", "tarea")
	veeEscribir(t, dir, "app.go", "package app\n\nfunc Precio() int { return 1 }\n", 0o644)
	veeEscribir(t, dir, "app_test.go", "package app\n\n// CA-1\n", 0o644)
	qcGit(t, dir, "add", "-A")
	qcGit(t, dir, "commit", "-q", "-m", "el codigo de la tarea")

	r0, v0 := laxVerify(t, ca, "sin tocar el archivo de tarea", bin, dir)
	if r0.exit != 0 || v0.Git.ChangeFingerprint == "" || v0.Tamano.Producto == 0 || v0.Tamano.Pruebas == 0 {
		t.Fatalf("%s: fixture: verify verde con producto y pruebas: %d %+v\n%s", ca, r0.exit, v0.Tamano, r0.todo())
	}

	suma := 0
	for _, op := range []struct {
		nombre string
		lineas int
		hacer  func()
	}{
		{"agregar", 2, func() { veeEscribir(t, dir, laxNueva, laxCerrados(t, bin, dir, 1), 0o644) }},
		{"cambiar", 2, func() {
			raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(laxPrevia)))
			if err != nil {
				t.Fatal(err)
			}
			veeEscribir(t, dir, laxPrevia, string(raw)+laxCerrados(t, bin, dir, 1), 0o644)
		}},
		{"borrar", 4, func() {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(laxBorrar))); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		op.hacer()
		suma += op.lineas
		for _, commiteado := range []bool{false, true} {
			caso := op.nombre + " sin commitear"
			if commiteado {
				qcGit(t, dir, "add", "-A")
				qcGit(t, dir, "commit", "-q", "-m", op.nombre+" un archivo de tarea")
				caso = op.nombre + " commiteado"
			}
			r, v := laxVerify(t, ca, caso, bin, dir)
			if r.exit != r0.exit {
				t.Fatalf("%s (%s): el exit de verify no cambia: %d -> %d\n%s", ca, caso, r0.exit, r.exit, r.todo())
			}
			if v.Git.ChangeFingerprint != v0.Git.ChangeFingerprint {
				t.Fatalf("%s (%s): la huella del cambio no cambia: %s -> %s", ca, caso, v0.Git.ChangeFingerprint, v.Git.ChangeFingerprint)
			}
			for _, f := range v.Git.ChangedFiles {
				if strings.HasPrefix(f, ".hoom/archivo/") {
					t.Fatalf("%s (%s): los archivos del cambio no traen %s: %q", ca, caso, f, v.Git.ChangedFiles)
				}
			}
			if v.Tamano.Producto != v0.Tamano.Producto || v.Tamano.Pruebas != v0.Tamano.Pruebas {
				t.Fatalf("%s (%s): no suma a producto ni a pruebas: %+v -> %+v", ca, caso, *v0.Tamano, *v.Tamano)
			}
			if v.Tamano.Hoom != v0.Tamano.Hoom+suma {
				t.Fatalf("%s (%s): tamano.hoom suma las %d lineas de los archivos de tarea: %+v -> %+v", ca, caso, suma, *v0.Tamano, *v.Tamano)
			}
		}
	}
}
