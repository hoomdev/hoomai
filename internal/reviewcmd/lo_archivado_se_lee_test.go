// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre la
// evidencia de `hoom review` (CA-845): agregar, cambiar o borrar un archivo
// de tarea (.hoom/archivo/<AAAA>/<nombre>.jsonl) no cambia el diff que recibe
// la review, ni con el cambio commiteado (Evidence y EvidenceDesde, la base
// de --desde/--delta) ni con el archivo de tarea sucio sin commitear (no es
// arbol sucio).
//
// El oraculo es un repo gemelo: los mismos commits de codigo, sin tocar los
// archivos de tarea. Como el diff de git es de contenido (los index son
// hashes de blob), la evidencia de los dos tiene que ser la misma, byte a
// byte.
//
// Escritos desde el spec y los helpers de este paquete, sin leer la
// implementacion. Todo identificador lleva el prefijo lax.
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

// laxRegistros es un archivo de tarea con n registros validos de hallazgos
// (las tres claves en el orden del contrato), una linea por registro.
func laxRegistros(t *testing.T, marca string, n int) string {
	t.Helper()
	var b strings.Builder
	for i := 0; i < n; i++ {
		id := "20261101T00000" + string(rune('0'+i%10)) + "_" + marca
		texto := `{"id":"` + id + `","severity":"low","desc":"` + marca + `"}` + "\n"
		sum := sha256.Sum256([]byte(texto))
		raw, err := json.Marshal(struct {
			Ruta   string `json:"ruta"`
			SHA256 string `json:"sha256"`
			Texto  string `json:"texto"`
		}{".hoom/findings/" + id + ".json", hex.EncodeToString(sum[:]), texto})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

const (
	laxPrevia = ".hoom/archivo/2026/previa.jsonl"
	laxBorrar = ".hoom/archivo/2026/borrar.jsonl"
	laxNueva  = ".hoom/archivo/2026/nueva.jsonl"
)

// laxRama arma un repo de review con dos archivos de tarea en main y una
// rama con dos commits de codigo (A y B). Con tocar, la rama ademas agrega
// un archivo de tarea en A, y en B cambia uno y borra otro. Devuelve el repo
// y el sha de A.
func laxRama(t *testing.T, tocar bool) (root, a string) {
	t.Helper()
	root = raRepo(t, "")
	write(t, root, laxPrevia, laxRegistros(t, "aaaaaa", 3))
	write(t, root, laxBorrar, laxRegistros(t, "bbbbbb", 4))
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "la base trae archivos de tarea")

	archivosA := map[string]string{"app.go": "package app\n\n// MARCA-A app.go\nfunc A() {}\n"}
	if tocar {
		archivosA[laxNueva] = laxRegistros(t, "cccccc", 5)
	}
	a = rdCommit(t, root, "commit A", archivosA)

	archivosB := map[string]string{"app.go": "package app\n\n// MARCA-B app.go\nfunc A() {}\nfunc B() {}\n"}
	if tocar {
		archivosB[laxPrevia] = laxRegistros(t, "aaaaaa", 3) + laxRegistros(t, "dddddd", 2)
	}
	rdCommit(t, root, "commit B", archivosB)
	if tocar {
		git(t, root, "rm", "-q", "--", laxBorrar)
		git(t, root, "commit", "-q", "-m", "borra un archivo de tarea")
	}
	return root, a
}

// laxSinArchivo exige que el diff no traiga nada de .hoom/archivo/ y si el
// codigo.
func laxSinArchivo(t *testing.T, caso string, diff []byte) {
	t.Helper()
	d := string(diff)
	for _, r := range []string{laxPrevia, laxBorrar, laxNueva} {
		if raSeccion(d, "diff --git a/"+r+" b/"+r) != "" {
			t.Fatalf("CA-845: %s: el diff de la review no trae %s:\n%s", caso, r, d)
		}
	}
	if strings.Contains(d, ".hoom/archivo") || strings.Contains(d, `"ruta":".hoom/findings/`) {
		t.Fatalf("CA-845: %s: nada de .hoom/archivo/ va en el diff de la review:\n%s", caso, d)
	}
	if !strings.Contains(d, "MARCA-B app.go") {
		t.Fatalf("CA-845: %s: control: el diff trae el codigo:\n%s", caso, d)
	}
}

// CA-845: con el archivo de tarea agregado, cambiado y borrado en commits de
// la rama, Evidence y EvidenceDesde(A) no traen nada de .hoom/archivo/ y son,
// byte a byte, las de un gemelo cuya rama no toca los archivos de tarea.
func TestCA845_ElDiffDeLaReviewNoCambiaConElArchivoDeTarea(t *testing.T) {
	gemelo, aG := laxRama(t, false)
	root, a := laxRama(t, true)

	evG, err := Evidence(gemelo, "main", "", raTopeGrande)
	if err != nil || evG.Over {
		t.Fatalf("CA-845: fixture: Evidence del gemelo: %v (Over %v)", err, evG.Over)
	}
	ev, err := Evidence(root, "main", "", raTopeGrande)
	if err != nil || ev.Over {
		t.Fatalf("CA-845: Evidence con archivos de tarea tocados arma la evidencia: %v (Over %v)", err, ev.Over)
	}
	laxSinArchivo(t, "Evidence", ev.Diff)
	if !bytes.Equal(ev.Diff, evG.Diff) || ev.SHA256 != evG.SHA256 {
		t.Fatalf("CA-845: el diff de la review es el mismo que sin tocar los archivos de tarea:\n--- gemelo ---\n%s\n--- con archivo ---\n%s",
			evG.Diff, ev.Diff)
	}

	dG, err := EvidenceDesde(gemelo, aG, "", raTopeGrande)
	if err != nil {
		t.Fatalf("CA-845: fixture: EvidenceDesde del gemelo: %v", err)
	}
	d, err := EvidenceDesde(root, a, "", raTopeGrande)
	if err != nil {
		t.Fatalf("CA-845: EvidenceDesde(A) con archivos de tarea tocados: %v", err)
	}
	laxSinArchivo(t, "EvidenceDesde(A)", d.Diff)
	if !bytes.Equal(d.Diff, dG.Diff) || d.SHA256 != dG.SHA256 {
		t.Fatalf("CA-845: el diff del rango (--desde/--delta) es el mismo que sin tocar los archivos de tarea:\n--- gemelo ---\n%s\n--- con archivo ---\n%s",
			dG.Diff, d.Diff)
	}
}

// CA-845: un archivo de tarea editado, borrado o nuevo, SIN commitear, no es
// arbol sucio para la review: Evidence no se niega y da la misma evidencia
// que con el arbol limpio.
func TestCA845_ElArchivoDeTareaSinCommitearNoFrenaLaReview(t *testing.T) {
	root, _ := laxRama(t, true)
	limpio, err := Evidence(root, "main", "", raTopeGrande)
	if err != nil {
		t.Fatalf("CA-845: fixture: Evidence con el arbol limpio: %v", err)
	}
	for _, c := range []struct {
		nombre string
		hacer  func()
	}{
		{"editar", func() { write(t, root, laxPrevia, laxRegistros(t, "aaaaaa", 1)) }},
		{"borrar", func() {
			if err := os.Remove(filepath.Join(root, laxNueva)); err != nil {
				t.Fatal(err)
			}
		}},
		{"agregar sin rastrear", func() { write(t, root, ".hoom/archivo/2027/otra.jsonl", laxRegistros(t, "eeeeee", 2)) }},
	} {
		c.hacer()
		ev, err := Evidence(root, "main", "", raTopeGrande)
		if err != nil {
			t.Fatalf("CA-845: %s un archivo de tarea sin commitear no frena la review: %v", c.nombre, err)
		}
		if !bytes.Equal(ev.Diff, limpio.Diff) || ev.SHA256 != limpio.SHA256 {
			t.Fatalf("CA-845: %s un archivo de tarea sin commitear no cambia el diff de la review:\n--- limpio ---\n%s\n--- sucio ---\n%s",
				c.nombre, limpio.Diff, ev.Diff)
		}
	}
}
