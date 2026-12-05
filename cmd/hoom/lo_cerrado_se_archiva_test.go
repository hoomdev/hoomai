// Tests adversariales del spec .hoom/specs/lo-cerrado-se-archiva.md contra el
// binario real: `hoom archivar` en seco (CA-862), el sellado exacto de una
// tarjeta en Hecho con su prueba de equivalencia (CA-863), lo sin commitear
// o cambiado (CA-864), sellar de nuevo y en otro anio (CA-865), las negativas
// de la prueba (CA-866), las tareas que se pueden nombrar (CA-867), la
// negativa dentro de un espacio de trabajo (CA-868), el sellado al cerrar con
// `hoom task done` (CA-869), guardar lo sellado (CA-870) y la huella con una
// aprobacion solo archivada cuando `git hash-object --path` falla (CA-871).
//
// Escritos desde el spec, sin leer la implementacion. El formato del archivo
// de tarea es el de la 1a: una linea por registro,
//
//	{"ruta":".hoom/findings/<id>.json","sha256":"<64 hex>","texto":"<bytes>"}
//
// en .hoom/archivo/<AAAA>/<slug>.jsonl, con <AAAA> el anio UTC del sellado.
//
// Usa los ayudantes de quien_cierra_test.go (qcHoom, qcCorrer, qcGit),
// verbos_de_la_tarjeta_test.go (vdtRepo) y lo_archivado_se_lee_lectura_test.go
// (lalHallazgo, lalResolver, lalSubir, lalSpec, lalFoto, lalNombres,
// lalNormal, lalMover, lalLinea, lalAgregarEn). Compila el binario: se omite
// con -short. Todo identificador de este archivo lleva el prefijo lcs.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/checkcmd"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// lcsT0 es el instante de los veredictos y reviews de estos tests.
var lcsT0 = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

// lcsAnio es el anio UTC del sellado (el de hoy).
func lcsAnio() string { return time.Now().UTC().Format("2006") }

// lcsAnioAnterior es el anio UTC anterior al de hoy.
func lcsAnioAnterior() string { return strconv.Itoa(time.Now().UTC().Year() - 1) }

// lcsArchivoEn es la ruta del archivo de tarea de slug en el anio dado.
func lcsArchivoEn(anio, slug string) string { return ".hoom/archivo/" + anio + "/" + slug + ".jsonl" }

// lcsArchivo es la ruta del archivo de tarea de slug en el anio de hoy.
func lcsArchivo(slug string) string { return lcsArchivoEn(lcsAnio(), slug) }

func lcsGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		msg := ""
		if ee, ok := err.(*exec.ExitError); ok {
			msg = string(ee.Stderr)
		}
		t.Fatalf("git %v: %v\n%s", args, err, msg)
	}
	return out
}

func lcsGitS(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(string(lcsGit(t, dir, args...)))
}

// lcsEnHead son los bytes de rel en HEAD.
func lcsEnHead(t *testing.T, dir, rel string) []byte {
	t.Helper()
	return lcsGit(t, dir, "show", "HEAD:"+rel)
}

func lcsCommit(t *testing.T, dir, msg string) {
	t.Helper()
	qcGit(t, dir, "add", "-A")
	qcGit(t, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

func lcsStatus(t *testing.T, dir string) string {
	t.Helper()
	return string(lcsGit(t, dir, "status", "--porcelain", "--untracked-files=all"))
}

func lcsEscribir(t *testing.T, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lcsBorrar(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// lcsItemYAML es un item valido; con hecho, en Hecho (hecho_en y
// commit_final).
func lcsItemYAML(titulo string, hecho bool) string {
	s := "titulo: " + titulo + "\ntipo: feature\nprioridad: media\npedido: |\n  que lo cerrado se archive\n" +
		"creado_por: \"hoom test <test@hoom.dev>\"\ncreado_en: 2026-09-22T15:04:05Z\npresupuesto_usd: 5\n"
	if hecho {
		s += "hecho_en: 2026-11-30T10:00:00Z\ncommit_final: 3f2a1b4c5d6e7f8091a2b3c4d5e6f708192a3b4c\n"
	}
	return s
}

func lcsItem(t *testing.T, dir, slug, titulo string, hecho bool) {
	t.Helper()
	lcsEscribir(t, dir, ".hoom/items/"+slug+".yaml", lcsItemYAML(titulo, hecho))
}

// lcsFoto es el contenido de todo lo que el sellado podria tocar: las cuatro
// carpetas, .hoom/archivo y los items.
func lcsFoto(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, c := range []string{".hoom/findings", ".hoom/verdicts", ".hoom/reviews", ".hoom/approvals", ".hoom/archivo", ".hoom/items"} {
		for k, v := range lalFoto(t, dir, c) {
			out[k] = v
		}
	}
	return out
}

// lcsDiffFoto describe la primera diferencia entre dos fotos ("" si son
// iguales).
func lcsDiffFoto(a, b map[string]string) string {
	var ks []string
	for k := range a {
		ks = append(ks, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	for _, k := range ks {
		va, oka := a[k]
		vb, okb := b[k]
		switch {
		case !oka:
			return "aparecio " + k
		case !okb:
			return "desaparecio " + k
		case va != vb:
			return "cambio " + k
		}
	}
	return ""
}

// lcsCerrado registra un hallazgo de task con el binario y lo refuta.
func lcsCerrado(t *testing.T, bin, dir, sev, task string) string {
	t.Helper()
	id := lalHallazgo(t, bin, dir, sev, task)
	lalResolver(t, bin, dir, id, "TestLcs demuestra que no pasa")
	return id
}

// lcsVeredicto escribe un veredicto completo verde con la huella actual; con
// rama no vacia, su git.branch es esa. Devuelve su ruta y su id.
func lcsVeredicto(t *testing.T, dir, spec, rama string, at time.Time) (string, string) {
	t.Helper()
	info := gitx.Snapshot(dir, "main")
	if rama != "" {
		info.Branch = rama
	}
	v := &verdict.Verdict{Project: "demo", CreatedAt: at, Spec: spec, Git: info,
		Gates: []verdict.GateResult{{Name: "test", Required: true, Status: verdict.StatusPass}}}
	v.Finalize()
	p, err := verdict.Write(dir, v)
	if err != nil {
		t.Fatal(err)
	}
	return ".hoom/verdicts/" + filepath.Base(p), v.ID
}

// lcsReview escribe un registro de review de task y devuelve su ruta.
func lcsReview(t *testing.T, dir, id, task, spec, vid string, at time.Time) string {
	t.Helper()
	antes := map[string]bool{}
	for _, n := range lalNombres(t, dir, ".hoom/reviews") {
		antes[n] = true
	}
	if _, err := reviewcmd.WriteRecord(dir, reviewcmd.Record{ID: id, CreatedAt: at, Task: task, Spec: spec,
		Fingerprint: "h", VerdictID: vid, Verdict: "green", Lenses: []string{"risk"}, Provider: "codex", Writer: "claude",
		Cross: reviewcmd.CrossYes, Findings: []string{}, Usage: []reviewcmd.LensUsage{},
		Runs: []reviewcmd.LensRun{{Lens: "risk", Run: id}}, Cobertura: reviewcmd.CoberturaCompleta, Base: "main"}); err != nil {
		t.Fatal(err)
	}
	var nuevo string
	for _, n := range lalNombres(t, dir, ".hoom/reviews") {
		if !antes[n] {
			nuevo = ".hoom/reviews/" + n
		}
	}
	if nuevo == "" {
		t.Fatalf("fixture: la review %s se escribio en .hoom/reviews", id)
	}
	return nuevo
}

// lcsAprobar aprueba spec con el binario y devuelve la ruta de la
// aprobacion nueva.
func lcsAprobar(t *testing.T, bin, dir, spec string) string {
	t.Helper()
	antes := map[string]bool{}
	for _, n := range lalNombres(t, dir, ".hoom/approvals") {
		antes[n] = true
	}
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", spec); r.exit != 0 {
		t.Fatalf("fixture: hoom spec approve %s salio %d\n%s", spec, r.exit, r.todo())
	}
	var nueva string
	for _, n := range lalNombres(t, dir, ".hoom/approvals") {
		if !antes[n] {
			nueva = ".hoom/approvals/" + n
		}
	}
	if nueva == "" {
		t.Fatalf("fixture: spec approve escribe una aprobacion")
	}
	return nueva
}

// lcsLinea es una linea de un archivo de tarea.
type lcsLinea struct {
	Ruta, Sha256, Texto string
}

// lcsLineas lee el archivo de tarea rel y exige el formato de la 1a en cada
// linea: termina en \n, es un objeto con exactamente ruta, sha256 y texto, y
// el sha256 es el del texto.
func lcsLineas(t *testing.T, ca, dir, rel string) []lcsLinea {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("%s: el archivo de tarea %s existe: %v", ca, rel, err)
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		t.Fatalf("%s: cada linea de %s termina en \\n:\n%s", ca, rel, raw)
	}
	var out []lcsLinea
	for i, l := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if l == "" && len(raw) == 0 {
			break
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%s: la linea %d de %s es un objeto JSON: %v\n%s", ca, i+1, rel, err, l)
		}
		if len(m) != 3 || m["ruta"] == nil || m["sha256"] == nil || m["texto"] == nil {
			t.Fatalf("%s: la linea %d de %s tiene exactamente ruta, sha256 y texto: %s", ca, i+1, rel, l)
		}
		var x lcsLinea
		if json.Unmarshal(m["ruta"], &x.Ruta) != nil || json.Unmarshal(m["sha256"], &x.Sha256) != nil || json.Unmarshal(m["texto"], &x.Texto) != nil {
			t.Fatalf("%s: ruta, sha256 y texto de la linea %d de %s son textos: %s", ca, i+1, rel, l)
		}
		s := sha256.Sum256([]byte(x.Texto))
		if x.Sha256 != hex.EncodeToString(s[:]) {
			t.Fatalf("%s: el sha256 de la linea %d de %s es el de su texto (hex minuscula): %s", ca, i+1, rel, x.Sha256)
		}
		out = append(out, x)
	}
	return out
}

// lcsSellado exige que el archivo de tarea rel tenga exactamente los
// registros quiero (sin repetir), cada uno con los bytes de HEAD, y que sus
// sueltos ya no esten.
func lcsSellado(t *testing.T, ca, dir, rel string, quiero []string) []lcsLinea {
	t.Helper()
	ls := lcsLineas(t, ca, dir, rel)
	got := map[string]string{}
	for _, l := range ls {
		if _, dup := got[l.Ruta]; dup {
			t.Fatalf("%s: %s trae %s una sola vez", ca, rel, l.Ruta)
		}
		got[l.Ruta] = l.Texto
	}
	var a, b []string
	for k := range got {
		a = append(a, k)
	}
	b = append(b, quiero...)
	sort.Strings(a)
	sort.Strings(b)
	if strings.Join(a, "\n") != strings.Join(b, "\n") {
		t.Fatalf("%s: %s tiene exactamente los registros del contrato:\nquiero:\n  %s\ntiene:\n  %s", ca, rel, strings.Join(b, "\n  "), strings.Join(a, "\n  "))
	}
	for _, r := range quiero {
		if got[r] != string(lcsEnHead(t, dir, r)) {
			t.Fatalf("%s: el texto de %s en %s son sus bytes de HEAD", ca, r, rel)
		}
		if lalExiste(dir, r) {
			t.Fatalf("%s: el suelto %s ya no esta despues de sellarlo", ca, r)
		}
	}
	return ls
}

// lcsSiguenSueltos exige que cada rel siga suelto con los bytes de HEAD.
func lcsSiguenSueltos(t *testing.T, ca, dir string, rels []string) {
	t.Helper()
	for _, r := range rels {
		if !lalExiste(dir, r) {
			t.Fatalf("%s: %s queda suelto", ca, r)
		}
		if string(lalLeer(t, dir, r)) != string(lcsEnHead(t, dir, r)) {
			t.Fatalf("%s: %s queda suelto con sus bytes", ca, r)
		}
	}
}

// lcsNoArchivo exige que no haya ningun archivo de tarea de slug, en ningun
// anio.
func lcsNoArchivo(t *testing.T, ca, dir, slug string) {
	t.Helper()
	for p := range lalFoto(t, dir, ".hoom/archivo") {
		if filepath.Base(p) == slug+".jsonl" {
			t.Fatalf("%s: %s no se sella: no hay archivo de tarea %s", ca, slug, p)
		}
	}
}

// lcsNombra dice si el texto nombra la ruta rel (por su nombre de archivo).
func lcsNombra(texto, rel string) bool {
	return strings.Contains(texto, strings.TrimSuffix(filepath.Base(rel), ".json"))
}

func lcsArchivar(t *testing.T, bin, dir string, args ...string) qcSalida {
	t.Helper()
	return qcCorrer(t, bin, dir, qcSinCorrida, append([]string{"archivar"}, args...)...)
}

func lcsFindingRel(id string) string { return ".hoom/findings/" + id + ".json" }
func lcsResRel(id string) string     { return ".hoom/findings/" + id + ".res.json" }
func lcsRaiseRel(id string) string   { return ".hoom/findings/" + id + ".raise.json" }

// lcsProy es el proyecto de los criterios de hoom archivar.
type lcsProy struct {
	dir    string
	spec   string
	ap     string              // la aprobacion (suelta) de precios
	sella  map[string][]string // tarea -> los registros que se le sellan
	quedan []string            // los que quedan sueltos siempre
	c2     string              // hallazgo high cerrado de precios
	c2Res  string
	rv     string // review de precios
}

// lcsProyecto arma, todo commiteado:
//   - tarjetas en Hecho: precios (con registros de todo tipo), alfa (con un
//     hallazgo cerrado) y vacia (sin registros); enprogreso, sin hecho_en y
//     con un hallazgo cerrado;
//   - de precios: un low subido y cerrado (hallazgo, subida y resolucion), un
//     high cerrado con la resolucion escrita desde otra tarea, un medium
//     abierto, un low abierto y subido, un high con una resolucion invalida
//     (queda abierto), su aprobacion, un veredicto con su spec, uno sin spec
//     en la rama hoom/precios, uno en hoom/precios con el spec de otra, uno
//     sin spec en main, una review de precios y otra de otra;
//   - tareas sin tarjeta: otra (un hallazgo cerrado, la review y el
//     veredicto de su spec) y huerfana (un hallazgo cerrado); y un hallazgo
//     cerrado sin tarea.
func lcsProyecto(t *testing.T, bin string) *lcsProy {
	t.Helper()
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "precios", "Precios", true)
	lcsItem(t, dir, "alfa", "Alfa", true)
	lcsItem(t, dir, "vacia", "Vacia", true)
	lcsItem(t, dir, "enprogreso", "En progreso", false)
	spec := lalSpec(t, dir, "precios")
	otraSpec := lalSpec(t, dir, "otra")
	lcsCommit(t, dir, "tarjetas y specs")
	ap := lcsAprobar(t, bin, dir, spec)

	p := &lcsProy{dir: dir, spec: spec, ap: ap, sella: map[string][]string{}}

	c1 := lalHallazgo(t, bin, dir, "low", "precios")
	lalSubir(t, bin, dir, c1)
	lalResolver(t, bin, dir, c1, "TestLcsC1 lo tumba")
	c2 := lalHallazgo(t, bin, dir, "high", "precios")
	if r := qcCorrer(t, bin, dir, map[string]string{"HOOM_TASK": "otra"}, "finding", "resolve", c2, "--as", "refutado",
		"--evidence", "TestLcsC2 lo tumba, desde otra tarea"); r.exit != 0 {
		t.Fatalf("fixture: resolve %s salio %d\n%s", c2, r.exit, r.todo())
	}
	a1 := lalHallazgo(t, bin, dir, "medium", "precios")
	a2 := lalHallazgo(t, bin, dir, "low", "precios")
	lalSubir(t, bin, dir, a2)
	inv := lalHallazgo(t, bin, dir, "high", "precios")
	lcsEscribir(t, dir, lcsResRel(inv), "{\"status\":\"inventado\"}\n")

	v1, v1id := lcsVeredicto(t, dir, spec, "", lcsT0)
	v2, _ := lcsVeredicto(t, dir, "", "hoom/precios", lcsT0.Add(time.Minute))
	v3, v3id := lcsVeredicto(t, dir, otraSpec, "hoom/precios", lcsT0.Add(2*time.Minute))
	v4, _ := lcsVeredicto(t, dir, "", "", lcsT0.Add(3*time.Minute))
	rv := lcsReview(t, dir, "20261121T101500_a00001", "precios", spec, v1id, lcsT0.Add(15*time.Minute))
	rvOtra := lcsReview(t, dir, "20261121T102500_a00002", "otra", otraSpec, v3id, lcsT0.Add(25*time.Minute))

	o1 := lcsCerrado(t, bin, dir, "high", "otra")
	s1 := lcsCerrado(t, bin, dir, "high", "")
	al := lcsCerrado(t, bin, dir, "low", "alfa")
	hu := lcsCerrado(t, bin, dir, "low", "huerfana")
	en := lcsCerrado(t, bin, dir, "low", "enprogreso")
	lcsCommit(t, dir, "la evidencia")

	p.sella["precios"] = []string{lcsFindingRel(c1), lcsRaiseRel(c1), lcsResRel(c1), lcsFindingRel(c2), lcsResRel(c2), rv, v1, v2}
	p.sella["alfa"] = []string{lcsFindingRel(al), lcsResRel(al)}
	p.sella["huerfana"] = []string{lcsFindingRel(hu), lcsResRel(hu)}
	p.sella["otra"] = []string{lcsFindingRel(o1), lcsResRel(o1), rvOtra, v3}
	p.sella["enprogreso"] = []string{lcsFindingRel(en), lcsResRel(en)}
	p.quedan = []string{ap, lcsFindingRel(a1), lcsFindingRel(a2), lcsRaiseRel(a2), lcsFindingRel(inv), lcsResRel(inv),
		lcsFindingRel(s1), lcsResRel(s1), v4}
	p.c2, p.c2Res, p.rv = c2, lcsResRel(c2), rv
	for _, rels := range p.sella {
		lcsSiguenSueltos(t, "fixture", dir, rels)
	}
	lcsSiguenSueltos(t, "fixture", dir, p.quedan)
	if st := lcsStatus(t, dir); st != "" {
		t.Fatalf("fixture: todo commiteado: %q", st)
	}
	return p
}

// lcsTodoMenos son todos los registros del proyecto que no son de las tareas
// dadas.
func (p *lcsProy) todoMenos(tareas ...string) []string {
	fuera := map[string]bool{}
	for _, x := range tareas {
		fuera[x] = true
	}
	out := append([]string{}, p.quedan...)
	for k, rels := range p.sella {
		if !fuera[k] {
			out = append(out, rels...)
		}
	}
	return out
}

func lcsLineasDe(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// CA-862: hoom archivar en seco
// ---------------------------------------------------------------------------

// CA-862: sin --si, hoom archivar lista una linea por tarjeta en Hecho con
// registros para sellar (`<slug>: <n> registros -> <archivo>`), el total de
// sueltos que dejarian de existir y, aparte, las tareas sin tarjeta. No
// lista una tarjeta en Hecho sin registros, una que no esta en Hecho ni la
// evidencia sin tarea. No escribe nada: el arbol y git status quedan
// identicos.
func TestCA862_EnSecoListaYNoEscribe(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	foto, st := lcsFoto(t, dir), lcsStatus(t, dir)

	r := lcsArchivar(t, bin, dir)
	if r.exit != 0 {
		t.Fatalf("CA-862: hoom archivar en seco sale 0: %d\n%s", r.exit, r.todo())
	}
	lineas := lcsLineasDe(r.stdout)
	tiene := func(l string) bool {
		for _, x := range lineas {
			if x == l {
				return true
			}
		}
		return false
	}
	for _, slug := range []string{"precios", "alfa"} {
		want := fmt.Sprintf("%s: %d registros -> %s", slug, len(p.sella[slug]), lcsArchivo(slug))
		if !tiene(want) {
			t.Fatalf("CA-862: hoom archivar lista %q:\n%s", want, r.todo())
		}
	}
	for _, slug := range []string{"huerfana", "otra"} {
		want := fmt.Sprintf("sin tarjeta: %s (%d registros): se sella nombrandola", slug, len(p.sella[slug]))
		if !tiene(want) {
			t.Fatalf("CA-862: hoom archivar lista aparte la tarea sin tarjeta %q:\n%s", want, r.todo())
		}
	}
	for _, l := range lineas {
		for _, no := range []string{"vacia", "enprogreso"} {
			if strings.HasPrefix(l, no+":") || strings.HasPrefix(l, "sin tarjeta: "+no+" ") {
				t.Fatalf("CA-862: %s no se lista (en Hecho sin registros, o no en Hecho): %q\n%s", no, l, r.todo())
			}
		}
	}
	total := len(p.sella["precios"]) + len(p.sella["alfa"])
	totalRe := regexp.MustCompile(`(^|\D)` + strconv.Itoa(total) + `(\D|$)`)
	vio := false
	for _, l := range lineas {
		if strings.HasPrefix(l, "precios:") || strings.HasPrefix(l, "alfa:") || strings.HasPrefix(l, "sin tarjeta:") {
			continue
		}
		if totalRe.MatchString(l) {
			vio = true
		}
	}
	if !vio {
		t.Fatalf("CA-862: hoom archivar da el total de sueltos que dejarian de existir (%d) en su propia linea:\n%s", total, r.todo())
	}
	if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" {
		t.Fatalf("CA-862: en seco no escribe nada: %s", d)
	}
	if got := lcsStatus(t, dir); got != st {
		t.Fatalf("CA-862: git status queda identico:\nantes %q\ndespues %q", st, got)
	}

	j := lcsArchivar(t, bin, dir, "--json")
	if j.exit != 0 || !json.Valid([]byte(j.stdout)) {
		t.Fatalf("CA-862: hoom archivar --json en seco sale 0 con JSON: %d\n%s", j.exit, j.todo())
	}
	for _, slug := range []string{"precios", "alfa", "huerfana", "otra"} {
		if !strings.Contains(j.stdout, `"`+slug+`"`) {
			t.Fatalf("CA-862: hoom archivar --json trae %s:\n%s", slug, j.stdout)
		}
	}
	if strings.Contains(j.stdout, `"vacia"`) {
		t.Fatalf("CA-862: hoom archivar --json no trae la tarjeta en Hecho sin registros:\n%s", j.stdout)
	}
	if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" {
		t.Fatalf("CA-862: con --json tampoco escribe nada: %s", d)
	}
	if got := lcsStatus(t, dir); got != st {
		t.Fatalf("CA-862: con --json git status queda identico:\nantes %q\ndespues %q", st, got)
	}

	// en seco con un slug tampoco escribe
	s := lcsArchivar(t, bin, dir, "precios")
	if s.exit != 0 {
		t.Fatalf("CA-862: hoom archivar precios en seco sale 0: %d\n%s", s.exit, s.todo())
	}
	if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" || lcsStatus(t, dir) != st {
		t.Fatalf("CA-862: sin --si, aun nombrando una tarea, no escribe nada: %s", d)
	}
}

// CA-862: sin nada para sellar, hoom archivar dice `nada que sellar` y sale
// con 0, en seco y con --si, sin escribir.
func TestCA862_SinNadaQueSellar(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "vacia", "Vacia", true)
	abierto := lalHallazgo(t, bin, dir, "high", "vacia")
	lcsCerrado(t, bin, dir, "low", "")
	lcsCommit(t, dir, "sin nada para sellar")
	foto, st := lcsFoto(t, dir), lcsStatus(t, dir)
	for _, args := range [][]string{nil, {"--si"}} {
		r := lcsArchivar(t, bin, dir, args...)
		if r.exit != 0 || !strings.Contains(r.stdout, "nada que sellar") {
			t.Fatalf("CA-862: hoom archivar %v sin nada para sellar dice `nada que sellar` y sale 0: %d\n%s", args, r.exit, r.todo())
		}
	}
	if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" || lcsStatus(t, dir) != st {
		t.Fatalf("CA-862: sin nada para sellar no escribe nada: %s", d)
	}
	lcsSiguenSueltos(t, "CA-862", dir, []string{lcsFindingRel(abierto)})
}

// ---------------------------------------------------------------------------
// CA-863: el sellado exacto
// ---------------------------------------------------------------------------

// lcsComandos son las lecturas que el sellado no cambia.
var lcsComandos = [][]string{
	{"finding", "list", "--json"},
	{"check", "--json"},
	{"costo", "--json"},
	{"board", "--json"},
	{"item", "show", "precios", "--json"},
}

func lcsCorrerTodos(t *testing.T, bin, dir string) []qcSalida {
	t.Helper()
	out := make([]qcSalida, len(lcsComandos))
	for i, a := range lcsComandos {
		out[i] = qcCorrer(t, bin, dir, qcSinCorrida, a...)
	}
	return out
}

// lcsMismas exige que cada lectura de solo de el mismo exit, stdout y stderr,
// salvo las rutas de lo archivado.
func lcsMismas(t *testing.T, ca, caso, dir string, antes, despues []qcSalida, solo map[int]bool) {
	t.Helper()
	for i := range lcsComandos {
		if solo != nil && !solo[i] {
			continue
		}
		if !lalMismaSalida(dir, antes[i], despues[i]) {
			t.Fatalf("%s (%s): hoom %s da lo mismo que antes, salvo las rutas de lo archivado:\n--- antes (%d) ---\n%s\n--- despues (%d) ---\n%s",
				ca, caso, strings.Join(lcsComandos[i], " "), antes[i].exit, antes[i].todo(), despues[i].exit, despues[i].todo())
		}
	}
}

// CA-863: hoom archivar precios --si deja en su archivo de tarea
// exactamente los registros del contrato (hallazgos cerrados con su
// resolucion y su subida, aunque la resolucion la escribiera otra tarea; sus
// reviews; el veredicto de su spec y el de su rama sin spec), con los bytes
// de HEAD; esos sueltos ya no estan y lo demas queda igual: aprobaciones,
// abiertos con su subida, la resolucion invalida con su hallazgo, el
// veredicto de la rama con el spec de otra tarea, lo de otras tareas y lo
// sin tarea. Las lecturas dan lo mismo que antes. Lo sellado queda sin
// commitear.
func TestCA863_SellaExactamenteLoDelContrato(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	head := lcsGitS(t, dir, "rev-parse", "HEAD")
	antes := lcsCorrerTodos(t, bin, dir)
	fotoAntes := lcsFoto(t, dir)

	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 0 {
		t.Fatalf("CA-863: hoom archivar precios --si sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsSellado(t, "CA-863", dir, lcsArchivo("precios"), p.sella["precios"])
	lcsSiguenSueltos(t, "CA-863", dir, p.todoMenos("precios"))
	for _, otra := range []string{"alfa", "huerfana", "otra", "enprogreso"} {
		lcsNoArchivo(t, "CA-863", dir, otra)
	}
	// lo demas queda igual: la unica diferencia son los sueltos sellados y el
	// archivo de tarea nuevo
	fotoDesp := lcsFoto(t, dir)
	sellados := map[string]bool{}
	for _, rel := range p.sella["precios"] {
		sellados[filepath.Join(dir, filepath.FromSlash(rel))] = true
	}
	nuevo := filepath.Join(dir, filepath.FromSlash(lcsArchivo("precios")))
	for k, v := range fotoAntes {
		if sellados[k] {
			continue
		}
		if fotoDesp[k] != v {
			t.Fatalf("CA-863: lo que no se sella queda igual: %s", k)
		}
	}
	for k := range fotoDesp {
		if _, ok := fotoAntes[k]; !ok && k != nuevo {
			t.Fatalf("CA-863: el sellado solo agrega el archivo de tarea: aparecio %s", k)
		}
	}
	if got := lcsGitS(t, dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("CA-863: lo sellado queda sin commitear: HEAD paso de %s a %s", head, got)
	}

	// las lecturas sin el sellado commiteado: finding list, check y costo
	lcsMismas(t, "CA-863", "sin commitear", dir, antes, lcsCorrerTodos(t, bin, dir), map[int]bool{0: true, 1: true, 2: true})
	// el tablero y el detalle, con el sellado commiteado (sin commitear, la
	// tarjeta tiene algo sin guardar: el traslado)
	lcsCommit(t, dir, "sella precios")
	lcsMismas(t, "CA-863", "commiteado", dir, antes, lcsCorrerTodos(t, bin, dir), map[int]bool{0: true, 2: true, 3: true, 4: true})
}

// CA-863 (hostil): sellar una tarjeta no toca las demas en Hecho aunque
// tengan registros: sin --si en la misma corrida, alfa sigue suelta, y
// sellar despues alfa le da su propio archivo.
func TestCA863_SellarUnaNoTocaLasOtras(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	if r := lcsArchivar(t, bin, dir, "precios", "--si"); r.exit != 0 {
		t.Fatalf("CA-863: hoom archivar precios --si sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsSiguenSueltos(t, "CA-863", dir, p.sella["alfa"])
	if r := lcsArchivar(t, bin, dir, "alfa", "--si"); r.exit != 0 {
		t.Fatalf("CA-863: hoom archivar alfa --si sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsSellado(t, "CA-863", dir, lcsArchivo("alfa"), p.sella["alfa"])
	lcsSellado(t, "CA-863", dir, lcsArchivo("precios"), p.sella["precios"])
}

// ---------------------------------------------------------------------------
// CA-864: sin commitear o cambiado no se sella
// ---------------------------------------------------------------------------

// CA-864: un hallazgo cerrado de la tarea sin commitear (uno con el hallazgo
// en el indice, la resolucion sin agregar) y la review commiteada pero
// cambiada en el arbol no se sellan y se nombran; el resto de la tarea si.
func TestCA864_SinCommitearOCambiadoNoSeSella(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	n1 := lcsCerrado(t, bin, dir, "high", "precios")
	n2 := lcsCerrado(t, bin, dir, "low", "precios")
	qcGit(t, dir, "add", lcsFindingRel(n2))
	cambiada := string(lalLeer(t, dir, p.rv)) + " "
	lcsEscribir(t, dir, p.rv, cambiada)
	noSella := []string{lcsFindingRel(n1), lcsResRel(n1), lcsFindingRel(n2), lcsResRel(n2), p.rv}
	bytesAntes := map[string]string{}
	for _, rel := range noSella {
		bytesAntes[rel] = string(lalLeer(t, dir, rel))
	}

	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 0 {
		t.Fatalf("CA-864: el resto de la tarea se sella (sale 0): %d\n%s", r.exit, r.todo())
	}
	for _, rel := range noSella {
		if !lcsNombra(r.todo(), rel) {
			t.Fatalf("CA-864: el registro sin commitear o cambiado %s se nombra:\n%s", rel, r.todo())
		}
		if !lalExiste(dir, rel) || string(lalLeer(t, dir, rel)) != bytesAntes[rel] {
			t.Fatalf("CA-864: %s no se sella: sigue suelto con sus bytes del arbol", rel)
		}
	}
	var quiero []string
	for _, rel := range p.sella["precios"] {
		if rel != p.rv {
			quiero = append(quiero, rel)
		}
	}
	ls := lcsSellado(t, "CA-864", dir, lcsArchivo("precios"), quiero)
	for _, l := range ls {
		for _, rel := range noSella {
			if l.Ruta == rel {
				t.Fatalf("CA-864: %s no esta en el archivo de tarea", rel)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// CA-865: sellar de nuevo
// ---------------------------------------------------------------------------

// CA-865: con la tarea ya sellada en un archivo de otro anio, un hallazgo
// cerrado despues agrega sus dos lineas AL FINAL de ese archivo, sin cambiar
// las anteriores, y no crea otro en el anio de hoy. En seco, la linea de la
// tarjeta apunta a ese archivo. Sin nada nuevo: `nada que sellar` y nada
// cambia.
func TestCA865_SellarDeNuevoAgregaAlFinalDelArchivoQueYaTiene(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	if r := lcsArchivar(t, bin, dir, "precios", "--si"); r.exit != 0 {
		t.Fatalf("CA-865: el primer sellado sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsCommit(t, dir, "sella precios")
	viejo := lcsArchivoEn(lcsAnioAnterior(), "precios")
	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "archivo", lcsAnioAnterior()), 0o755); err != nil {
		t.Fatal(err)
	}
	qcGit(t, dir, "mv", lcsArchivo("precios"), viejo)
	lcsCommit(t, dir, "el archivo de precios es del anio pasado")
	previo := lalLeer(t, dir, viejo)

	n := lcsCerrado(t, bin, dir, "high", "precios")
	lcsCommit(t, dir, "un hallazgo cerrado despues del sellado")
	nuevos := []string{lcsFindingRel(n), lcsResRel(n)}

	seco := lcsArchivar(t, bin, dir)
	want := fmt.Sprintf("precios: 2 registros -> %s", viejo)
	if !strings.Contains(seco.stdout, want) {
		t.Fatalf("CA-865: en seco, la tarjeta ya sellada apunta a su archivo de otro anio %q:\n%s", want, seco.todo())
	}

	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 0 {
		t.Fatalf("CA-865: sellar de nuevo sale 0: %d\n%s", r.exit, r.todo())
	}
	if lalExiste(dir, lcsArchivo("precios")) {
		t.Fatalf("CA-865: una tarea sigue en el archivo del anio en que se sello primero: no se crea %s", lcsArchivo("precios"))
	}
	ahora := lalLeer(t, dir, viejo)
	if !strings.HasPrefix(string(ahora), string(previo)) {
		t.Fatalf("CA-865: las lineas que tiene el archivo de tarea no se tocan:\nantes:\n%s\ndespues:\n%s", previo, ahora)
	}
	ls := lcsLineas(t, "CA-865", dir, viejo)
	todas := append(append([]string{}, p.sella["precios"]...), nuevos...)
	if len(ls) != len(todas) {
		t.Fatalf("CA-865: el archivo de tarea agrega exactamente dos lineas: %d -> %d", len(p.sella["precios"]), len(ls))
	}
	cola := map[string]bool{ls[len(ls)-2].Ruta: true, ls[len(ls)-1].Ruta: true}
	for _, rel := range nuevos {
		if !cola[rel] {
			t.Fatalf("CA-865: las dos lineas nuevas van al final: %v", cola)
		}
		if lalExiste(dir, rel) {
			t.Fatalf("CA-865: el suelto %s ya no esta", rel)
		}
	}
	for _, l := range ls[len(ls)-2:] {
		if l.Texto != string(lcsEnHead(t, dir, l.Ruta)) {
			t.Fatalf("CA-865: %s con los bytes de HEAD", l.Ruta)
		}
	}

	lcsCommit(t, dir, "sella lo nuevo")
	foto, st := lcsFoto(t, dir), lcsStatus(t, dir)
	otra := lcsArchivar(t, bin, dir, "precios", "--si")
	if otra.exit != 0 || !strings.Contains(otra.stdout, "nada que sellar") {
		t.Fatalf("CA-865: sin nada nuevo, `nada que sellar` y sale 0: %d\n%s", otra.exit, otra.todo())
	}
	if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" || lcsStatus(t, dir) != st {
		t.Fatalf("CA-865: sin nada nuevo no cambia nada: %s", d)
	}
}

// CA-865 (hostil): un registro ya archivado con los mismos bytes no se
// repite: si el suelto vuelve (mismos bytes), sellar de nuevo solo borra el
// suelto y el archivo de tarea queda byte a byte igual.
func TestCA865_YaArchivadoConLosMismosBytesNoSeRepite(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	if r := lcsArchivar(t, bin, dir, "precios", "--si"); r.exit != 0 {
		t.Fatalf("CA-865: el primer sellado sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsCommit(t, dir, "sella precios")
	arch := lalLeer(t, dir, lcsArchivo("precios"))
	var texto string
	for _, l := range lcsLineas(t, "CA-865", dir, lcsArchivo("precios")) {
		if l.Ruta == p.c2Res {
			texto = l.Texto
		}
	}
	lcsEscribir(t, dir, p.c2Res, texto)
	lcsCommit(t, dir, "vuelve el suelto, con los mismos bytes")
	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 0 {
		t.Fatalf("CA-865: sellar con un suelto ya archivado igual sale 0: %d\n%s", r.exit, r.todo())
	}
	if lalExiste(dir, p.c2Res) {
		t.Fatalf("CA-865: el suelto ya archivado con los mismos bytes se borra")
	}
	if got := lalLeer(t, dir, lcsArchivo("precios")); string(got) != string(arch) {
		t.Fatalf("CA-865: el registro ya archivado no se repite: el archivo de tarea queda igual:\nantes:\n%s\ndespues:\n%s", arch, got)
	}
}

// ---------------------------------------------------------------------------
// CA-866: la prueba se niega
// ---------------------------------------------------------------------------

// CA-866: con una copia distinta de un registro de precios ya archivada en
// otro archivo de tarea, `hoom archivar alfa precios --si` sella alfa (que
// va antes), no sella precios, sale con 1 y nombra el motivo; precios queda
// como estaba.
func TestCA866_CopiaDistintaEnOtroArchivoNoSella(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	distinta := strings.Replace(string(lalLeer(t, dir, p.c2Res)), "TestLcsC2", "TestLcsOtroTexto", 1)
	if distinta == string(lalLeer(t, dir, p.c2Res)) {
		t.Fatalf("fixture: la resolucion trae su evidencia")
	}
	otro := lcsArchivo("otra-cosa")
	lalAgregarEn(t, dir, otro, lalLinea(t, p.c2Res, []byte(distinta)))
	lcsCommit(t, dir, "una copia distinta archivada")
	otroAntes := lalLeer(t, dir, otro)

	r := lcsArchivar(t, bin, dir, "alfa", "precios", "--si")
	if r.exit != 1 {
		t.Fatalf("CA-866: con una copia distinta ya archivada, archivar sale con 1: %d\n%s", r.exit, r.todo())
	}
	if !lcsNombra(r.todo(), p.c2Res) {
		t.Fatalf("CA-866: nombra el motivo (el registro %s):\n%s", p.c2Res, r.todo())
	}
	lcsNoArchivo(t, "CA-866", dir, "precios")
	lcsSiguenSueltos(t, "CA-866", dir, p.sella["precios"])
	if string(lalLeer(t, dir, otro)) != string(otroAntes) {
		t.Fatalf("CA-866: el otro archivo de tarea queda como estaba")
	}
	lcsSellado(t, "CA-866", dir, lcsArchivo("alfa"), p.sella["alfa"])
}

// CA-866: sin slugs, con la copia distinta, `hoom archivar --si` sale con 1,
// precios queda como estaba y cada tarea queda entera: sellada del todo o
// sin tocar. Las tareas sin tarjeta no se sellan sin nombrarlas.
func TestCA866_SinSlugsCadaTareaEnteraOSinTocar(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	distinta := strings.Replace(string(lalLeer(t, dir, p.c2Res)), "TestLcsC2", "TestLcsOtroTexto", 1)
	lalAgregarEn(t, dir, lcsArchivo("otra-cosa"), lalLinea(t, p.c2Res, []byte(distinta)))
	lcsCommit(t, dir, "una copia distinta archivada")

	r := lcsArchivar(t, bin, dir, "--si")
	if r.exit != 1 {
		t.Fatalf("CA-866: archivar --si con una tarea que no pasa sale con 1: %d\n%s", r.exit, r.todo())
	}
	lcsNoArchivo(t, "CA-866", dir, "precios")
	lcsSiguenSueltos(t, "CA-866", dir, p.sella["precios"])
	if lalExiste(dir, lcsArchivo("alfa")) {
		lcsSellado(t, "CA-866", dir, lcsArchivo("alfa"), p.sella["alfa"])
	} else {
		lcsSiguenSueltos(t, "CA-866", dir, p.sella["alfa"])
	}
	for _, sin := range []string{"huerfana", "otra"} {
		lcsNoArchivo(t, "CA-866", dir, sin)
		lcsSiguenSueltos(t, "CA-866", dir, p.sella[sin])
	}
}

// CA-866: con una linea ilegible en el archivo de tarea de precios, archivar
// no sella precios, sale con 1, nombra el archivo y lo deja byte a byte como
// estaba; ningun suelto se borra.
func TestCA866_LineaIlegibleEnElArchivoDeLaTarea(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	lcsEscribir(t, dir, lcsArchivo("precios"), "{basura\n")
	lcsCommit(t, dir, "un archivo de tarea con una linea ilegible")
	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 1 {
		t.Fatalf("CA-866: con una linea ilegible en su archivo de tarea, archivar sale con 1: %d\n%s", r.exit, r.todo())
	}
	if !strings.Contains(r.todo(), "precios.jsonl") {
		t.Fatalf("CA-866: nombra el motivo (el archivo de tarea):\n%s", r.todo())
	}
	if got := string(lalLeer(t, dir, lcsArchivo("precios"))); got != "{basura\n" {
		t.Fatalf("CA-866: el archivo de tarea queda como estaba: %q", got)
	}
	lcsSiguenSueltos(t, "CA-866", dir, p.sella["precios"])
}

// CA-866 (hostil): un archivo de tarea de precios que no es un archivo
// regular (una carpeta con ese nombre) tambien niega el sellado, sin borrar
// nada.
func TestCA866_ArchivoDeTareaQueNoEsRegular(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	lcsEscribir(t, dir, lcsArchivo("precios")+"/adentro.txt", "x\n")
	lcsCommit(t, dir, "una carpeta con nombre de archivo de tarea")
	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 1 {
		t.Fatalf("CA-866: con un archivo de tarea que no es regular, archivar sale con 1: %d\n%s", r.exit, r.todo())
	}
	lcsSiguenSueltos(t, "CA-866", dir, p.sella["precios"])
	if got := string(lalLeer(t, dir, lcsArchivo("precios")+"/adentro.txt")); got != "x\n" {
		t.Fatalf("CA-866: la carpeta queda como estaba: %q", got)
	}
}

// ---------------------------------------------------------------------------
// CA-867: que tareas se pueden nombrar
// ---------------------------------------------------------------------------

// CA-867: `hoom archivar <slug>... --si` se niega, sin sellar ninguna de las
// nombradas, si una es una tarjeta que no esta en Hecho o una tarea con
// espacio de trabajo, y nombra su motivo. Una tarea sin tarjeta y sin
// espacio de trabajo se sella nombrandola.
func TestCA867_SoloHechoOSinTarjetaYSinEspacio(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "task", "start", "viva"); r.exit != 0 {
		t.Fatalf("fixture: hoom task start viva: %d\n%s", r.exit, r.todo())
	}
	viva := lcsCerrado(t, bin, dir, "low", "viva")
	lcsCommit(t, dir, "registros de una tarea viva")
	vivaRels := []string{lcsFindingRel(viva), lcsResRel(viva)}

	for _, c := range []struct{ caso, mala string }{
		{"una tarjeta que no esta en Hecho", "enprogreso"},
		{"una tarea con espacio de trabajo", "viva"},
	} {
		for _, orden := range [][]string{{c.mala, "precios"}, {"precios", c.mala}} {
			foto, st := lcsFoto(t, dir), lcsStatus(t, dir)
			r := lcsArchivar(t, bin, dir, append(orden, "--si")...)
			if r.exit == 0 {
				t.Fatalf("CA-867 (%s): archivar %v --si se niega: %d\n%s", c.caso, orden, r.exit, r.todo())
			}
			if !strings.Contains(r.todo(), c.mala) {
				t.Fatalf("CA-867 (%s): la negativa nombra %s con su motivo:\n%s", c.caso, c.mala, r.todo())
			}
			if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" || lcsStatus(t, dir) != st {
				t.Fatalf("CA-867 (%s): no sella ninguna de las nombradas (%v): %s", c.caso, orden, d)
			}
		}
	}
	lcsSiguenSueltos(t, "CA-867", dir, vivaRels)
	lcsSiguenSueltos(t, "CA-867", dir, p.sella["enprogreso"])

	r := lcsArchivar(t, bin, dir, "huerfana", "--si")
	if r.exit != 0 {
		t.Fatalf("CA-867: una tarea sin tarjeta y sin espacio de trabajo se sella nombrandola: %d\n%s", r.exit, r.todo())
	}
	lcsSellado(t, "CA-867", dir, lcsArchivo("huerfana"), p.sella["huerfana"])
	lcsNoArchivo(t, "CA-867", dir, "precios")
	lcsSiguenSueltos(t, "CA-867", dir, p.sella["precios"])
}

// CA-867 (hostil): sin slugs, --si no sella las tareas sin tarjeta: solo las
// tarjetas en Hecho.
func TestCA867_SinSlugsNoSellaLasSinTarjeta(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	r := lcsArchivar(t, bin, dir, "--si")
	if r.exit != 0 {
		t.Fatalf("CA-867: archivar --si sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsSellado(t, "CA-867", dir, lcsArchivo("precios"), p.sella["precios"])
	lcsSellado(t, "CA-867", dir, lcsArchivo("alfa"), p.sella["alfa"])
	for _, sin := range []string{"huerfana", "otra", "enprogreso"} {
		lcsNoArchivo(t, "CA-867", dir, sin)
		lcsSiguenSueltos(t, "CA-867", dir, p.sella[sin])
	}
	lcsSiguenSueltos(t, "CA-867", dir, p.quedan)
}

// CA-867 (hostil): una tarea cuyo slug no sirve de <nombre> de archivo de
// tarea (con mayusculas) no se sella, ni nombrandola ni sin slugs.
func TestCA867_SlugQueNoSirveDeNombreNoSeSella(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	id := lcsCerrado(t, bin, dir, "low", "temporal")
	raw := lalLeer(t, dir, lcsFindingRel(id))
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["task"] != "temporal" {
		t.Fatalf("fixture: el hallazgo guarda su tarea en task: %s", raw)
	}
	m["task"] = "Raro"
	nuevo, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	lcsEscribir(t, dir, lcsFindingRel(id), string(nuevo)+"\n")
	lcsCommit(t, dir, "un hallazgo con una tarea que no sirve de nombre")
	foto, st := lcsFoto(t, dir), lcsStatus(t, dir)
	r := lcsArchivar(t, bin, dir, "Raro", "--si")
	if r.exit == 0 && !strings.Contains(r.stdout, "nada que sellar") {
		t.Fatalf("CA-867: un slug que no sirve de nombre de archivo de tarea no se sella: %d\n%s", r.exit, r.todo())
	}
	lcsArchivar(t, bin, dir, "--si")
	if d := lcsDiffFoto(foto, lcsFoto(t, dir)); d != "" || lcsStatus(t, dir) != st {
		t.Fatalf("CA-867: nada se escribe para un slug que no sirve de nombre: %s", d)
	}
}

// ---------------------------------------------------------------------------
// CA-868: dentro de un espacio de trabajo
// ---------------------------------------------------------------------------

// CA-868: dentro de .hoom/worktrees/<slug>, hoom archivar se niega (en seco
// y con --si) y no escribe nada, ni en el espacio de trabajo ni en la raiz.
func TestCA868_SeNiegaDentroDeUnEspacioDeTrabajo(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "task", "start", "viva"); r.exit != 0 {
		t.Fatalf("fixture: hoom task start viva: %d\n%s", r.exit, r.todo())
	}
	wt := filepath.Join(dir, ".hoom", "worktrees", "viva")
	fotoR, fotoW := lcsFoto(t, dir), lcsFoto(t, wt)
	stR, stW := lcsStatus(t, dir), lcsStatus(t, wt)
	for _, args := range [][]string{nil, {"--si"}, {"precios", "--si"}, {"--json"}} {
		r := lcsArchivar(t, bin, wt, args...)
		if r.exit == 0 {
			t.Fatalf("CA-868: hoom archivar %v se niega dentro de .hoom/worktrees/viva: %d\n%s", args, r.exit, r.todo())
		}
		if strings.TrimSpace(r.todo()) == "" {
			t.Fatalf("CA-868: la negativa dice su motivo:\n%s", r.todo())
		}
	}
	if d := lcsDiffFoto(fotoR, lcsFoto(t, dir)); d != "" || lcsStatus(t, dir) != stR {
		t.Fatalf("CA-868: no escribe nada en la raiz: %s", d)
	}
	if d := lcsDiffFoto(fotoW, lcsFoto(t, wt)); d != "" || lcsStatus(t, wt) != stW {
		t.Fatalf("CA-868: no escribe nada en el espacio de trabajo: %s", d)
	}
}

// ---------------------------------------------------------------------------
// CA-869: al cerrar una tarea
// ---------------------------------------------------------------------------

// lcsTarea arma la tarjeta precios con su tarea: en el espacio de trabajo un
// high cerrado y un low abierto de precios, un veredicto verde de hoom
// verify y el codigo, todo commiteado en hoom/precios. En la raiz, la
// tarjeta otra con un hallazgo cerrado. Con integrar, la raiz integra la
// rama. Devuelve la raiz, los registros que se le sellan a precios y los que
// quedan sueltos.
func lcsTarea(t *testing.T, bin string, integrar bool) (root string, sella, quedan []string) {
	t.Helper()
	root = vdtRepo(t, lalBlockOn)
	for _, it := range [][]string{{"Precios", "que el catalogo muestre precios"}, {"Otra", "otra cosa"}} {
		if s := qcCorrer(t, bin, root, qcSinCorrida, "item", "add", it[0], "--pedido", it[1]); s.exit != 0 {
			t.Fatalf("fixture: hoom item add %s: %s", it[0], s.todo())
		}
	}
	o := lcsCerrado(t, bin, root, "low", "otra")
	lcsCommit(t, root, "tarjetas")
	quedan = []string{lcsFindingRel(o), lcsResRel(o)}
	if s := qcCorrer(t, bin, root, qcSinCorrida, "task", "start", "precios"); s.exit != 0 {
		t.Fatalf("fixture: hoom task start precios: %s", s.todo())
	}
	wt := filepath.Join(root, ".hoom", "worktrees", "precios")
	lcsEscribir(t, wt, "feature.go", "package app\n\nfunc Feature() int { return 1 }\n")
	alto := lcsCerrado(t, bin, wt, "high", "precios")
	bajo := lalHallazgo(t, bin, wt, "low", "precios")
	if s := qcCorrer(t, bin, wt, qcSinCorrida, "verify"); s.exit != 0 {
		t.Fatalf("fixture: hoom verify en el espacio de trabajo: %d\n%s", s.exit, s.todo())
	}
	lcsCommit(t, wt, "feature, hallazgos y veredicto")
	sella = []string{lcsFindingRel(alto), lcsResRel(alto)}
	for _, n := range lalNombres(t, wt, ".hoom/verdicts") {
		sella = append(sella, ".hoom/verdicts/"+n)
	}
	if len(sella) < 3 {
		t.Fatalf("fixture: hoom verify dejo su veredicto: %v", sella)
	}
	quedan = append(quedan, lcsFindingRel(bajo))
	if integrar {
		qcGit(t, root, "merge", "--no-ff", "-q", "-m", "integra precios", "hoom/precios")
		lcsSiguenSueltos(t, "fixture", root, append(append([]string{}, sella...), quedan...))
	}
	return root, sella, quedan
}

var lcsSelladosRe = regexp.MustCompile(`hoom: sellados (\d+) registros de precios en (\S+) - commitealo con la tarjeta`)

const lcsSinSellar = "hoom: sin sellar: la rama hoom/precios no esta en este arbol; despues de integrarla: hoom archivar precios --si"

// lcsHecha exige que la tarjeta precios de la raiz este hecha (hecho_en) y
// que el espacio de trabajo ya no este.
func lcsHecha(t *testing.T, ca, root string) {
	t.Helper()
	if !strings.Contains(string(lalLeer(t, root, ".hoom/items/precios.yaml")), "hecho_en:") {
		t.Fatalf("%s: la tarjeta queda hecha (hecho_en)", ca)
	}
	if lalExiste(root, ".hoom/worktrees/precios") {
		t.Fatalf("%s: la tarea queda cerrada: el espacio de trabajo ya no esta", ca)
	}
}

// CA-869: con la rama integrada, hoom task done sella la tarea en la raiz
// despues de marcar la tarjeta hecha e imprime `hoom: sellados <n>
// registros de precios en <archivo> - commitealo con la tarjeta`.
func TestCA869_TaskDoneConLaRamaIntegradaSella(t *testing.T) {
	bin := qcHoom(t)
	root, sella, quedan := lcsTarea(t, bin, true)
	head := lcsGitS(t, root, "rev-parse", "HEAD")
	r := qcCorrer(t, bin, root, qcSinCorrida, "task", "done", "precios")
	if r.exit != 0 {
		t.Fatalf("CA-869: hoom task done con la rama integrada sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsHecha(t, "CA-869", root)
	m := lcsSelladosRe.FindStringSubmatch(r.stdout)
	if m == nil {
		t.Fatalf("CA-869: task done imprime la linea del sellado:\n%s", r.todo())
	}
	if n, _ := strconv.Atoi(m[1]); n != len(sella) {
		t.Fatalf("CA-869: la linea cuenta los %d registros sellados: %s", len(sella), m[0])
	}
	if !strings.HasSuffix(m[2], lcsArchivo("precios")) {
		t.Fatalf("CA-869: la linea nombra el archivo de tarea %s: %s", lcsArchivo("precios"), m[0])
	}
	lcsSellado(t, "CA-869", root, lcsArchivo("precios"), sella)
	lcsSiguenSueltos(t, "CA-869", root, quedan)
	if got := lcsGitS(t, root, "rev-parse", "HEAD"); got != head {
		t.Fatalf("CA-869: lo sellado queda sin commitear, como la marca: HEAD paso de %s a %s", head, got)
	}
}

// CA-869: con la rama sin integrar, task done cierra la tarea, no sella e
// imprime la accion; despues de integrarla, `hoom archivar precios --si` la
// sella.
func TestCA869_TaskDoneConLaRamaSinIntegrarNoSella(t *testing.T) {
	bin := qcHoom(t)
	root, sella, _ := lcsTarea(t, bin, false)
	punta := lcsGitS(t, root, "rev-parse", "hoom/precios")
	r := qcCorrer(t, bin, root, qcSinCorrida, "task", "done", "precios")
	if r.exit != 0 {
		t.Fatalf("CA-869: task done sin integrar cierra igual (sale 0): %d\n%s", r.exit, r.todo())
	}
	lcsHecha(t, "CA-869", root)
	if !strings.Contains(r.stdout, lcsSinSellar) {
		t.Fatalf("CA-869: sin integrar imprime %q:\n%s", lcsSinSellar, r.todo())
	}
	if lcsSelladosRe.MatchString(r.stdout) {
		t.Fatalf("CA-869: sin integrar no sella:\n%s", r.stdout)
	}
	lcsNoArchivo(t, "CA-869", root, "precios")

	qcGit(t, root, "merge", "--no-ff", "-q", "-m", "integra precios", punta)
	s := lcsArchivar(t, bin, root, "precios", "--si")
	if s.exit != 0 {
		t.Fatalf("CA-869: despues de integrarla, hoom archivar precios --si la sella: %d\n%s", s.exit, s.todo())
	}
	lcsSellado(t, "CA-869", root, lcsArchivo("precios"), sella)
}

// CA-869: con --force, task done no sella aunque la rama este integrada.
func TestCA869_TaskDoneConForceNoSella(t *testing.T) {
	bin := qcHoom(t)
	root, sella, _ := lcsTarea(t, bin, true)
	r := qcCorrer(t, bin, root, qcSinCorrida, "task", "done", "precios", "--force")
	if r.exit != 0 {
		t.Fatalf("CA-869: task done --force sale 0: %d\n%s", r.exit, r.todo())
	}
	if lcsSelladosRe.MatchString(r.stdout) {
		t.Fatalf("CA-869: con --force no sella:\n%s", r.stdout)
	}
	lcsNoArchivo(t, "CA-869", root, "precios")
	lcsSiguenSueltos(t, "CA-869", root, sella)
}

// CA-869: si el sellado falla (una copia distinta de un registro de precios
// ya archivada), la tarea queda cerrada y la tarjeta hecha, se imprime el
// motivo y la accion, y no queda nada sellado a medias.
func TestCA869_SelladoFallidoNoDeshaceElCierre(t *testing.T) {
	bin := qcHoom(t)
	root, sella, _ := lcsTarea(t, bin, true)
	var res string
	for _, rel := range sella {
		if strings.HasSuffix(rel, ".res.json") {
			res = rel
		}
	}
	distinta := strings.Replace(string(lalLeer(t, root, res)), "TestLcs", "TestLcsDistinto", 1)
	if distinta == string(lalLeer(t, root, res)) {
		t.Fatalf("fixture: la resolucion trae su evidencia")
	}
	otro := lcsArchivo("otra-cosa")
	lalAgregarEn(t, root, otro, lalLinea(t, res, []byte(distinta)))
	lcsCommit(t, root, "una copia distinta archivada")
	otroAntes := lalLeer(t, root, otro)

	r := qcCorrer(t, bin, root, qcSinCorrida, "task", "done", "precios")
	lcsHecha(t, "CA-869", root)
	if lcsSelladosRe.MatchString(r.stdout) {
		t.Fatalf("CA-869: el sellado fallido no dice que sello:\n%s", r.todo())
	}
	if !strings.Contains(r.todo(), "hoom archivar precios --si") {
		t.Fatalf("CA-869: un sellado fallido imprime la accion `hoom archivar precios --si`:\n%s", r.todo())
	}
	if !lcsNombra(r.todo(), res) {
		t.Fatalf("CA-869: un sellado fallido imprime el motivo (nombra %s):\n%s", res, r.todo())
	}
	lcsNoArchivo(t, "CA-869", root, "precios")
	lcsSiguenSueltos(t, "CA-869", root, sella)
	if string(lalLeer(t, root, otro)) != string(otroAntes) {
		t.Fatalf("CA-869: el otro archivo de tarea queda como estaba")
	}
}

// ---------------------------------------------------------------------------
// CA-870: guardar lo sellado
// ---------------------------------------------------------------------------

// CA-870: despues de cerrar y sellar, `hoom guardar precios` (y `hoom item
// save precios`) hace UN commit con la tarjeta, el archivo de tarea y los
// borrados de los sueltos, y git status --porcelain queda vacio.
func TestCA870_GuardarCommiteaLoSellado(t *testing.T) {
	bin := qcHoom(t)
	for _, verbo := range [][]string{{"guardar", "precios"}, {"item", "save", "precios"}} {
		root, sella, _ := lcsTarea(t, bin, true)
		if r := qcCorrer(t, bin, root, qcSinCorrida, "task", "done", "precios"); r.exit != 0 || !lcsSelladosRe.MatchString(r.stdout) {
			t.Fatalf("fixture: task done sella: %d\n%s", r.exit, r.todo())
		}
		head := lcsGitS(t, root, "rev-parse", "HEAD")
		r := qcCorrer(t, bin, root, qcSinCorrida, verbo...)
		if r.exit != 0 {
			t.Fatalf("CA-870: hoom %v sale 0: %d\n%s", verbo, r.exit, r.todo())
		}
		if got := lcsGitS(t, root, "rev-parse", "HEAD~1"); got != head {
			t.Fatalf("CA-870: hoom %v hace un solo commit sobre %s (HEAD~1 es %s)", verbo, head, got)
		}
		del := map[string]bool{}
		for _, l := range lcsLineasDe(lcsGitS(t, root, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD")) {
			del[l] = true
		}
		for _, rel := range append([]string{".hoom/items/precios.yaml", lcsArchivo("precios")}, sella...) {
			if !del[rel] {
				t.Fatalf("CA-870: el commit de hoom %v trae %s (la tarjeta, el archivo de tarea y los borrados): %v", verbo, rel, del)
			}
		}
		if st := lcsStatus(t, root); st != "" {
			t.Fatalf("CA-870: despues de hoom %v, git status --porcelain queda vacio: %q", verbo, st)
		}
		for _, rel := range sella {
			if lalExiste(root, rel) {
				t.Fatalf("CA-870: %s sigue borrado", rel)
			}
		}
	}
}

// CA-870: con un archivo de tarea que tiene lineas sin commitear de otra
// tarjeta, hoom guardar precios se niega, las nombra y no commitea nada: el
// HEAD, el indice y el arbol quedan como estaban.
func TestCA870_GuardarSeNiegaConLineasDeOtraTarjeta(t *testing.T) {
	bin := qcHoom(t)
	root, _, quedan := lcsTarea(t, bin, true)
	if r := qcCorrer(t, bin, root, qcSinCorrida, "task", "done", "precios"); r.exit != 0 || !lcsSelladosRe.MatchString(r.stdout) {
		t.Fatalf("fixture: task done sella: %d\n%s", r.exit, r.todo())
	}
	deOtra := quedan[0] // el hallazgo cerrado de la tarjeta otra
	lalAgregarEn(t, root, lcsArchivo("precios"), lalLinea(t, deOtra, lalLeer(t, root, deOtra)))
	head := lcsGitS(t, root, "rev-parse", "HEAD")
	st, foto := lcsStatus(t, root), lcsFoto(t, root)
	for _, verbo := range [][]string{{"guardar", "precios"}, {"item", "save", "precios"}} {
		r := qcCorrer(t, bin, root, qcSinCorrida, verbo...)
		if r.exit == 0 {
			t.Fatalf("CA-870: hoom %v se niega con lineas de otra tarjeta sin commitear: %d\n%s", verbo, r.exit, r.todo())
		}
		if !lcsNombra(r.todo(), deOtra) {
			t.Fatalf("CA-870: la negativa nombra la linea de otra tarjeta (%s):\n%s", deOtra, r.todo())
		}
		if got := lcsGitS(t, root, "rev-parse", "HEAD"); got != head {
			t.Fatalf("CA-870: no commitea nada: HEAD paso de %s a %s", head, got)
		}
		if idx := lcsGitS(t, root, "diff", "--cached", "--name-only"); idx != "" {
			t.Fatalf("CA-870: no deja nada en el indice: %q", idx)
		}
		if lcsStatus(t, root) != st || lcsDiffFoto(foto, lcsFoto(t, root)) != "" {
			t.Fatalf("CA-870: el arbol queda como estaba")
		}
	}
}

// ---------------------------------------------------------------------------
// CA-871: la huella con una aprobacion solo archivada
// ---------------------------------------------------------------------------

// lcsAprobacionArchivada arma un proyecto con una aprobacion solo archivada
// (commiteada), un .gitattributes que le pone el filtro lcs a las
// aprobaciones (sin definir: no hace nada) y un veredicto verde de hoom
// verify con esa huella. Devuelve el proyecto, la ruta de la aprobacion y la
// huella de checkcmd.Run.
func lcsAprobacionArchivada(t *testing.T, bin string) (string, string, string) {
	t.Helper()
	dir := vdtRepo(t, "")
	spec := lalSpec(t, dir, "precios")
	lcsCommit(t, dir, "spec")
	ap := lcsAprobar(t, bin, dir, spec)
	lcsEscribir(t, dir, ".gitattributes", ".hoom/approvals/*.json filter=lcs\n")
	lcsCommit(t, dir, "aprobacion y atributos")
	lalMover(t, dir, "precios", ap)
	lcsCommit(t, dir, "la aprobacion queda solo archivada")
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "verify"); r.exit != 0 {
		t.Fatalf("fixture: hoom verify verde: %d\n%s", r.exit, r.todo())
	}
	res, err := checkcmd.Run(dir, "main")
	if err != nil || !res.OK || res.FingerprintNow == "" {
		t.Fatalf("fixture: con la aprobacion solo archivada check es verde y da su huella: %v %+v", err, res)
	}
	if c := qcCorrer(t, bin, dir, qcSinCorrida, "check"); c.exit != 0 {
		t.Fatalf("fixture: hoom check verde: %d\n%s", c.exit, c.todo())
	}
	return dir, ap, res.FingerprintNow
}

// lcsHuellaFalla exige que hoom check salga con 1 nombrando la aprobacion y
// que nunca de otra huella (ni en el binario ni en checkcmd.Run).
func lcsHuellaFalla(t *testing.T, ca, caso, bin, dir, ap, huella string) {
	t.Helper()
	stem := strings.TrimSuffix(filepath.Base(ap), ".json")
	r := qcCorrer(t, bin, dir, qcSinCorrida, "check")
	if r.exit != 1 {
		t.Fatalf("%s (%s): hoom check sale con 1 si git hash-object --path falla: %d\n%s", ca, caso, r.exit, r.todo())
	}
	if !strings.Contains(r.todo(), stem) {
		t.Fatalf("%s (%s): hoom check nombra la aprobacion %s:\n%s", ca, caso, stem, r.todo())
	}
	if strings.Contains(r.todo(), "VERDE") {
		t.Fatalf("%s (%s): sin huella, check no es VERDE:\n%s", ca, caso, r.todo())
	}
	j := qcCorrer(t, bin, dir, qcSinCorrida, "check", "--json")
	if j.exit != 1 {
		t.Fatalf("%s (%s): hoom check --json sale con 1: %d\n%s", ca, caso, j.exit, j.todo())
	}
	var m map[string]any
	if json.Unmarshal([]byte(j.stdout), &m) == nil {
		if ok, _ := m["ok"].(bool); ok {
			t.Fatalf("%s (%s): check --json no da ok sin huella:\n%s", ca, caso, j.stdout)
		}
	}
	res, err := checkcmd.Run(dir, "main")
	if err != nil {
		if !strings.Contains(err.Error(), stem) {
			t.Fatalf("%s (%s): el error de checkcmd.Run nombra la aprobacion %s: %v", ca, caso, stem, err)
		}
		return
	}
	if res.OK || res.ExitCode() != 1 {
		t.Fatalf("%s (%s): checkcmd.Run no da verde sin huella: %+v", ca, caso, res)
	}
	if res.FingerprintNow != "" && res.FingerprintNow != huella {
		t.Fatalf("%s (%s): la huella no se calcula de otra forma: dio %q (la de verdad es %q)", ca, caso, res.FingerprintNow, huella)
	}
	if todo := fmt.Sprintf("%+v", res); !strings.Contains(todo, stem) {
		t.Fatalf("%s (%s): el resultado de check nombra la aprobacion %s: %s", ca, caso, stem, todo)
	}
}

// CA-871: con TMPDIR inexistente, git hash-object --path de la aprobacion
// solo archivada falla: hoom check sale con 1 nombrando la aprobacion y
// nunca da otra huella.
func TestCA871_HuellaConTMPDIRInexistente(t *testing.T) {
	bin := qcHoom(t)
	dir, ap, huella := lcsAprobacionArchivada(t, bin)
	t.Setenv("TMPDIR", filepath.Join(dir, "no", "existe"))
	lcsHuellaFalla(t, "CA-871", "TMPDIR inexistente", bin, dir, ap, huella)
}

// CA-871 (hostil): con un filtro clean requerido que falla, git hash-object
// --path falla: hoom check y hoom verify fallan nombrando la aprobacion, y
// la huella nunca se calcula sin el filtro.
func TestCA871_HuellaConUnFiltroQueFalla(t *testing.T) {
	bin := qcHoom(t)
	dir, ap, huella := lcsAprobacionArchivada(t, bin)
	qcGit(t, dir, "config", "filter.lcs.clean", "false")
	qcGit(t, dir, "config", "filter.lcs.required", "true")
	lcsHuellaFalla(t, "CA-871", "filtro que falla", bin, dir, ap, huella)
	stem := strings.TrimSuffix(filepath.Base(ap), ".json")
	v := qcCorrer(t, bin, dir, qcSinCorrida, "verify")
	if v.exit == 0 || !strings.Contains(v.todo(), stem) {
		t.Fatalf("CA-871: hoom verify falla nombrando la aprobacion %s: %d\n%s", stem, v.exit, v.todo())
	}
}
