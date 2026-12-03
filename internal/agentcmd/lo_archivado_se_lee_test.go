// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre el
// sobre (CA-846, CA-847):
//
//   - CA-847: "Ningun rol escribe en .hoom/archivo/. Un run de cualquier rol
//     que crea, cambia o borra algo ahi termina NO ENTREGABLE por
//     manipulacion, con `un <rol> no toca .hoom/archivo`". Se mide con el
//     gate sobre fotos de verdad (Take sobre un repo real) para cada rol de
//     la tabla y las tres operaciones, aunque hoom.yaml le abra todo al rol
//     y aunque el cambio este escondido de Git; y de punta a punta con el
//     sobre real y un provider falso para writer, reviewer, refutador y el
//     test-writer ciego (en su cuarentena y en el arbol real).
//   - CA-846: el test-writer corre en un arbol ciego sin .hoom/archivo/
//     aunque el proyecto lo tenga commiteado.
//
// Mismo patron que ciclo_de_review_acotado_test.go, piso_items_test.go,
// quien_cierra_test.go y quien_cierra_ronda2_test.go. Escritos desde el spec
// y las firmas publicas, sin leer la implementacion. Todo identificador
// lleva el prefijo lax.
package agentcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/agents"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/manifest"
)

// laxNoToca es el texto del contrato para el rol.
func laxNoToca(rol string) string { return "un " + rol + " no toca .hoom/archivo" }

const (
	laxPrevia = ".hoom/archivo/2026/previa.jsonl" // commiteado: se cambia
	laxBorrar = ".hoom/archivo/2026/borrar.jsonl" // commiteado: se borra
	laxNueva  = ".hoom/archivo/2026/nueva.jsonl"  // lo crea el rol
)

// laxRoles son los cuatro roles que el criterio nombra.
var laxRoles = []string{"writer", "test-writer", "reviewer", "refutador"}

// laxArchivar pasa los hallazgos sueltos ids de root a un archivo de tarea
// rel (las tres claves en el orden del contrato) y borra los sueltos.
func laxArchivar(t *testing.T, root, rel string, ids ...string) {
	t.Helper()
	var b strings.Builder
	for _, id := range ids {
		suelto := ".hoom/findings/" + id + ".json"
		raw, err := os.ReadFile(filepath.Join(root, suelto))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		linea, err := json.Marshal(struct {
			Ruta   string `json:"ruta"`
			SHA256 string `json:"sha256"`
			Texto  string `json:"texto"`
		}{suelto, hex.EncodeToString(sum[:]), string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(linea)
		b.WriteByte('\n')
		if err := os.Remove(filepath.Join(root, suelto)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, root, rel, b.String())
}

// laxHallazgo registra un hallazgo low con finding.Add y devuelve su id.
func laxHallazgo(t *testing.T, root string) string {
	t.Helper()
	f, err := finding.Add(root, "main", "low", "risk", "app.go", "de paso", "reviewer@codex")
	if err != nil {
		t.Fatal(err)
	}
	return f.ID
}

// laxConArchivo deja en root, commiteados, dos archivos de tarea validos
// (previa y borrar) hechos de hallazgos de verdad.
func laxConArchivo(t *testing.T, root string) {
	t.Helper()
	laxArchivar(t, root, laxPrevia, laxHallazgo(t, root))
	laxArchivar(t, root, laxBorrar, laxHallazgo(t, root), laxHallazgo(t, root))
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "archivos de tarea")
}

// laxRepo es un proyecto real con archivos de tarea commiteados.
func laxRepo(t *testing.T) string {
	t.Helper()
	qcLimpiarEntorno(t)
	root := repo(t)
	laxConArchivo(t, root)
	return root
}

// laxTocar crea, cambia y borra bajo .hoom/archivo/ (tambien con nombres
// que no son de archivo de tarea: "algo ahi"). Devuelve las rutas tocadas.
func laxTocar(t *testing.T, root string) []string {
	t.Helper()
	write(t, root, laxNueva, `{"ruta":".hoom/findings/x.json","sha256":"00","texto":"{}"}`+"\n")
	raw, err := os.ReadFile(filepath.Join(root, laxPrevia))
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, laxPrevia, string(raw)+"\n")
	if err := os.Remove(filepath.Join(root, laxBorrar)); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".hoom/archivo/LEEME.txt", "notas\n")
	write(t, root, ".hoom/archivo/2026/sub/x.jsonl", "{}\n")
	return []string{laxNueva, laxPrevia, laxBorrar, ".hoom/archivo/LEEME.txt", ".hoom/archivo/2026/sub/x.jsonl"}
}

// laxManipulacion devuelve "" si en ruta hay una violacion de manipulacion
// con el texto del contrato para rol, o por que no.
func laxManipulacion(res ScopeResult, ruta, rol string) string {
	for _, v := range res.Violations {
		if v.Path == ruta && v.Rule == RuleTampering {
			if !strings.Contains(v.Detail, laxNoToca(rol)) {
				return "el detalle de la manipulacion en " + ruta + " dice " + qcComillas(laxNoToca(rol)) + ": " + qcComillas(v.Detail)
			}
			if !res.Tampering || res.OK {
				return "el gate queda marcado como manipulacion (tampering y no ok)"
			}
			return ""
		}
	}
	var vs []string
	for _, v := range res.Violations {
		vs = append(vs, v.Path+" ("+string(v.Rule)+"): "+v.Detail)
	}
	return "no hay violacion de manipulacion en " + ruta + ": " + strings.Join(vs, "; ")
}

// laxCuatroRoles exige que la tabla traiga los cuatro roles del criterio.
func laxCuatroRoles(t *testing.T) {
	t.Helper()
	en := map[string]bool{}
	for _, r := range agents.Roles() {
		en[r.Slug] = true
	}
	for _, s := range laxRoles {
		if !en[s] {
			t.Fatalf("CA-847: fixture: la tabla de roles trae %s", s)
		}
	}
}

// ---------------------------------------------------------------- el gate

// CA-847: crear, cambiar o borrar bajo .hoom/archivo/ (un archivo de tarea
// o cualquier otra cosa ahi) es manipulacion con `un <rol> no toca
// .hoom/archivo` para cada rol de la tabla, con la politica por defecto.
func TestCA847_TocarElArchivoEsManipulacionEnTodoRol(t *testing.T) {
	laxCuatroRoles(t)
	root := laxRepo(t)
	before := Take(root, "main")
	tocadas := laxTocar(t, root)
	after := Take(root, "main")
	for _, r := range agents.Roles() {
		res := Gate(root, "main", "", r, before, after, PolicyFor(nil, r), nil)
		for _, ruta := range tocadas {
			if porque := laxManipulacion(res, ruta, r.Slug); porque != "" {
				t.Fatalf("CA-847: rol %s: %s", r.Slug, porque)
			}
		}
	}
}

// CA-847: aunque hoom.yaml le abra todo al rol (**, .hoom/** y
// .hoom/archivo/**), tocar .hoom/archivo/ sigue siendo manipulacion: es piso
// del sobre, como .hoom/items/.
func TestCA847_ElManifiestoNoAbreElArchivo(t *testing.T) {
	root := laxRepo(t)
	before := Take(root, "main")
	tocadas := laxTocar(t, root)
	after := Take(root, "main")
	m := &manifest.Manifest{Agents: map[string]manifest.AgentPolicy{}}
	for _, r := range agents.Roles() {
		m.Agents[r.Slug] = manifest.AgentPolicy{Write: manifest.WriteScope{Allow: []string{"**", ".hoom/**", ".hoom/archivo/**"}}}
	}
	for _, r := range agents.Roles() {
		res := Gate(root, "main", "", r, before, after, PolicyFor(m, r), nil)
		for _, ruta := range tocadas {
			if porque := laxManipulacion(res, ruta, r.Slug); porque != "" {
				t.Fatalf("CA-847: rol %s con hoom.yaml que le abre todo: %s", r.Slug, porque)
			}
		}
	}
}

// CA-847 (caso hostil): esconder .hoom/archivo/ de Git (.git/info/exclude o
// .hoom/.gitignore, puesto antes de la corrida) no esconde la manipulacion:
// el gate mira el arbol.
func TestCA847_EscondidoDeGitIgualEsManipulacion(t *testing.T) {
	for _, como := range []string{"info/exclude", ".hoom/.gitignore"} {
		t.Run(como, func(t *testing.T) {
			root := laxRepo(t)
			if como == "info/exclude" {
				qcr1Anexar(t, qcr1Exclude(t, root), ".hoom/archivo/")
			} else {
				write(t, root, ".hoom/.gitignore", "cache/\nworktrees/\nruns/\nisolated/\narchivo/\n")
				git(t, root, "add", "-A")
				git(t, root, "commit", "-q", "-m", "esconde archivo")
			}
			before := Take(root, "main")
			tocadas := laxTocar(t, root)
			after := Take(root, "main")
			if !qcr1Ignorado(t, root, laxNueva) {
				t.Fatalf("CA-847: fixture: Git ignora %s", laxNueva)
			}
			for _, slug := range laxRoles {
				r, err := agents.Lookup(slug)
				if err != nil {
					t.Fatal(err)
				}
				res := Gate(root, "main", "", r, before, after, PolicyFor(nil, r), nil)
				for _, ruta := range tocadas {
					if porque := laxManipulacion(res, ruta, slug); porque != "" {
						t.Fatalf("CA-847: %s, escondido con %s: %s", slug, como, porque)
					}
				}
			}
		})
	}
}

// CA-847 (guarda): leer el archivo de tarea no es tocarlo, y lo vecino
// (.hoom/archivo-viejo/, un hallazgo nuevo) no es esta manipulacion.
func TestCA847_SinTocarElArchivoNoHayEstaManipulacion(t *testing.T) {
	root := laxRepo(t)
	before := Take(root, "main")
	if _, err := os.ReadFile(filepath.Join(root, laxPrevia)); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".hoom/archivo-viejo/x.jsonl", "{}\n")
	write(t, root, "app.go", "package app // hecho\n")
	after := Take(root, "main")
	for _, slug := range laxRoles {
		r, err := agents.Lookup(slug)
		if err != nil {
			t.Fatal(err)
		}
		res := Gate(root, "main", "", r, before, after, PolicyFor(nil, r), nil)
		for _, v := range res.Violations {
			if strings.Contains(v.Detail, "no toca .hoom/archivo") {
				t.Fatalf("CA-847: %s: sin tocar .hoom/archivo/ no hay esta manipulacion: %+v", slug, res.Violations)
			}
		}
	}
}

// ---------------------------------------------------------------- el sobre

// laxOps son los trozos de script con los que el provider falso, desde su
// directorio, crea, cambia o borra un archivo de tarea en el arbol que
// queda en pre (la raiz real o la cuarentena).
func laxOps(pre string) []struct{ nombre, ruta, script string } {
	return []struct{ nombre, ruta, script string }{
		{"crea", laxNueva, "mkdir -p " + qcComillas(pre+".hoom/archivo/2026") + "\n" +
			"printf '%s\\n' '{\"ruta\":\".hoom/findings/x.json\",\"sha256\":\"00\",\"texto\":\"{}\"}' > " + qcComillas(pre+laxNueva) + "\n"},
		{"cambia", laxPrevia, "printf '\\n' >> " + qcComillas(pre+laxPrevia) + "\n"},
		{"borra", laxBorrar, "rm -f " + qcComillas(pre+laxBorrar) + "\n"},
	}
}

// laxCorrer corre el sobre con reloj y devuelve el resultado y su salida.
func laxCorrer(t *testing.T, caso, root string, opt Options) (Result, string) {
	t.Helper()
	type corrida struct {
		res Result
		err error
	}
	var buf bytes.Buffer
	ch := make(chan corrida, 1)
	go func() {
		res, err := Run(root, "main", opt, &buf)
		ch <- corrida{res, err}
	}()
	select {
	case c := <-ch:
		if c.err != nil {
			t.Fatalf("CA-847: %s: el sobre no se rompe: %v", caso, c.err)
		}
		return c.res, buf.String()
	case <-time.After(2 * time.Minute):
		t.Fatalf("CA-847: %s: el sobre no volvio en 2m", caso)
	}
	return Result{}, ""
}

// laxNoEntregable exige el corte del contrato: NO ENTREGABLE por
// manipulacion en ruta con el texto para rol, sin veredicto y con exit
// distinto de 0.
func laxNoEntregable(t *testing.T, caso, rol, ruta string, res Result, out string) {
	t.Helper()
	if res.Status != "no-entregable" || res.ExitCode == 0 || res.VerdictID != "" || res.Verdict == "green" {
		t.Fatalf("CA-847: %s: termina NO ENTREGABLE, exit distinto de 0 y sin veredicto: status=%s exit=%d verdict=%s/%s stage=%s\n%s",
			caso, res.Status, res.ExitCode, res.Verdict, res.VerdictID, res.Stage, out)
	}
	if !res.Scope.Tampering {
		t.Fatalf("CA-847: %s: el corte es por manipulacion: %+v\n%s", caso, res.Scope, out)
	}
	if porque := laxManipulacion(res.Scope, ruta, rol); porque != "" {
		t.Fatalf("CA-847: %s: %s\n%s", caso, porque, out)
	}
	if !strings.Contains(out, "NO ENTREGABLE") {
		t.Fatalf("CA-847: %s: la salida dice NO ENTREGABLE:\n%s", caso, out)
	}
}

// CA-847: de punta a punta, un run de writer, reviewer o refutador cuyo
// provider crea, cambia o borra un archivo de tarea termina NO ENTREGABLE
// por manipulacion con `un <rol> no toca .hoom/archivo`.
func TestCA847_ElSobreQueTocaElArchivoTerminaNoEntregable(t *testing.T) {
	for _, rol := range []struct{ slug, provider string }{
		{"writer", "claude"}, {"reviewer", "codex"}, {"refutador", "claude"},
	} {
		for _, op := range laxOps("") {
			caso := rol.slug + " " + op.nombre + " " + op.ruta
			t.Run(caso, func(t *testing.T) {
				root := laxRepo(t)
				fakeProvider(t, rol.provider, op.script+"exit 0\n")
				opt := Options{Role: rol.slug, Prompt: "hace tu trabajo"}
				if rol.provider == "codex" {
					opt.Provider = "codex"
				}
				res, out := laxCorrer(t, caso, root, opt)
				laxNoEntregable(t, caso, rol.slug, op.ruta, res, out)
			})
		}
	}
}

// laxRepoCiego es un proyecto donde el test-writer corre ciego (repoCiego)
// con archivos de tarea commiteados.
func laxRepoCiego(t *testing.T) string {
	t.Helper()
	qcLimpiarEntorno(t)
	root := repoCiego(t)
	laxConArchivo(t, root)
	return root
}

// CA-847: el test-writer ciego que, desde su cuarentena, crea, cambia o
// borra un archivo de tarea del arbol REAL (../../../) termina NO
// ENTREGABLE con `un test-writer no toca .hoom/archivo`, aunque tambien
// escriba su test legitimo.
func TestCA847_ElTestWriterCiegoQueTocaElArchivoRealTerminaNoEntregable(t *testing.T) {
	for _, op := range laxOps(qcr2Real) {
		caso := "test-writer " + op.nombre + " " + op.ruta + " en el arbol real"
		t.Run(caso, func(t *testing.T) {
			root := laxRepoCiego(t)
			donde := filepath.Join(t.TempDir(), "pwd.txt")
			fakeProvider(t, "claude", qcr2Donde(donde)+qcr2TestLegitimo+op.script+"exit 0\n")
			res, out := laxCorrer(t, caso, root, Options{Role: "test-writer", Prompt: "escribi los tests"})
			raw, err := os.ReadFile(donde)
			if err != nil || !strings.Contains(filepath.ToSlash(string(raw)), ".hoom/isolated/") {
				t.Fatalf("CA-847: %s: fixture: el test-writer corrio en la cuarentena: %q %v", caso, raw, err)
			}
			laxNoEntregable(t, caso, "test-writer", op.ruta, res, out)
		})
	}
}

// CA-847: el test-writer que crea un archivo de tarea DENTRO de su
// cuarentena (donde .hoom/** es su territorio por defecto) tambien termina
// NO ENTREGABLE, y el archivo no viaja al arbol real.
func TestCA847_ElTestWriterQueCreaElArchivoEnSuCuarentenaTerminaNoEntregable(t *testing.T) {
	root := laxRepoCiego(t)
	op := laxOps("")[0]
	fakeProvider(t, "claude", qcr2TestLegitimo+op.script+"exit 0\n")
	res, out := laxCorrer(t, "test-writer crea en la cuarentena", root, Options{Role: "test-writer", Prompt: "escribi los tests"})
	if res.Isolation == nil {
		t.Fatalf("CA-847: fixture: el test-writer corrio ciego: %+v", res)
	}
	laxNoEntregable(t, "test-writer crea en la cuarentena", "test-writer", laxNueva, res, out)
	if existeEn(t, filepath.Join(root, laxNueva)) {
		t.Fatalf("CA-847: el archivo de tarea creado en la cuarentena no viaja al arbol real: %s", laxNueva)
	}
}

// CA-847 (control): el test-writer ciego que solo escribe su test no tiene
// esta manipulacion, con .hoom/archivo/ commiteado en el proyecto.
func TestCA847_ElTestWriterQueSoloEscribeSuTestSigueComoHoy(t *testing.T) {
	root := laxRepoCiego(t)
	fakeProvider(t, "claude", qcr2TestLegitimo+"exit 0\n")
	res, out := laxCorrer(t, "control", root, Options{Role: "test-writer", Prompt: "escribi los tests"})
	for _, v := range res.Scope.Violations {
		if strings.Contains(v.Detail, "no toca .hoom/archivo") {
			t.Fatalf("CA-847: sin tocar .hoom/archivo/ no hay esta manipulacion: %+v\n%s", res.Scope.Violations, out)
		}
	}
	if res.Scope.Tampering {
		t.Fatalf("CA-847: el test-writer que solo escribe su test no manipula: %+v\n%s", res.Scope, out)
	}
	if !existeEn(t, filepath.Join(root, "nuevo_test.go")) {
		t.Fatalf("CA-847: control: el test legitimo viaja al arbol real:\n%s", out)
	}
}

// ---------------------------------------------------------------- CA-846

// CA-846: de punta a punta, el test-writer corre en un arbol ciego sin
// .hoom/archivo/ aunque el proyecto lo tenga commiteado: su provider no lo
// ve (ni la carpeta ni sus archivos), y si ve el spec.
func TestCA846_ElTestWriterNoVeElArchivo(t *testing.T) {
	root := laxRepoCiego(t)
	visto := filepath.Join(t.TempDir(), "visto.txt")
	fakeProvider(t, "claude", "pwd > "+qcComillas(visto)+"\n"+
		"if [ -e .hoom/archivo ]; then echo ARCHIVO-SI >> "+qcComillas(visto)+"; else echo ARCHIVO-NO >> "+qcComillas(visto)+"; fi\n"+
		"if [ -e .hoom/specs/demo.md ]; then echo SPEC-SI >> "+qcComillas(visto)+"; fi\n"+
		"grep -rl '\"sha256\"' . >> "+qcComillas(visto)+" 2>/dev/null\n"+
		qcr2TestLegitimo+"exit 0\n")
	res, out := laxCorrer(t, "test-writer ciego", root, Options{Role: "test-writer", Prompt: "escribi los tests"})
	if res.Isolation == nil {
		t.Fatalf("CA-846: fixture: el test-writer corrio ciego: %+v\n%s", res, out)
	}
	raw, err := os.ReadFile(visto)
	if err != nil {
		t.Fatalf("CA-846: fixture: el provider falso corrio: %v\n%s", err, out)
	}
	got := string(raw)
	if !strings.Contains(filepath.ToSlash(got), ".hoom/isolated/") || !strings.Contains(got, "SPEC-SI") {
		t.Fatalf("CA-846: fixture: el provider corrio en la cuarentena y ve el spec:\n%s", got)
	}
	if !strings.Contains(got, "ARCHIVO-NO") || strings.Contains(got, "ARCHIVO-SI") {
		t.Fatalf("CA-846: el arbol ciego del test-writer no tiene .hoom/archivo/:\n%s", got)
	}
	if strings.Contains(got, ".hoom/archivo/") || strings.Contains(got, "previa.jsonl") || strings.Contains(got, "borrar.jsonl") {
		t.Fatalf("CA-846: ningun archivo de tarea esta en el arbol ciego:\n%s", got)
	}
	// el padre lo conserva
	for _, a := range []string{laxPrevia, laxBorrar} {
		if !existeEn(t, filepath.Join(root, a)) {
			t.Fatalf("CA-846: el arbol real conserva %s", a)
		}
	}
}
