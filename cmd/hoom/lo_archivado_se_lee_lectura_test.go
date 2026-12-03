// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre la
// LECTURA de lo archivado contra el binario real: verify --spec con la
// aprobacion y los hallazgos archivados (CA-839), resoluciones y subidas que
// se juntan sueltas o archivadas (CA-840), lineas danadas (CA-841), rutas
// repetidas (CA-842), que se lee y que no bajo .hoom/archivo (CA-843) y la
// referencia de hoom check sobre la union (CA-844).
//
// Escritos desde el spec, sin leer la implementacion. Nadie escribe archivos
// de tarea todavia (es la 1b): los arman estos tests con el formato del
// contrato, una linea por registro:
//
//	{"ruta":".hoom/findings/<id>.json","sha256":"<64 hex>","texto":"<contenido>"}
//
// "Mover" un registro es leer el suelto, agregar su linea a un archivo de
// tarea y borrar el suelto. La ruta que hoom muestra de un registro que solo
// existe archivado es `<archivo>:<linea> (<ruta>)`, con la linea desde 1.
//
// Compila el binario: se omite con -short. Todo identificador de este
// archivo lleva el prefijo lal.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/checkcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// lalAnio es la carpeta de anio de los archivos de tarea de estos tests.
const lalAnio = "2026"

// lalBlockOn activa el gate findings_open con umbral high.
const lalBlockOn = "findings:\n  block_on: high\n"

// lalReg es un registro de archivo de tarea, con las claves en el orden del
// contrato.
type lalReg struct {
	Ruta   string `json:"ruta"`
	Sha256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

func lalSha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// lalLineaSha arma la linea de un registro con el sha256 dado (que puede no
// ser el del texto).
func lalLineaSha(t *testing.T, ruta, sha string, texto []byte) string {
	t.Helper()
	raw, err := json.Marshal(lalReg{Ruta: ruta, Sha256: sha, Texto: string(texto)})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

// lalLinea arma la linea valida de un registro: el sha256 es el del texto.
func lalLinea(t *testing.T, ruta string, texto []byte) string {
	t.Helper()
	return lalLineaSha(t, ruta, lalSha(texto), texto)
}

// lalArchivoRel es la ruta (con barras, relativa a la raiz) del archivo de
// tarea nombre.
func lalArchivoRel(nombre string) string {
	return ".hoom/archivo/" + lalAnio + "/" + nombre + ".jsonl"
}

// lalRef es `<archivo>:<linea>` del contrato.
func lalRef(nombre string, linea int) string {
	return fmt.Sprintf("%s:%d", lalArchivoRel(nombre), linea)
}

// lalAgregarEn agrega lineas crudas al archivo en rel (crea las carpetas) y
// devuelve el numero de linea (desde 1) de la primera agregada.
func lalAgregarEn(t *testing.T, dir, rel string, lineas ...string) int {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	prev, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(prev) > 0 && !strings.HasSuffix(string(prev), "\n") {
		t.Fatalf("fixture: %s termina en \\n antes de agregarle lineas", rel)
	}
	n := strings.Count(string(prev), "\n") + 1
	body := string(prev) + strings.Join(lineas, "")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return n
}

// lalAgregar agrega lineas al archivo de tarea nombre.
func lalAgregar(t *testing.T, dir, nombre string, lineas ...string) int {
	t.Helper()
	return lalAgregarEn(t, dir, lalArchivoRel(nombre), lineas...)
}

func lalLeer(t *testing.T, dir, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("fixture: leer %s: %v", rel, err)
	}
	return raw
}

func lalExiste(dir, rel string) bool {
	_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel)))
	return err == nil
}

// lalCopiar agrega al archivo de tarea nombre el registro de cada suelto de
// rels, sin borrarlos; devuelve la linea de cada uno.
func lalCopiar(t *testing.T, dir, nombre string, rels ...string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, rel := range rels {
		out[rel] = lalAgregar(t, dir, nombre, lalLinea(t, rel, lalLeer(t, dir, rel)))
	}
	return out
}

// lalMover es lalCopiar y despues borra los sueltos.
func lalMover(t *testing.T, dir, nombre string, rels ...string) map[string]int {
	t.Helper()
	out := lalCopiar(t, dir, nombre, rels...)
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func lalFindingRel(id string) string { return ".hoom/findings/" + id + ".json" }
func lalResRel(id string) string     { return ".hoom/findings/" + id + ".res.json" }
func lalRaiseRel(id string) string   { return ".hoom/findings/" + id + ".raise.json" }

// lalFoto devuelve el contenido de cada archivo bajo rel (recursivo, sin
// seguir enlaces).
func lalFoto(t *testing.T, dir, rel string) map[string]string {
	t.Helper()
	out := map[string]string{}
	base := filepath.Join(dir, filepath.FromSlash(rel))
	_ = filepath.Walk(base, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			out[p] = "<" + info.Mode().String() + ">"
			return nil
		}
		raw, rerr := os.ReadFile(p)
		if rerr != nil {
			t.Fatal(rerr)
		}
		out[p] = string(raw)
		return nil
	})
	return out
}

// lalNombres lista los nombres de una carpeta (vacio si no existe).
func lalNombres(t *testing.T, dir, rel string) []string {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// lalHallazgo registra con el binario un hallazgo de severidad sev y, si
// task no es vacia, de esa tarea.
func lalHallazgo(t *testing.T, bin, dir, sev, task string) string {
	t.Helper()
	args := []string{"finding", "add", "--sev", sev, "--lens", "risk", "--file", "app.go", "--author", "reviewer@codex"}
	if task != "" {
		args = append(args, "--task", task)
	}
	args = append(args, "hallazgo "+sev+" de lo archivado")
	res := qcCorrer(t, bin, dir, qcSinCorrida, args...)
	if res.exit != 0 {
		t.Fatalf("fixture: hoom finding add salio %d\n%s", res.exit, res.todo())
	}
	m := qcIDRe.FindStringSubmatch(res.stdout)
	if m == nil {
		t.Fatalf("fixture: no encontre el id en la salida de finding add:\n%s", res.stdout)
	}
	return m[1]
}

// lalResolver refuta un hallazgo con el binario, fuera de toda corrida.
func lalResolver(t *testing.T, bin, dir, id, evidencia string) {
	t.Helper()
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "resolve", id, "--as", "refutado", "--evidence", evidencia); r.exit != 0 {
		t.Fatalf("fixture: hoom finding resolve %s salio %d\n%s", id, r.exit, r.todo())
	}
}

// lalSubir sube un hallazgo con el binario.
func lalSubir(t *testing.T, bin, dir, id string) {
	t.Helper()
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "raise", id, "--reason", "toca el cobro"); r.exit != 0 {
		t.Fatalf("fixture: hoom finding raise %s salio %d\n%s", id, r.exit, r.todo())
	}
}

// lalSpec escribe un spec minimo .hoom/specs/<slug>.md y devuelve su ruta
// relativa.
func lalSpec(t *testing.T, dir, slug string) string {
	t.Helper()
	rel := ".hoom/specs/" + slug + ".md"
	body := "# Spec: " + slug + "\n\n## Objetivo\nx\n\n## No-goals\nx\n\n## Contratos\nx\n\n## Casos limite\nx\n\n" +
		"## Criterios de aceptacion\n\n- CA-1: lo archivado se lee. [verifica: true]\n\n## Decisiones\nx\n\n## Riesgos\nx\n"
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return rel
}

// lalVerify corre `hoom verify <args> --json` y devuelve la salida y el
// veredicto de stdout.
func lalVerify(t *testing.T, bin, dir string, args ...string) (qcSalida, verdict.Verdict) {
	t.Helper()
	s := qcCorrer(t, bin, dir, qcSinCorrida, append(append([]string{"verify"}, args...), "--json")...)
	var v verdict.Verdict
	if err := json.Unmarshal([]byte(s.stdout), &v); err != nil {
		t.Fatalf("hoom verify %v --json da el veredicto en stdout: %v\n%s", args, err, s.todo())
	}
	return s, v
}

func lalGate(v verdict.Verdict, nombre string) *verdict.GateResult {
	for i := range v.Gates {
		if v.Gates[i].Name == nombre {
			return &v.Gates[i]
		}
	}
	return nil
}

// lalFO devuelve el gate findings_open de un hoom verify --json (sin spec).
func lalFO(t *testing.T, ca, caso, bin, dir string) (qcSalida, verdict.GateResult) {
	t.Helper()
	s, v := lalVerify(t, bin, dir)
	g := lalGate(v, "findings_open")
	if g == nil {
		t.Fatalf("%s (%s): con block_on el veredicto trae findings_open: %+v", ca, caso, v.Gates)
	}
	return s, *g
}

// lalFallaCerrado exige que findings_open sea ERROR (fallar cerrado) y que
// sus notas o su cola nombren cada texto de quiero.
func lalFallaCerrado(t *testing.T, ca, caso, bin, dir string, quiero ...string) verdict.GateResult {
	t.Helper()
	s, g := lalFO(t, ca, caso, bin, dir)
	if g.Status != verdict.StatusError {
		t.Fatalf("%s (%s): findings_open falla cerrado (ERROR), fue %s: %q %q\n%s", ca, caso, g.Status, g.Notes, g.OutputTail, s.todo())
	}
	if s.exit == 0 {
		t.Fatalf("%s (%s): con findings_open en ERROR verify no sale 0\n%s", ca, caso, s.todo())
	}
	todo := g.Notes + "\n" + g.OutputTail
	for _, q := range quiero {
		if !strings.Contains(todo, q) {
			t.Fatalf("%s (%s): findings_open nombra %q:\nnotes: %s\ntail: %s", ca, caso, q, g.Notes, g.OutputTail)
		}
	}
	return g
}

// lalEstados es el estado de cada gate de un veredicto.
func lalEstados(v verdict.Verdict) map[string]string {
	out := map[string]string{}
	for _, g := range v.Gates {
		out[g.Name] = g.Status
	}
	return out
}

// lalLista corre `hoom finding list --json` y devuelve sus avisos y sus
// hallazgos (indexados por id).
func lalLista(t *testing.T, ca, bin, dir string) (qcSalida, []string, map[string]map[string]any) {
	t.Helper()
	s := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "list", "--json")
	var v struct {
		Warnings []string         `json:"warnings"`
		Findings []map[string]any `json:"findings"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &v); err != nil {
		t.Fatalf("%s: hoom finding list --json es JSON: %v\n%s", ca, err, s.todo())
	}
	out := map[string]map[string]any{}
	for _, f := range v.Findings {
		id, _ := f["id"].(string)
		if _, dup := out[id]; dup {
			t.Fatalf("%s: hoom finding list --json trae %s una sola vez:\n%s", ca, id, s.stdout)
		}
		out[id] = f
	}
	return s, v.Warnings, out
}

func lalAbierto(f map[string]any) bool {
	return f != nil && f["status"] == "abierto" && f["resolution"] == nil
}

func lalBloquea(f map[string]any) bool {
	b, _ := f["bloquea"].(bool)
	return b
}

// lalUnwrapRe deshace `<archivo>:<linea> (<ruta>)` en `<ruta>`.
var lalUnwrapRe = regexp.MustCompile(`\.hoom/archivo/[^\s:()]+\.jsonl:\d+ \(([^()\s]+)\)`)

// lalNormal es la salida con la unica diferencia admitida borrada: las rutas
// de los registros archivados (y el prefijo absoluto del proyecto).
func lalNormal(dir, s string) string {
	s = strings.ReplaceAll(s, dir+string(filepath.Separator), "")
	s = strings.ReplaceAll(s, dir+"/", "")
	return lalUnwrapRe.ReplaceAllString(s, "$1")
}

func lalMismaSalida(dir string, a, b qcSalida) bool {
	return a.exit == b.exit && lalNormal(dir, a.stdout) == lalNormal(dir, b.stdout) && lalNormal(dir, a.stderr) == lalNormal(dir, b.stderr)
}

// lalNombra busca `<algo>.hoom/archivo/...jsonl:<n>` con el prefijo dado
// justo antes (por ejemplo "archivo ilegible "), admitiendo que el archivo
// venga con ruta absoluta.
func lalNombra(texto, prefijo, ref string) bool {
	re := regexp.MustCompile(regexp.QuoteMeta(prefijo) + `\S*` + regexp.QuoteMeta(ref) + `(\D|$)`)
	return re.MatchString(texto)
}

// ---------------------------------------------------------------------------
// CA-839: verify --spec con la aprobacion y los hallazgos archivados
// ---------------------------------------------------------------------------

// CA-839: con la aprobacion vigente y los hallazgos cerrados (con sus
// resoluciones) archivados, `hoom verify --spec` da los mismos estados de
// gate y el mismo exit que con todo suelto: spec_approved pasa y
// findings_open pasa. El veredicto nuevo queda suelto en .hoom/verdicts/ y
// nada cambia bajo .hoom/archivo/ ni reaparece suelto.
func TestCA839_VerifySpecConAprobacionYCerradosArchivados(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	spec := lalSpec(t, dir, "lal-tarea")
	antes := lalNombres(t, dir, ".hoom/approvals")
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", spec); r.exit != 0 {
		t.Fatalf("fixture: hoom spec approve salio %d\n%s", r.exit, r.todo())
	}
	despues := lalNombres(t, dir, ".hoom/approvals")
	if len(despues) != len(antes)+1 {
		t.Fatalf("fixture: spec approve escribe un registro: %v -> %v", antes, despues)
	}
	habia := map[string]bool{}
	for _, n := range antes {
		habia[n] = true
	}
	var ap string
	for _, n := range despues {
		if !habia[n] {
			ap = ".hoom/approvals/" + n
		}
	}
	c1 := lalHallazgo(t, bin, dir, "high", "lal-tarea")
	lalResolver(t, bin, dir, c1, "TestLal1 demuestra que no pasa")
	c2 := lalHallazgo(t, bin, dir, "medium", "")
	lalResolver(t, bin, dir, c2, "TestLal2 demuestra que no pasa")

	sS, sV := lalVerify(t, bin, dir, "--spec", spec)
	if g := lalGate(sV, "spec_approved"); g == nil || g.Status != verdict.StatusPass {
		t.Fatalf("fixture: con todo suelto spec_approved pasa: %+v", g)
	}
	if g := lalGate(sV, "findings_open"); g == nil || g.Status != verdict.StatusPass {
		t.Fatalf("fixture: con todo suelto findings_open pasa: %+v", g)
	}

	movidos := []string{ap, lalFindingRel(c1), lalResRel(c1), lalFindingRel(c2), lalResRel(c2)}
	lalMover(t, dir, "lal-tarea", movidos...)
	foto := lalFoto(t, dir, ".hoom/archivo")
	vers := lalNombres(t, dir, ".hoom/verdicts")

	aS, aV := lalVerify(t, bin, dir, "--spec", spec)
	if aS.exit != sS.exit || !reflect.DeepEqual(lalEstados(sV), lalEstados(aV)) {
		t.Fatalf("CA-839: verify --spec da los mismos estados y exit con lo archivado:\nsuelto %d %v\narchivado %d %v\n%s",
			sS.exit, lalEstados(sV), aS.exit, lalEstados(aV), aS.todo())
	}
	if g := lalGate(aV, "spec_approved"); g == nil || g.Status != verdict.StatusPass {
		t.Fatalf("CA-839: spec_approved pasa con la aprobacion vigente archivada: %+v", g)
	}
	if aV.Verdict != sV.Verdict {
		t.Fatalf("CA-839: el veredicto es el mismo: %s vs %s", sV.Verdict, aV.Verdict)
	}
	nuevos := lalNombres(t, dir, ".hoom/verdicts")
	if len(nuevos) != len(vers)+1 {
		t.Fatalf("CA-839: el veredicto nuevo queda suelto en .hoom/verdicts/: %d -> %d", len(vers), len(nuevos))
	}
	if !reflect.DeepEqual(foto, lalFoto(t, dir, ".hoom/archivo")) {
		t.Fatalf("CA-839: verify no escribe en .hoom/archivo/")
	}
	for _, rel := range movidos {
		if lalExiste(dir, rel) {
			t.Fatalf("CA-839: verify no escribe un suelto en una ruta archivada: %s", rel)
		}
	}
}

// CA-839: findings_open falla igual (FAIL, nombrando el hallazgo, mismo
// exit) con un hallazgo abierto de la tarea archivado que suelto.
func TestCA839_FindingsOpenFallaIgualConUnAbiertoArchivado(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	spec := lalSpec(t, dir, "lal-tarea")
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", spec); r.exit != 0 {
		t.Fatalf("fixture: hoom spec approve salio %d\n%s", r.exit, r.todo())
	}
	abierto := lalHallazgo(t, bin, dir, "high", "lal-tarea")
	sS, sV := lalVerify(t, bin, dir, "--spec", spec)
	g := lalGate(sV, "findings_open")
	if g == nil || g.Status != verdict.StatusFail || !strings.Contains(g.Notes, abierto) {
		t.Fatalf("fixture: con el abierto suelto findings_open FAIL nombrandolo: %+v", g)
	}
	lalMover(t, dir, "lal-tarea", lalFindingRel(abierto))
	aS, aV := lalVerify(t, bin, dir, "--spec", spec)
	ga := lalGate(aV, "findings_open")
	if ga == nil || ga.Status != verdict.StatusFail || !strings.Contains(ga.Notes, abierto) {
		t.Fatalf("CA-839: con el abierto archivado findings_open falla igual (FAIL nombrando %s): %+v\n%s", abierto, ga, aS.todo())
	}
	if aS.exit != sS.exit || !reflect.DeepEqual(lalEstados(sV), lalEstados(aV)) {
		t.Fatalf("CA-839: mismos estados y exit: suelto %d %v, archivado %d %v", sS.exit, lalEstados(sV), aS.exit, lalEstados(aV))
	}
	if ga.Scope != g.Scope {
		t.Fatalf("CA-839: el alcance de findings_open no cambia: %q vs %q", g.Scope, ga.Scope)
	}
}

// CA-839 (hostil): con la aprobacion archivada, aprobar otra vez el mismo
// contenido la encuentra: no escribe un suelto en la ruta archivada ni toca
// .hoom/archivo/.
func TestCA839_AprobarOtraVezConLaAprobacionArchivadaNoEscribe(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	spec := lalSpec(t, dir, "lal-tarea")
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", spec); r.exit != 0 {
		t.Fatalf("fixture: hoom spec approve salio %d\n%s", r.exit, r.todo())
	}
	nombres := lalNombres(t, dir, ".hoom/approvals")
	if len(nombres) != 1 {
		t.Fatalf("fixture: una aprobacion: %v", nombres)
	}
	ap := ".hoom/approvals/" + nombres[0]
	otra := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", spec)
	lalMover(t, dir, "lal-tarea", ap)
	foto := lalFoto(t, dir, ".hoom/archivo")
	r := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", spec)
	if r.exit != 0 {
		t.Fatalf("CA-839: re-aprobar el mismo contenido con la aprobacion archivada sale 0: %d\n%s", r.exit, r.todo())
	}
	if n := lalNombres(t, dir, ".hoom/approvals"); len(n) != 0 {
		t.Fatalf("CA-839: nada escribe un suelto en una ruta archivada (ni otra aprobacion del mismo contenido): %v\n%s", n, r.todo())
	}
	if !reflect.DeepEqual(foto, lalFoto(t, dir, ".hoom/archivo")) {
		t.Fatalf("CA-839: approve no toca .hoom/archivo/")
	}
	if !lalMismaSalida(dir, otra, r) {
		t.Fatalf("CA-839: re-aprobar con la aprobacion archivada dice lo mismo que con la suelta:\n--- suelta ---\n%s\n--- archivada ---\n%s", otra.todo(), r.todo())
	}
	st := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "status", spec)
	if st.exit != 0 || !strings.Contains(st.stdout, "hoom spec: APROBADO (vigente)") {
		t.Fatalf("CA-839: spec status ve la aprobacion archivada: %d\n%s", st.exit, st.todo())
	}
}

// ---------------------------------------------------------------------------
// CA-840: resoluciones y subidas sueltas o archivadas se juntan
// ---------------------------------------------------------------------------

// CA-840: una resolucion suelta cierra un hallazgo archivado: resolve lo
// encuentra archivado, escribe la resolucion suelta, y el hallazgo queda
// cerrado en la lista y en findings_open.
func TestCA840_ResolucionSueltaCierraUnHallazgoArchivado(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	id := lalHallazgo(t, bin, dir, "high", "")
	lalMover(t, dir, "lal", lalFindingRel(id))
	foto := lalFoto(t, dir, ".hoom/archivo")
	r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "resolve", id, "--as", "refutado", "--evidence", "TestLal lo tumba")
	if r.exit != 0 {
		t.Fatalf("CA-840: resolve encuentra el hallazgo archivado y cierra: %d\n%s", r.exit, r.todo())
	}
	if !lalExiste(dir, lalResRel(id)) {
		t.Fatalf("CA-840: lo nuevo se escribe suelto: falta %s", lalResRel(id))
	}
	if lalExiste(dir, lalFindingRel(id)) {
		t.Fatalf("CA-840: resolve no escribe un suelto en la ruta archivada %s", lalFindingRel(id))
	}
	if !reflect.DeepEqual(foto, lalFoto(t, dir, ".hoom/archivo")) {
		t.Fatalf("CA-840: resolve no toca .hoom/archivo/")
	}
	_, avisos, fs := lalLista(t, "CA-840", bin, dir)
	if f, ok := fs[id]; !ok || lalAbierto(f) {
		t.Fatalf("CA-840: el hallazgo archivado queda cerrado por la resolucion suelta: %v (avisos %v)", f, avisos)
	}
	if len(avisos) != 0 {
		t.Fatalf("CA-840: sin avisos: %v", avisos)
	}
	if _, g := lalFO(t, "CA-840", "resolucion suelta", bin, dir); g.Status != verdict.StatusPass {
		t.Fatalf("CA-840: findings_open pasa: %s %q %q", g.Status, g.Notes, g.OutputTail)
	}
}

// CA-840: una resolucion archivada cierra un hallazgo suelto, en la lista y
// en findings_open, igual que suelta.
func TestCA840_ResolucionArchivadaCierraUnHallazgoSuelto(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	id := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, id, "TestLal lo tumba")
	_, _, antes := lalLista(t, "CA-840", bin, dir)
	lalMover(t, dir, "lal", lalResRel(id))
	_, avisos, fs := lalLista(t, "CA-840", bin, dir)
	f, ok := fs[id]
	if !ok || lalAbierto(f) {
		t.Fatalf("CA-840: la resolucion archivada cierra el hallazgo suelto: %v (avisos %v)", f, avisos)
	}
	if f["status"] != antes[id]["status"] || !reflect.DeepEqual(f["resolution"], antes[id]["resolution"]) {
		t.Fatalf("CA-840: cerrado igual que con la resolucion suelta:\nantes %v\ndespues %v", antes[id], f)
	}
	if len(avisos) != 0 {
		t.Fatalf("CA-840: sin avisos: %v", avisos)
	}
	if _, g := lalFO(t, "CA-840", "resolucion archivada", bin, dir); g.Status != verdict.StatusPass {
		t.Fatalf("CA-840: findings_open pasa con la resolucion archivada: %s %q %q", g.Status, g.Notes, g.OutputTail)
	}
}

// CA-840: hallazgo y resolucion en dos archivos de tarea distintos tambien
// se juntan (hostil: no solo dentro del mismo archivo).
func TestCA840_HallazgoYResolucionEnArchivosDistintos(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	id := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, id, "TestLal lo tumba")
	lalMover(t, dir, "uno", lalFindingRel(id))
	lalMover(t, dir, "otro", lalResRel(id))
	_, avisos, fs := lalLista(t, "CA-840", bin, dir)
	if f, ok := fs[id]; !ok || lalAbierto(f) || len(avisos) != 0 {
		t.Fatalf("CA-840: hallazgo y resolucion de dos archivos de tarea se juntan: %v (avisos %v)", f, avisos)
	}
	if _, g := lalFO(t, "CA-840", "dos archivos", bin, dir); g.Status != verdict.StatusPass {
		t.Fatalf("CA-840: findings_open pasa: %s %q %q", g.Status, g.Notes, g.OutputTail)
	}
}

// CA-840: una subida suelta sube un hallazgo archivado (raise lo encuentra y
// escribe la subida suelta), y una subida archivada sube uno suelto; raise
// otra vez con la subida archivada dice `ya estaba subido` sin escribir.
func TestCA840_SubidasSueltasYArchivadas(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	arch := lalHallazgo(t, bin, dir, "low", "")
	lalMover(t, dir, "lal", lalFindingRel(arch))
	r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "raise", arch, "--reason", "toca el cobro")
	if r.exit != 0 || !strings.Contains(r.stdout, "hallazgo "+arch+" subido: ahora bloquea") {
		t.Fatalf("CA-840: raise encuentra el hallazgo archivado y lo sube: %d\n%s", r.exit, r.todo())
	}
	if !lalExiste(dir, lalRaiseRel(arch)) || lalExiste(dir, lalFindingRel(arch)) {
		t.Fatalf("CA-840: la subida se escribe suelta y el hallazgo no reaparece suelto")
	}

	suelto := lalHallazgo(t, bin, dir, "low", "")
	lalSubir(t, bin, dir, suelto)
	lalMover(t, dir, "lal", lalRaiseRel(suelto))
	foto := lalFoto(t, dir, ".hoom/archivo")

	_, avisos, fs := lalLista(t, "CA-840", bin, dir)
	for _, id := range []string{arch, suelto} {
		if f := fs[id]; !lalAbierto(f) || !lalBloquea(f) {
			t.Fatalf("CA-840: %s abierto y subido (bloquea): %v (avisos %v)", id, f, avisos)
		}
	}
	if len(avisos) != 0 {
		t.Fatalf("CA-840: sin avisos: %v", avisos)
	}
	_, g := lalFO(t, "CA-840", "subidas", bin, dir)
	if g.Status != verdict.StatusFail || !strings.Contains(g.Notes, arch) || !strings.Contains(g.Notes, suelto) {
		t.Fatalf("CA-840: los dos lows subidos bloquean en findings_open: %s %q", g.Status, g.Notes)
	}

	otra := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "raise", suelto, "--reason", "otra razon")
	if otra.exit != 0 || !strings.Contains(otra.stdout, "hallazgo "+suelto+" ya estaba subido") {
		t.Fatalf("CA-840: con la subida archivada raise dice `ya estaba subido`: %d\n%s", otra.exit, otra.todo())
	}
	if lalExiste(dir, lalRaiseRel(suelto)) || !reflect.DeepEqual(foto, lalFoto(t, dir, ".hoom/archivo")) {
		t.Fatalf("CA-840: raise de un subido archivado no escribe nada")
	}
}

// CA-840: `hoom finding resolve` de un hallazgo cuya resolucion esta
// archivada se niega como con la resolucion suelta (mismo exit, mismo
// mensaje salvo la ruta archivada) y no escribe nada: ni un suelto ni el
// archivo de tarea. Tambien con el hallazgo archivado.
func TestCA840_ResolveConLaResolucionArchivadaSeNiega(t *testing.T) {
	bin := qcHoom(t)
	for _, tambienHallazgo := range []bool{false, true} {
		caso := "resolucion archivada"
		if tambienHallazgo {
			caso = "hallazgo y resolucion archivados"
		}
		dir := vdtRepo(t, lalBlockOn)
		id := lalHallazgo(t, bin, dir, "high", "")
		lalResolver(t, bin, dir, id, "TestLal lo tumba")
		otra := []string{"finding", "resolve", id, "--as", "refutado", "--evidence", "otra evidencia"}
		suelta := qcCorrer(t, bin, dir, qcSinCorrida, otra...)
		if suelta.exit == 0 {
			t.Fatalf("fixture: resolve de un hallazgo ya resuelto se niega: %s", suelta.todo())
		}
		res := lalLeer(t, dir, lalResRel(id))
		movidos := []string{lalResRel(id)}
		if tambienHallazgo {
			movidos = append(movidos, lalFindingRel(id))
		}
		lalMover(t, dir, "lal", movidos...)
		foto := lalFoto(t, dir, ".hoom/archivo")
		archivada := qcCorrer(t, bin, dir, qcSinCorrida, otra...)
		if !lalMismaSalida(dir, suelta, archivada) {
			t.Fatalf("CA-840 (%s): resolve se niega como con la resolucion suelta:\n--- suelta (%d) ---\n%s\n--- archivada (%d) ---\n%s",
				caso, suelta.exit, suelta.todo(), archivada.exit, archivada.todo())
		}
		for _, rel := range movidos {
			if lalExiste(dir, rel) {
				t.Fatalf("CA-840 (%s): la negativa no escribe un suelto: %s", caso, rel)
			}
		}
		if !reflect.DeepEqual(foto, lalFoto(t, dir, ".hoom/archivo")) {
			t.Fatalf("CA-840 (%s): la negativa no toca el archivo de tarea", caso)
		}
		_, _, fs := lalLista(t, "CA-840", bin, dir)
		if lalAbierto(fs[id]) {
			t.Fatalf("CA-840 (%s): el hallazgo sigue cerrado por la resolucion archivada: %v", caso, fs[id])
		}
		if !strings.Contains(string(res), "TestLal lo tumba") {
			t.Fatalf("fixture: la resolucion original trae su evidencia: %s", res)
		}
	}
}

// ---------------------------------------------------------------------------
// CA-841: lineas danadas
// ---------------------------------------------------------------------------

// lalDano arma, para el hallazgo id con bytes texto, una linea danada.
type lalDano struct {
	caso       string
	atribuible bool
	linea      func(t *testing.T, id string, texto []byte) string
}

func lalJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func lalDanos() []lalDano {
	conRuta := func(ruta func(id string) string) func(*testing.T, string, []byte) string {
		return func(t *testing.T, id string, texto []byte) string { return lalLinea(t, ruta(id), texto) }
	}
	return []lalDano{
		{"JSON roto", false, func(t *testing.T, id string, texto []byte) string {
			return `{"ruta":"` + lalFindingRel(id) + `","sha256":"` + lalSha(texto) + `","texto":` + "\n"
		}},
		{"no es JSON", false, func(t *testing.T, id string, texto []byte) string { return "esto no es json\n" }},
		{"un arreglo", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, []string{lalFindingRel(id), lalSha(texto), string(texto)})
		}},
		{"null", false, func(t *testing.T, id string, texto []byte) string { return "null\n" }},
		{"objeto vacio", false, func(t *testing.T, id string, texto []byte) string { return "{}\n" }},
		{"una clave de mas", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]string{"ruta": lalFindingRel(id), "sha256": lalSha(texto), "texto": string(texto), "autor": "x"})
		}},
		{"sin sha256", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]string{"ruta": lalFindingRel(id), "texto": string(texto)})
		}},
		{"sin texto", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]string{"ruta": lalFindingRel(id), "sha256": lalSha(texto)})
		}},
		{"sin ruta", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]string{"sha256": lalSha(texto), "texto": string(texto)})
		}},
		{"clave con mayuscula", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]string{"Ruta": lalFindingRel(id), "sha256": lalSha(texto), "texto": string(texto)})
		}},
		{"ruta que no es texto", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]any{"ruta": 7, "sha256": lalSha(texto), "texto": string(texto)})
		}},
		{"texto que no es texto", false, func(t *testing.T, id string, texto []byte) string {
			return lalJSON(t, map[string]any{"ruta": lalFindingRel(id), "sha256": lalSha(texto), "texto": map[string]any{"id": id}})
		}},
		{"ruta con subcarpeta", false, conRuta(func(id string) string { return ".hoom/findings/sub/" + id + ".json" })},
		{"ruta con ..", false, conRuta(func(id string) string { return ".hoom/findings/../findings/" + id + ".json" })},
		{"ruta que sale con ..", false, conRuta(func(id string) string { return ".hoom/verdicts/../../" + id + ".json" })},
		{"ruta en .hoom/runs", false, conRuta(func(id string) string { return ".hoom/runs/" + id + ".json" })},
		{"ruta en .hoom/specs", false, conRuta(func(id string) string { return ".hoom/specs/" + id + ".json" })},
		{"ruta en la raiz", false, conRuta(func(id string) string { return id + ".json" })},
		{"ruta absoluta", false, conRuta(func(id string) string { return "/.hoom/findings/" + id + ".json" })},
		{"ruta con barras invertidas", false, conRuta(func(id string) string { return `.hoom\findings\` + id + ".json" })},
		{"ruta sin .json", false, conRuta(func(id string) string { return ".hoom/findings/" + id + ".txt" })},
		{"ruta sin extension", false, conRuta(func(id string) string { return ".hoom/findings/" + id })},
		{"ruta que es la carpeta", false, conRuta(func(id string) string { return ".hoom/findings/" })},
		{"sha256 distinto", true, func(t *testing.T, id string, texto []byte) string {
			return lalLineaSha(t, lalFindingRel(id), lalSha([]byte("otro contenido")), texto)
		}},
		{"sha256 en mayusculas", true, func(t *testing.T, id string, texto []byte) string {
			return lalLineaSha(t, lalFindingRel(id), strings.ToUpper(lalSha(texto)), texto)
		}},
		{"sha256 corto", true, func(t *testing.T, id string, texto []byte) string {
			return lalLineaSha(t, lalFindingRel(id), lalSha(texto)[:63], texto)
		}},
		{"texto cambiado", true, func(t *testing.T, id string, texto []byte) string {
			return lalLineaSha(t, lalFindingRel(id), lalSha(texto), append(append([]byte{}, texto...), ' '))
		}},
	}
}

// CA-841: cada dano de la linea de un hallazgo hace fallar cerrado
// findings_open nombrando `<archivo>:<linea>`. Las no atribuibles a una ruta
// valida dicen `archivo ilegible <archivo>:<linea>`. La linea danada va entre
// dos validas, para que el numero de linea sea el suyo. Un hallazgo low
// valido como texto no salva la linea: igual falla cerrado.
func TestCA841_CadaDanoDeLaLineaDeUnHallazgoFallaCerrado(t *testing.T) {
	bin := qcHoom(t)
	for _, d := range lalDanos() {
		dir := vdtRepo(t, lalBlockOn)
		lalHallazgo(t, bin, dir, "low", "")
		antes := lalHallazgo(t, bin, dir, "low", "")
		victima := lalHallazgo(t, bin, dir, "low", "")
		despues := lalHallazgo(t, bin, dir, "low", "")
		lalMover(t, dir, "danos", lalFindingRel(antes))
		texto := lalLeer(t, dir, lalFindingRel(victima))
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(lalFindingRel(victima)))); err != nil {
			t.Fatal(err)
		}
		n := lalAgregar(t, dir, "danos", d.linea(t, victima, texto))
		if n != 2 {
			t.Fatalf("fixture: la linea danada es la 2, fue %d", n)
		}
		lalMover(t, dir, "danos", lalFindingRel(despues))
		ref := lalRef("danos", 2)
		g := lalFallaCerrado(t, "CA-841", d.caso, bin, dir, ref)
		todo := g.Notes + "\n" + g.OutputTail
		if !d.atribuible && !lalNombra(todo, "archivo ilegible ", ref) {
			t.Fatalf("CA-841 (%s): una linea no atribuible dice `archivo ilegible %s`:\nnotes: %s\ntail: %s", d.caso, ref, g.Notes, g.OutputTail)
		}
		for _, otra := range []string{lalRef("danos", 1), lalRef("danos", 3)} {
			if lalNombra(todo, "", otra) {
				t.Fatalf("CA-841 (%s): las lineas validas no se nombran como danadas (%s):\n%s", d.caso, otra, todo)
			}
		}
	}
}

// CA-841: una linea danada sin `\n` al final (la ultima del archivo) tambien
// cuenta y falla cerrado (hostil).
func TestCA841_UltimaLineaDanadaSinFinDeLinea(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	a := lalHallazgo(t, bin, dir, "low", "")
	lalMover(t, dir, "danos", lalFindingRel(a))
	p := filepath.Join(dir, filepath.FromSlash(lalArchivoRel("danos")))
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(raw, []byte(`{"ruta":".hoom/findings/x.json"`)...), 0o644); err != nil {
		t.Fatal(err)
	}
	lalFallaCerrado(t, "CA-841", "ultima linea rota sin \\n", bin, dir, lalRef("danos", 2))
}

// CA-841: con sha256 distinto, un veredicto archivado da el aviso de
// veredicto ilegible nombrando `<archivo>:<linea>`, y no es la referencia de
// hoom check: lo es el completo de antes.
func TestCA841_VeredictoConSha256DistintoAvisaIlegible(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	verde, pVerde := lckVer(t, dir, lckT0, verdict.StatusPass, false)
	sin := qcCorrer(t, bin, dir, qcSinCorrida, "check")
	_, p := lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusFail, false)
	rel := ".hoom/verdicts/" + filepath.Base(p)
	texto := lalLeer(t, dir, rel)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	// linea 1: una copia con los mismos bytes del verde suelto (cuenta una vez)
	lalCopiar(t, dir, "lal", ".hoom/verdicts/"+filepath.Base(pVerde))
	n := lalAgregar(t, dir, "lal", lalLineaSha(t, rel, lalSha([]byte("otro")), texto))
	ref := lalRef("lal", n)
	res, err := checkcmd.Run(dir, "main")
	if err != nil {
		t.Fatalf("CA-841: checkcmd.Run: %v", err)
	}
	if res.VerdictID != verde.ID || !res.OK {
		t.Fatalf("CA-841: un veredicto danado no es la referencia: es %s (verde): %+v", verde.ID, res)
	}
	con := qcCorrer(t, bin, dir, qcSinCorrida, "check")
	if !lalNombra(con.todo(), "", ref) {
		t.Fatalf("CA-841: hoom check da el aviso de veredicto ilegible nombrando %s:\n%s", ref, con.todo())
	}
	if !strings.Contains(strings.ToLower(con.todo()), "ilegible") {
		t.Fatalf("CA-841: el aviso es el de veredicto ilegible:\n%s", con.todo())
	}
	if con.exit != sin.exit {
		t.Fatalf("CA-841: el aviso no cambia el exit de check: %d vs %d\n%s", sin.exit, con.exit, con.todo())
	}
}

// CA-841: una resolucion archivada con sha256 distinto deja abierto su
// hallazgo, con aviso que nombra `<archivo>:<linea>`; findings_open no pasa
// (el high sigue abierto) y avisa. Una subida archivada con sha256 distinto
// avisa y no sube nada.
func TestCA841_ResolucionYSubidaConSha256Distinto(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	alto := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, alto, "TestLal lo tumba")
	bajo := lalHallazgo(t, bin, dir, "low", "")
	lalSubir(t, bin, dir, bajo)
	dano := func(rel string) string {
		texto := lalLeer(t, dir, rel)
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
		return lalRef("lal", lalAgregar(t, dir, "lal", lalLineaSha(t, rel, lalSha([]byte("otro")), texto)))
	}
	refRes := dano(lalResRel(alto))
	refRaise := dano(lalRaiseRel(bajo))

	s, avisos, fs := lalLista(t, "CA-841", bin, dir)
	if s.exit != 0 {
		t.Fatalf("CA-841: un registro danado avisa, no rompe la lista: %d\n%s", s.exit, s.todo())
	}
	if !lalAbierto(fs[alto]) {
		t.Fatalf("CA-841: una resolucion danada deja abierto su hallazgo: %v", fs[alto])
	}
	if !lalAbierto(fs[bajo]) || lalBloquea(fs[bajo]) {
		t.Fatalf("CA-841: una subida danada no sube nada: %v", fs[bajo])
	}
	todas := strings.Join(avisos, "\n")
	for _, ref := range []string{refRes, refRaise} {
		if !lalNombra(todas, "", ref) {
			t.Fatalf("CA-841: los avisos nombran %s: %v", ref, avisos)
		}
	}
	_, g := lalFO(t, "CA-841", "resolucion danada", bin, dir)
	if g.Status == verdict.StatusPass || !strings.Contains(g.Notes+g.OutputTail, alto) {
		t.Fatalf("CA-841: con la resolucion danada el high sigue abierto en findings_open: %s %q %q", g.Status, g.Notes, g.OutputTail)
	}
	if !lalNombra(g.Notes+"\n"+g.OutputTail, "", refRes) {
		t.Fatalf("CA-841: findings_open avisa de la resolucion danada %s: %q %q", refRes, g.Notes, g.OutputTail)
	}
}

// ---------------------------------------------------------------------------
// CA-842: la misma ruta suelta y archivada
// ---------------------------------------------------------------------------

// CA-842: la misma ruta suelta y archivada con los mismos bytes cuenta una
// vez y sin aviso: la lista, findings_open y el exit son identicos a sin el
// archivo de tarea. Tambien con la misma ruta dos veces con el mismo texto
// en dos archivos de tarea.
func TestCA842_MismosBytesCuentaUnaVezSinAviso(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	alto := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, alto, "TestLal lo tumba")
	bajo := lalHallazgo(t, bin, dir, "low", "")
	lalSubir(t, bin, dir, bajo)
	abierto := lalHallazgo(t, bin, dir, "high", "")
	antesL := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "list", "--json")
	antesT := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "list")
	_, antesG := lalFO(t, "CA-842", "antes", bin, dir)
	rels := []string{lalFindingRel(alto), lalResRel(alto), lalFindingRel(bajo), lalRaiseRel(bajo), lalFindingRel(abierto)}
	lalCopiar(t, dir, "uno", rels...)
	lalCopiar(t, dir, "dos", rels...)
	despL := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "list", "--json")
	despT := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "list")
	for _, par := range []struct {
		nombre string
		a, b   qcSalida
	}{{"finding list --json", antesL, despL}, {"finding list", antesT, despT}} {
		if par.a.exit != par.b.exit || par.a.stdout != par.b.stdout || par.a.stderr != par.b.stderr {
			t.Fatalf("CA-842: %s es identico con copias de los mismos bytes:\n--- antes ---\n%s\n--- despues ---\n%s", par.nombre, par.a.todo(), par.b.todo())
		}
	}
	_, despG := lalFO(t, "CA-842", "despues", bin, dir)
	if antesG.Status != despG.Status || antesG.Notes != despG.Notes || antesG.OutputTail != despG.OutputTail {
		t.Fatalf("CA-842: findings_open identico:\nantes %+v\ndespues %+v", antesG, despG)
	}
	if strings.Contains(despL.todo()+despT.todo()+despG.OutputTail, "copia distinta") {
		t.Fatalf("CA-842: con los mismos bytes no hay aviso de copia distinta")
	}
}

// CA-842: con bytes distintos cuenta la suelta y se avisa `copia distinta de
// <ruta> en <archivo>:<linea>`: una resolucion archivada distinta no cambia
// la suelta, y un hallazgo archivado que dice low no baja al high suelto.
func TestCA842_BytesDistintosCuentaLaSueltaYAvisa(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	cerrado := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, cerrado, "TestLalSuelta lo tumba")
	alto := lalHallazgo(t, bin, dir, "high", "")

	resOtra := []byte(strings.Replace(string(lalLeer(t, dir, lalResRel(cerrado))), "TestLalSuelta", "TestLalArchivada", 1))
	nRes := lalAgregar(t, dir, "lal", lalLinea(t, lalResRel(cerrado), resOtra))
	altoOtro := []byte(strings.Replace(string(lalLeer(t, dir, lalFindingRel(alto))), `"high"`, `"low"`, 1))
	if string(altoOtro) == string(lalLeer(t, dir, lalFindingRel(alto))) {
		t.Fatalf("fixture: el hallazgo trae \"high\" para cambiarlo")
	}
	nAlto := lalAgregar(t, dir, "lal", lalLinea(t, lalFindingRel(alto), altoOtro))

	_, avisos, fs := lalLista(t, "CA-842", bin, dir)
	todas := strings.Join(avisos, "\n")
	for _, c := range []struct{ rel, ref string }{{lalResRel(cerrado), lalRef("lal", nRes)}, {lalFindingRel(alto), lalRef("lal", nAlto)}} {
		if !lalNombra(todas, "copia distinta de "+c.rel+" en ", c.ref) {
			t.Fatalf("CA-842: avisa `copia distinta de %s en %s`: %v", c.rel, c.ref, avisos)
		}
	}
	if f := fs[cerrado]; lalAbierto(f) || !strings.Contains(fmt.Sprint(f["resolution"]), "TestLalSuelta") ||
		strings.Contains(fmt.Sprint(f["resolution"]), "TestLalArchivada") {
		t.Fatalf("CA-842: cuenta la resolucion suelta: %v", f)
	}
	if f := fs[alto]; !lalAbierto(f) || !lalBloquea(f) {
		t.Fatalf("CA-842: cuenta el hallazgo suelto (high, bloquea): %v", f)
	}
	_, g := lalFO(t, "CA-842", "bytes distintos", bin, dir)
	if g.Status != verdict.StatusFail || !strings.Contains(g.Notes, alto) {
		t.Fatalf("CA-842: el high suelto bloquea aunque la copia archivada diga low: %s %q", g.Status, g.Notes)
	}
}

// CA-842: la misma ruta en dos lineas archivadas con distinto texto y sin
// suelto es un registro danado: un hallazgo asi hace fallar cerrado
// findings_open nombrando el archivo; una resolucion asi deja abierto su
// hallazgo con aviso. Vale dentro de un archivo y entre dos.
func TestCA842_DosArchivadasDistintasSinSueltoSonDanado(t *testing.T) {
	bin := qcHoom(t)
	for _, entreDos := range []bool{false, true} {
		otro := "lal"
		if entreDos {
			otro = "otro"
		}
		dir := vdtRepo(t, lalBlockOn)
		h := lalHallazgo(t, bin, dir, "low", "")
		texto := lalLeer(t, dir, lalFindingRel(h))
		lalMover(t, dir, "lal", lalFindingRel(h))
		distinto := []byte(strings.Replace(string(texto), "hallazgo low", "hallazgo low cambiado", 1))
		if string(distinto) == string(texto) {
			t.Fatalf("fixture: el texto cambia")
		}
		n := lalAgregar(t, dir, otro, lalLinea(t, lalFindingRel(h), distinto))
		g := lalFallaCerrado(t, "CA-842", fmt.Sprintf("hallazgo en dos lineas (entre dos archivos: %v)", entreDos), bin, dir)
		todo := g.Notes + "\n" + g.OutputTail
		if !lalNombra(todo, "", lalRef("lal", 1)) && !lalNombra(todo, "", lalRef(otro, n)) {
			t.Fatalf("CA-842: el registro danado nombra su <archivo>:<linea>: %s", todo)
		}

		dir = vdtRepo(t, lalBlockOn)
		alto := lalHallazgo(t, bin, dir, "high", "")
		lalResolver(t, bin, dir, alto, "TestLalUna lo tumba")
		res := lalLeer(t, dir, lalResRel(alto))
		lalMover(t, dir, "lal", lalResRel(alto))
		lalAgregar(t, dir, otro, lalLinea(t, lalResRel(alto), []byte(strings.Replace(string(res), "TestLalUna", "TestLalOtra", 1))))
		_, avisos, fs := lalLista(t, "CA-842", bin, dir)
		if !lalAbierto(fs[alto]) || len(avisos) == 0 {
			t.Fatalf("CA-842: dos resoluciones archivadas distintas: no se sabe cual vale, el hallazgo sigue abierto con aviso: %v %v", fs[alto], avisos)
		}
		if !strings.Contains(strings.Join(avisos, "\n"), ".hoom/archivo/"+lalAnio+"/") {
			t.Fatalf("CA-842: el aviso nombra el archivo de tarea: %v", avisos)
		}
	}
}

// CA-842 (hostil): la misma ruta dos veces archivada con el mismo texto y sin
// suelto cuenta una vez y sin aviso.
func TestCA842_DosArchivadasIgualesSinSueltoCuentaUnaVez(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	alto := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, alto, "TestLal lo tumba")
	rels := []string{lalFindingRel(alto), lalResRel(alto)}
	lalCopiar(t, dir, "otro", rels...)
	lalMover(t, dir, "lal", rels...)
	_, avisos, fs := lalLista(t, "CA-842", bin, dir)
	if lalAbierto(fs[alto]) || len(avisos) != 0 {
		t.Fatalf("CA-842: dos copias archivadas iguales cuentan una vez, cerrado y sin aviso: %v %v", fs[alto], avisos)
	}
	if _, g := lalFO(t, "CA-842", "dos iguales", bin, dir); g.Status != verdict.StatusPass {
		t.Fatalf("CA-842: findings_open pasa: %s %q %q", g.Status, g.Notes, g.OutputTail)
	}
}

// ---------------------------------------------------------------------------
// CA-843: solo se leen los .hoom/archivo/<AAAA>/<nombre>.jsonl regulares
// ---------------------------------------------------------------------------

// CA-843: el registro de un high abierto en un lugar o con un nombre que no
// es `.hoom/archivo/<AAAA>/<nombre>.jsonl` no cuenta: no sale en la lista y
// findings_open pasa. En el lugar del contrato si cuenta (el control).
func TestCA843_SoloSeLeeLaFormaDelContrato(t *testing.T) {
	bin := qcHoom(t)
	noCuentan := []string{
		".hoom/archivo/x.jsonl",
		".hoom/archivo/26/x.jsonl",
		".hoom/archivo/2026/x.json",
		".hoom/archivo/2026/sub/x.jsonl",
		".hoom/archivo/20266/x.jsonl",
		".hoom/archivo/202a/x.jsonl",
		".hoom/archivo/2026/X.jsonl",
		".hoom/archivo/2026/.x.jsonl",
		".hoom/archivo/2026/-x.jsonl",
		".hoom/archivo/2026/_x.jsonl",
		".hoom/archivo/2026/x y.jsonl",
		".hoom/archivo/2026/ñandu.jsonl",
		".hoom/archivo/2026/x.jsonl.bak",
		".hoom/archivo/2026/x.JSONL",
		".hoom/archivo/2026/.jsonl",
		".hoom/archivo.jsonl",
	}
	cuentan := []string{
		".hoom/archivo/2026/x.jsonl",
		".hoom/archivo/1999/0-a_b.c.jsonl",
	}
	for _, rel := range append(append([]string{}, noCuentan...), cuentan...) {
		cuenta := false
		for _, c := range cuentan {
			cuenta = cuenta || c == rel
		}
		dir := vdtRepo(t, lalBlockOn)
		lalHallazgo(t, bin, dir, "low", "")
		alto := lalHallazgo(t, bin, dir, "high", "")
		texto := lalLeer(t, dir, lalFindingRel(alto))
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(lalFindingRel(alto)))); err != nil {
			t.Fatal(err)
		}
		lalAgregarEn(t, dir, rel, lalLinea(t, lalFindingRel(alto), texto))
		_, avisos, fs := lalLista(t, "CA-843", bin, dir)
		_, g := lalFO(t, "CA-843", rel, bin, dir)
		if cuenta {
			if !lalAbierto(fs[alto]) || g.Status != verdict.StatusFail || !strings.Contains(g.Notes, alto) {
				t.Fatalf("CA-843: un registro en %s cuenta: lista %v, findings_open %s %q", rel, fs[alto], g.Status, g.Notes)
			}
			continue
		}
		if _, ok := fs[alto]; ok {
			t.Fatalf("CA-843: un registro en %s no cuenta, y la lista lo trae: %v", rel, fs[alto])
		}
		if g.Status != verdict.StatusPass || strings.Contains(g.Notes+g.OutputTail, alto) {
			t.Fatalf("CA-843: un registro en %s no se lee: findings_open pasa sin nombrarlo: %s %q %q", rel, g.Status, g.Notes, g.OutputTail)
		}
		if strings.Contains(strings.Join(avisos, "\n"), alto) {
			t.Fatalf("CA-843: lo que no se lee no avisa de su contenido (%s): %v", rel, avisos)
		}
	}
}

// CA-843 (hostil): un archivo con forma de registro danado fuera de la forma
// del contrato tampoco se lee: no hace fallar cerrado findings_open.
func TestCA843_BasuraFueraDeLaFormaNoSeLee(t *testing.T) {
	bin := qcHoom(t)
	for _, rel := range []string{".hoom/archivo/x.jsonl", ".hoom/archivo/2026/x.json", ".hoom/archivo/2026/sub/x.jsonl", ".hoom/archivo/2026/X.jsonl"} {
		dir := vdtRepo(t, lalBlockOn)
		lalHallazgo(t, bin, dir, "low", "")
		lalAgregarEn(t, dir, rel, "{basura\n")
		if _, g := lalFO(t, "CA-843", rel, bin, dir); g.Status != verdict.StatusPass {
			t.Fatalf("CA-843: %s no se lee: findings_open pasa: %s %q %q", rel, g.Status, g.Notes, g.OutputTail)
		}
	}
}

// ---------------------------------------------------------------------------
// CA-844: hoom check da la referencia de LatestComplete sobre la union
// ---------------------------------------------------------------------------

// lalRutaDe es la ruta relativa del veredicto v en .hoom/verdicts.
func lalRutaDe(t *testing.T, dir string, v *verdict.Verdict) string {
	t.Helper()
	for _, n := range lalNombres(t, dir, ".hoom/verdicts") {
		raw, err := os.ReadFile(filepath.Join(dir, ".hoom", "verdicts", n))
		if err != nil {
			continue
		}
		var w verdict.Verdict
		if json.Unmarshal(raw, &w) == nil && w.ID == v.ID {
			return ".hoom/verdicts/" + n
		}
	}
	t.Fatalf("fixture: no encontre el archivo del veredicto %s", v.ID)
	return ""
}

// lalCheck corre checkcmd.Run, hoom check y hoom check --json y exige la
// referencia quiero (con su ok) y el mismo exit en los tres.
func lalCheck(t *testing.T, ca, caso, bin, dir, quiero string, ok bool) (qcSalida, qcSalida) {
	t.Helper()
	res, err := checkcmd.Run(dir, "main")
	if err != nil {
		t.Fatalf("%s (%s): checkcmd.Run: %v", ca, caso, err)
	}
	if res.VerdictID != quiero || res.OK != ok {
		t.Fatalf("%s (%s): la referencia es la de LatestComplete sobre la union %q (ok %v); checkcmd.Run dio %+v", ca, caso, quiero, ok, res)
	}
	texto := qcCorrer(t, bin, dir, qcSinCorrida, "check")
	js := qcCorrer(t, bin, dir, qcSinCorrida, "check", "--json")
	var m struct {
		OK        bool   `json:"ok"`
		VerdictID string `json:"verdict_id"`
	}
	if err := json.Unmarshal([]byte(js.stdout), &m); err != nil {
		t.Fatalf("%s (%s): hoom check --json es JSON: %v\n%s", ca, caso, err, js.todo())
	}
	if m.VerdictID != quiero || m.OK != ok {
		t.Fatalf("%s (%s): hoom check --json trae verdict_id %q y ok %v: %+v\n%s", ca, caso, quiero, ok, m, js.todo())
	}
	if texto.exit != res.ExitCode() || js.exit != res.ExitCode() {
		t.Fatalf("%s (%s): hoom check sale con %d: texto %d, json %d\n%s", ca, caso, res.ExitCode(), texto.exit, js.exit, texto.todo())
	}
	return texto, js
}

// lalCheckIgual exige que la salida de check con lo archivado sea la de todo
// suelto, salvo las rutas archivadas.
func lalCheckIgual(t *testing.T, ca, caso, dir string, antesT, antesJ, despT, despJ qcSalida) {
	t.Helper()
	if !lalMismaSalida(dir, antesT, despT) || !lalMismaSalida(dir, antesJ, despJ) {
		t.Fatalf("%s (%s): hoom check da la misma salida con lo archivado:\n--- suelto ---\n%s\n--- archivado ---\n%s", ca, caso, antesT.todo(), despT.todo())
	}
}

// CA-844: el completo mas nuevo esta archivado: es la referencia (verde),
// con la misma salida que suelto. Tambien con todo archivado.
func TestCA844_ElCompletoMasNuevoArchivado(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	_, pRojo := lckVer(t, dir, lckT0, verdict.StatusFail, false)
	verde, pVerde := lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusPass, false)
	if q := lckOraculo(t, dir); q != verde.ID {
		t.Fatalf("fixture: con todo suelto LatestComplete es el verde: %s", q)
	}
	aT, aJ := lalCheck(t, "CA-844", "todo suelto", bin, dir, verde.ID, true)
	lalMover(t, dir, "lal", ".hoom/verdicts/"+filepath.Base(pVerde))
	dT, dJ := lalCheck(t, "CA-844", "el completo mas nuevo archivado", bin, dir, verde.ID, true)
	lalCheckIgual(t, "CA-844", "el completo mas nuevo archivado", dir, aT, aJ, dT, dJ)
	if !strings.Contains(dT.todo(), "VERDE") {
		t.Fatalf("CA-844: check VERDE por la referencia archivada:\n%s", dT.todo())
	}
	lalMover(t, dir, "lal", ".hoom/verdicts/"+filepath.Base(pRojo))
	tT, tJ := lalCheck(t, "CA-844", "todo archivado", bin, dir, verde.ID, true)
	lalCheckIgual(t, "CA-844", "todo archivado", dir, aT, aJ, tT, tJ)
}

// CA-844: el completo mas nuevo esta suelto y hay parciales archivados mas
// nuevos: la referencia es el suelto. Y si ademas hay un completo archivado
// mas nuevo que el suelto (pero mas viejo que los parciales), la referencia
// es ese archivado (hostil: el recorrido no se queda en lo suelto).
func TestCA844_SueltoConParcialesArchivadosMasNuevos(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	lckVer(t, dir, lckT0.Add(-time.Hour), verdict.StatusFail, false)
	verde, _ := lckVer(t, dir, lckT0, verdict.StatusPass, false)
	_, p1 := lckVer(t, dir, lckT0.Add(2*time.Minute), verdict.StatusFail, true)
	_, p2 := lckVer(t, dir, lckT0.Add(3*time.Minute), verdict.StatusPass, true)
	if q := lckOraculo(t, dir); q != verde.ID {
		t.Fatalf("fixture: LatestComplete es el verde suelto: %s", q)
	}
	aT, aJ := lalCheck(t, "CA-844", "todo suelto", bin, dir, verde.ID, true)
	lalMover(t, dir, "lal", ".hoom/verdicts/"+filepath.Base(p1), ".hoom/verdicts/"+filepath.Base(p2))
	dT, dJ := lalCheck(t, "CA-844", "parciales archivados mas nuevos", bin, dir, verde.ID, true)
	lalCheckIgual(t, "CA-844", "parciales archivados mas nuevos", dir, aT, aJ, dT, dJ)

	rojo, pr := lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusFail, false)
	lalMover(t, dir, "otro", ".hoom/verdicts/"+filepath.Base(pr))
	lalCheck(t, "CA-844", "completo archivado entre el suelto y los parciales", bin, dir, rojo.ID, false)
}

// CA-844: dos completos del mismo segundo, uno suelto y otro archivado:
// decide created_at como en LatestComplete (no el orden de los nombres ni
// donde esta cada uno), en las dos direcciones de color y archivando uno u
// otro.
func TestCA844_DosDelMismoSegundoUnoSueltoYOtroArchivado(t *testing.T) {
	bin := qcHoom(t)
	seg := lckT0.Add(time.Hour)
	for _, c := range []struct {
		antes, despues  string
		archivarDespues bool
	}{
		{verdict.StatusFail, verdict.StatusPass, true},
		{verdict.StatusFail, verdict.StatusPass, false},
		{verdict.StatusPass, verdict.StatusFail, true},
		{verdict.StatusPass, verdict.StatusFail, false},
	} {
		caso := fmt.Sprintf("antes %s, despues %s, archivado el de despues: %v", c.antes, c.despues, c.archivarDespues)
		dir := vdtRepo(t, "")
		lckVer(t, dir, lckT0, verdict.StatusFail, false)
		a, b := lckMismoSegundo(t, dir, seg,
			func(at time.Time) (*verdict.Verdict, string) { return lckVer(t, dir, at, c.antes, false) },
			func(at time.Time, i int) (*verdict.Verdict, string) {
				return lckVerNota(t, dir, at, c.despues, false, fmt.Sprintf("intento %d", i))
			})
		if q := lckOraculo(t, dir); q != b.ID {
			t.Fatalf("fixture (%s): LatestComplete es el de created_at mas nuevo %s: %s", caso, b.ID, q)
		}
		ok := b.Verdict == "green"
		aT, aJ := lalCheck(t, "CA-844", caso+" (todo suelto)", bin, dir, b.ID, ok)
		mover := a
		if c.archivarDespues {
			mover = b
		}
		lalMover(t, dir, "lal", lalRutaDe(t, dir, mover))
		dT, dJ := lalCheck(t, "CA-844", caso, bin, dir, b.ID, ok)
		lalCheckIgual(t, "CA-844", caso, dir, aT, aJ, dT, dJ)
	}
}
