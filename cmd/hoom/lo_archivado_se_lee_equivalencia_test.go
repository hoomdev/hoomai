// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md, CA-838,
// contra el BINARIO real: mover a archivos de tarea cualquier subconjunto de
// los registros de .hoom/findings, .hoom/verdicts, .hoom/reviews y
// .hoom/approvals deja identicos stdout, stderr y exit de
//
//	hoom finding list --json, hoom status --json, hoom check --json,
//	hoom report --json, hoom costo --json, hoom board --json,
//	hoom item show <slug> --json y hoom spec status <spec>.
//
// La unica diferencia admitida es la ruta de un registro archivado, con la
// forma del contrato `<archivo>:<linea> (<ruta>)`: se normaliza a la ruta
// suelta solo si <archivo>:<linea> es de verdad la linea de ese registro en
// esta variante; cualquier otra mencion de .hoom/archivo es una diferencia.
//
// Es una propiedad sobre subconjuntos al azar (semilla en cada mensaje; se
// fija con LAEQ_SEMILLA), repartidos en uno a tres archivos de tarea de
// distintos anios, con las lineas en cualquier orden, con o sin linea vacia
// final y con o sin el escape HTML de encoding/json en el texto. Mas los
// casos fijos: todo archivado (con y sin las cuatro carpetas), la mitad, un
// archivo de tarea vacio (y solo con una linea vacia) y sin .hoom/archivo/:
// estos dos ultimos dan exactamente la salida de hoy, sin normalizar nada.
//
// El reloj no es un registro: en todos los casos, antes de comparar, el
// campo de primer nivel "now" de `hoom status --json` (la hora de la
// corrida, RFC 3339) se lleva a un valor fijo. Es lo unico que se normaliza
// ademas de las rutas archivadas.
//
// Ademas: un lector no escribe. Mientras corren los comandos sobre lo
// archivado no aparece ningun suelto en una ruta archivada ni cambia ningun
// archivo de tarea.
//
// Formato de la linea (el del contrato): un objeto JSON con exactamente las
// claves ruta, sha256 y texto; texto son los bytes del suelto tal cual y
// sha256 su sha256 en hex minuscula; la linea termina en "\n".
//
// Compila el binario: se omite con -short. Escritos desde el spec y las
// firmas publicas que usan los tests existentes, sin leer la implementacion.
// Todo identificador de este archivo lleva el prefijo laeq.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

const (
	laeqSlug = "laeq"
	laeqSpec = ".hoom/specs/laeq.md"
)

// laeqT0 es el instante fijo de los veredictos y reviews del fixture.
var laeqT0 = time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)

// laeqCarpetas son las cuatro carpetas cuyos registros se archivan.
var laeqCarpetas = []string{".hoom/findings", ".hoom/verdicts", ".hoom/reviews", ".hoom/approvals"}

// laeqComandos son los lectores que CA-838 exige identicos.
var laeqComandos = [][]string{
	{"finding", "list", "--json"},
	{"status", "--json"},
	{"check", "--json"},
	{"report", "--json"},
	{"costo", "--json"},
	{"board", "--json"},
	{"item", "show", laeqSlug, "--json"},
	{"spec", "status", laeqSpec},
}

// laeqNombres son archivos de tarea validos (<AAAA>/<nombre>.jsonl).
var laeqNombres = []string{
	".hoom/archivo/2026/laeq.jsonl",
	".hoom/archivo/2026/otra-tarea_2.jsonl",
	".hoom/archivo/2025/0vieja.v1.jsonl",
}

// laeqLinea es un registro del archivo de tarea, con las claves en el orden
// del contrato.
type laeqLinea struct {
	Ruta   string `json:"ruta"`
	Sha256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// laeqArchivoPlan es un archivo de tarea a escribir: sus registros en ese
// orden, lo que va despues de la ultima linea ("" o "\n") y si el texto va
// con el escape HTML de encoding/json.
type laeqArchivoPlan struct {
	rel        string
	rutas      []string
	cola       string
	escapeHTML bool
}

type laeqProy struct {
	dir       string
	registros map[string][]byte    // ruta suelta -> bytes
	mtimes    map[string]time.Time // ruta suelta -> mtime original
	rutas     []string             // ordenadas
	ids       []string             // hallazgos
	verde     string               // el completo verde mas nuevo
	base      []qcSalida           // la salida de hoy
}

func laeqSha(raw []byte) string {
	s := sha256.Sum256(raw)
	return hex.EncodeToString(s[:])
}

// laeqCodificar es la linea del contrato para ruta con los bytes raw.
func laeqCodificar(t *testing.T, ruta string, raw []byte, escapeHTML bool) []byte {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(escapeHTML)
	if err := enc.Encode(laeqLinea{Ruta: ruta, Sha256: laeqSha(raw), Texto: string(raw)}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes() // Encode termina en "\n"
}

// laeqLeerRegistros son los .json regulares directamente dentro de las
// cuatro carpetas.
func laeqLeerRegistros(t *testing.T, dir string) (map[string][]byte, map[string]time.Time) {
	t.Helper()
	regs, mts := map[string][]byte{}, map[string]time.Time{}
	for _, c := range laeqCarpetas {
		es, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(c)))
		if err != nil {
			continue
		}
		for _, e := range es {
			if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			p := filepath.Join(dir, filepath.FromSlash(c), e.Name())
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			regs[c+"/"+e.Name()] = raw
			mts[c+"/"+e.Name()] = fi.ModTime()
		}
	}
	return regs, mts
}

func laeqCorrerTodos(t *testing.T, bin, dir string) []qcSalida {
	t.Helper()
	out := make([]qcSalida, len(laeqComandos))
	for i, args := range laeqComandos {
		out[i] = qcCorrer(t, bin, dir, qcSinCorrida, args...)
	}
	return out
}

// laeqProyecto arma el proyecto de CA-838: una tarjeta con su spec aprobado
// dos veces (la primera aprobacion ya no vigente), veredictos completos
// verdes y rojos y parciales, hallazgos abiertos y cerrados de varias
// severidades (con resoluciones, una subida y texto con unicode y
// caracteres que JSON escapa), una review completa y una parcial, y runs
// para el costo. Devuelve el proyecto con su salida de hoy.
func laeqProyecto(t *testing.T, bin string) *laeqProy {
	t.Helper()
	dir := vdtRepo(t, "")
	if _, err := item.Add(dir, item.Draft{Titulo: "Lo archivado — se lee", Slug: laeqSlug}); err != nil {
		t.Fatal(err)
	}
	v1 := pprSpec(t, 100, 2)
	veeEscribir(t, dir, laeqSpec, v1, 0o644)
	qcGit(t, dir, "add", "-A")
	qcGit(t, dir, "commit", "-q", "-m", "tarjeta y spec laeq")
	if s := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", laeqSpec); s.exit != 0 {
		t.Fatalf("fixture: hoom spec approve (v1): %d\n%s", s.exit, s.todo())
	}
	v2 := strings.Replace(v1, "## Objetivo\nx", "## Objetivo\ny", 1)
	if v2 == v1 {
		t.Fatal("fixture: la segunda version del spec cambia")
	}
	veeEscribir(t, dir, laeqSpec, v2, 0o644)
	qcGit(t, dir, "add", "-A")
	qcGit(t, dir, "commit", "-q", "-m", "spec laeq v2")
	if s := qcCorrer(t, bin, dir, qcSinCorrida, "spec", "approve", laeqSpec); s.exit != 0 {
		t.Fatalf("fixture: hoom spec approve (v2): %d\n%s", s.exit, s.todo())
	}

	// veredictos: un rojo viejo, un rojo, el verde (completo mas nuevo) y
	// dos parciales mas nuevos
	lckVer(t, dir, laeqT0.Add(-time.Hour), verdict.StatusFail, false)
	lckVer(t, dir, laeqT0, verdict.StatusFail, false)
	verde, _ := lckVer(t, dir, laeqT0.Add(time.Minute), verdict.StatusPass, false)
	lckVer(t, dir, laeqT0.Add(2*time.Minute), verdict.StatusPass, true)
	lckVer(t, dir, laeqT0.Add(3*time.Minute), verdict.StatusFail, true)

	// hallazgos
	abierto := crHallazgoSev(t, bin, dir, "high", "app.go")
	refutado := crHallazgoSev(t, bin, dir, "high", "app.go")
	subido := crHallazgoSev(t, bin, dir, "low", "app.go")
	bajoCerrado := crHallazgoSev(t, bin, dir, "low", "app.go")
	raro, err := finding.Register(dir, "main", finding.Draft{Severity: "medium", Lens: "risk", File: "app.go",
		Description: "el precio en € con ñ, 💸, <b>negrita</b> & \"comillas\" \\ barra\ty tab", Author: "reviewer@codex", Task: laeqSlug})
	if err != nil {
		t.Fatal(err)
	}
	medioCerrado, err := finding.Register(dir, "main", finding.Draft{Severity: "medium", Lens: "reliability", File: "app.go",
		Description: "el retry no tiene tope", Author: "reviewer@claude", Task: laeqSlug})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{refutado, bajoCerrado, medioCerrado.ID} {
		if r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "resolve", id, "--as", "refutado",
			"--evidence", "el test TestLaeq lo tumba: «no aplica»"); r.exit != 0 {
			t.Fatalf("fixture: resolve %s salio %d\n%s", id, r.exit, r.todo())
		}
	}
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "finding", "raise", subido, "--reason", "toca el cobro <ya>"); r.exit != 0 {
		t.Fatalf("fixture: raise %s salio %d\n%s", subido, r.exit, r.todo())
	}

	// runs y reviews de la tarjeta
	cpsRun(t, dir, "20261121T100500_e00001", laeqSlug, "writer", "claude", laeqT0.Add(5*time.Minute),
		&providers.Usage{InputTokens: 100, CachedTokens: 1000, OutputTokens: 10, Turns: 1})
	cpsRun(t, dir, "20261121T101000_e00002", laeqSlug, "reviewer", "codex", laeqT0.Add(10*time.Minute),
		&providers.Usage{InputTokens: 1200, CachedTokens: 800, OutputTokens: 50, Turns: 1})
	cpsRun(t, dir, "20261121T102000_e00003", laeqSlug, "reviewer", "codex", laeqT0.Add(20*time.Minute),
		&providers.Usage{InputTokens: 700, CachedTokens: 300, OutputTokens: 20, Turns: 1})
	for i, cob := range []string{reviewcmd.CoberturaCompleta, reviewcmd.CoberturaParcial} {
		run := []string{"20261121T101000_e00002", "20261121T102000_e00003"}[i]
		var fs []string
		if i == 0 {
			fs = []string{abierto}
		} else {
			fs = []string{}
		}
		if _, err := reviewcmd.WriteRecord(dir, reviewcmd.Record{ID: fmt.Sprintf("20261121T10%02d00_e0001%d", 15+10*i, i),
			CreatedAt: laeqT0.Add(time.Duration(15+10*i) * time.Minute), Task: laeqSlug, Spec: laeqSpec, Fingerprint: "h",
			VerdictID: verde.ID, Verdict: "green", Lenses: []string{"risk"}, Provider: "codex", Writer: "claude",
			Cross: reviewcmd.CrossYes, Findings: fs, Usage: []reviewcmd.LensUsage{},
			Runs: []reviewcmd.LensRun{{Lens: "risk", Run: run}}, Cobertura: cob, Base: "main"}); err != nil {
			t.Fatal(err)
		}
	}

	p := &laeqProy{dir: dir, ids: []string{abierto, refutado, subido, bajoCerrado, raro.ID, medioCerrado.ID}, verde: verde.ID}
	p.registros, p.mtimes = laeqLeerRegistros(t, dir)
	for r := range p.registros {
		p.rutas = append(p.rutas, r)
	}
	sort.Strings(p.rutas)
	laeqExigeFixture(t, p, map[string]int{".hoom/approvals": 2, ".hoom/verdicts": 5, ".hoom/reviews": 2, ".hoom/findings": 10})
	p.base = laeqCorrerTodos(t, bin, dir)
	laeqSalidaDeHoy(t, p, p.base)
	return p
}

// laeqExigeFixture: el proyecto tiene los registros que el caso necesita
// (incluidas las resoluciones y la subida).
func laeqExigeFixture(t *testing.T, p *laeqProy, quiero map[string]int) {
	t.Helper()
	n := map[string]int{}
	res, raise := 0, 0
	for _, r := range p.rutas {
		n[r[:strings.LastIndex(r, "/")]]++
		if strings.HasSuffix(r, ".res.json") {
			res++
		}
		if strings.HasSuffix(r, ".raise.json") {
			raise++
		}
	}
	for c, k := range quiero {
		if n[c] != k {
			t.Fatalf("fixture: %d registros en %s, no %d: %v", n[c], c, k, p.rutas)
		}
	}
	if res != 3 || raise != 1 {
		t.Fatalf("fixture: tres resoluciones y una subida: %d %d", res, raise)
	}
}

// laeqSalidaDeHoy: la salida sin .hoom/archivo/ es la de hoy y sirve de
// oraculo: todos los comandos se entienden, ven los registros y nadie avisa
// ni habla de .hoom/archivo.
func laeqSalidaDeHoy(t *testing.T, p *laeqProy, s []qcSalida) {
	t.Helper()
	for i, r := range s {
		if r.exit == 2 || strings.TrimSpace(r.stdout) == "" {
			t.Fatalf("fixture: hoom %v se entiende y dice algo: %d\n%s", laeqComandos[i], r.exit, r.todo())
		}
		if strings.Contains(r.todo(), ".hoom/archivo") || strings.Contains(r.todo(), "copia distinta") {
			t.Fatalf("CA-838: sin .hoom/archivo/ hoom %v no habla de archivos de tarea:\n%s", laeqComandos[i], r.todo())
		}
	}
	var fl struct {
		Warnings []string `json:"warnings"`
		Findings []qcItem `json:"findings"`
	}
	if err := json.Unmarshal([]byte(s[0].stdout), &fl); err != nil {
		t.Fatalf("fixture: hoom finding list --json es JSON: %v\n%s", err, s[0].todo())
	}
	if len(fl.Warnings) != 0 || s[0].stderr != "" {
		t.Fatalf("CA-838: sin .hoom/archivo/ finding list no avisa: %v\n%s", fl.Warnings, s[0].stderr)
	}
	vistos := map[string]bool{}
	for _, f := range fl.Findings {
		vistos[f.ID] = true
	}
	for _, id := range p.ids {
		if !vistos[id] {
			t.Fatalf("fixture: finding list ve el hallazgo %s:\n%s", id, s[0].stdout)
		}
	}
	var ck struct {
		VerdictID string `json:"verdict_id"`
	}
	if err := json.Unmarshal([]byte(s[2].stdout), &ck); err != nil || ck.VerdictID != p.verde {
		t.Fatalf("fixture: check --json tiene de referencia el verde %s: %v\n%s", p.verde, err, s[2].todo())
	}
	if !strings.Contains(s[7].stdout, "APROBADO (vigente)") || s[7].exit != 0 {
		t.Fatalf("fixture: hoom spec status ve la aprobacion vigente: %d\n%s", s[7].exit, s[7].todo())
	}
}

// laeqArchivar escribe los archivos de tarea del plan y borra los sueltos
// archivados; si sinCarpetas, borra ademas las carpetas que quedaron
// vacias. Devuelve "<archivo>:<linea>" -> ruta y los bytes de cada archivo.
func laeqArchivar(t *testing.T, p *laeqProy, plan []laeqArchivoPlan, sinCarpetas bool) (map[string]string, map[string][]byte) {
	t.Helper()
	ubic, escritos := map[string]string{}, map[string][]byte{}
	archivadas := map[string]bool{}
	for _, f := range plan {
		var b bytes.Buffer
		for i, r := range f.rutas {
			raw, ok := p.registros[r]
			if !ok {
				t.Fatalf("fixture: %s es un registro del proyecto", r)
			}
			b.Write(laeqCodificar(t, r, raw, f.escapeHTML))
			ubic[f.rel+":"+strconv.Itoa(i+1)] = r
			archivadas[r] = true
		}
		b.WriteString(f.cola)
		veeEscribir(t, p.dir, f.rel, b.String(), 0o644)
		escritos[f.rel] = b.Bytes()
	}
	for r := range archivadas {
		if err := os.Remove(filepath.Join(p.dir, filepath.FromSlash(r))); err != nil {
			t.Fatal(err)
		}
	}
	if sinCarpetas {
		for _, c := range laeqCarpetas {
			_ = os.Remove(filepath.Join(p.dir, filepath.FromSlash(c))) // solo si quedo vacia
		}
	}
	return ubic, escritos
}

// laeqRestaurar deja el proyecto como estaba: sin .hoom/archivo/ y con cada
// suelto con sus bytes y su mtime. Exige que ningun lector haya dejado un
// registro nuevo.
func laeqRestaurar(t *testing.T, p *laeqProy) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(p.dir, ".hoom", "archivo")); err != nil {
		t.Fatal(err)
	}
	for _, r := range p.rutas {
		ab := filepath.Join(p.dir, filepath.FromSlash(r))
		if err := os.MkdirAll(filepath.Dir(ab), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ab, p.registros[r], 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(ab, p.mtimes[r], p.mtimes[r]); err != nil {
			t.Fatal(err)
		}
	}
	regs, _ := laeqLeerRegistros(t, p.dir)
	for r := range regs {
		if _, ok := p.registros[r]; !ok {
			t.Fatalf("CA-838: los lectores no escriben registros, y aparecio %s", r)
		}
	}
}

// laeqFormaArchivada es `<archivo>:<linea> (<ruta>)` con el archivo y la
// ruta relativos (el prefijo del proyecto ya quitado).
var laeqFormaArchivada = regexp.MustCompile(`\.hoom/archivo/[0-9]{4}/[a-z0-9][a-z0-9._-]*\.jsonl:[0-9]+ \((\.hoom/(?:findings|verdicts|reviews|approvals)/[^/()\s"]+\.json)\)`)

// laeqNormalizar quita el prefijo del proyecto y lleva cada
// `<archivo>:<linea> (<ruta>)` a su ruta suelta, solo si esa linea de ese
// archivo es de verdad el registro de esa ruta; si no, lo deja como esta (y
// sera una diferencia) y lo anota en malas.
func laeqNormalizar(s, dir string, ubic map[string]string, malas *[]string) string {
	s = strings.ReplaceAll(s, dir+string(filepath.Separator), "")
	s = strings.ReplaceAll(s, dir+"/", "")
	return laeqFormaArchivada.ReplaceAllStringFunc(s, func(m string) string {
		sub := laeqFormaArchivada.FindStringSubmatch(m)
		donde := m[:strings.Index(m, " (")]
		if ubic[donde] != sub[1] {
			*malas = append(*malas, fmt.Sprintf("%q no es la linea del registro %s", m, sub[1]))
			return m
		}
		return sub[1]
	})
}

// laeqEsStatusJSON dice si el comando i de laeqComandos es `hoom status
// --json`, el unico cuya salida trae el reloj.
func laeqEsStatusJSON(i int) bool {
	return strings.Join(laeqComandos[i], " ") == "status --json"
}

// laeqSinReloj lleva a un valor fijo el campo de primer nivel "now" de la
// salida de `hoom status --json`: es la hora de la corrida (time.Time en RFC
// 3339), el reloj y no un registro, y cambia entre dos corridas. Solo ese
// campo y solo si de verdad es una hora RFC 3339; todo lo demas queda tal
// cual, byte a byte (no se re-codifica el JSON).
func laeqSinReloj(stdout string) string {
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &top); err != nil {
		return stdout
	}
	raw, ok := top["now"]
	if !ok {
		return stdout
	}
	var ahora string
	if err := json.Unmarshal(raw, &ahora); err != nil {
		return stdout
	}
	if _, err := time.Parse(time.RFC3339Nano, ahora); err != nil {
		return stdout
	}
	re := regexp.MustCompile(`"now"(\s*):(\s*)` + regexp.QuoteMeta(string(raw)))
	return re.ReplaceAllString(stdout, `"now"${1}:${2}"<reloj>"`)
}

// laeqDiferencia compara la salida de hoy con la de una variante: "" si son
// identicas salvo las rutas archivadas (o identicas a secas, si estricto).
// En los dos casos el campo "now" de `hoom status --json` (el reloj) se
// normaliza antes de comparar; nada mas.
func laeqDiferencia(dir string, hoy, got []qcSalida, ubic map[string]string, estricto bool) string {
	var malas []string
	norm := func(s string) string {
		if estricto {
			return s
		}
		return laeqNormalizar(s, dir, ubic, &malas)
	}
	var out []string
	for i := range hoy {
		h, g := hoy[i], got[i]
		hOut, gOut := h.stdout, g.stdout
		if laeqEsStatusJSON(i) {
			hOut, gOut = laeqSinReloj(hOut), laeqSinReloj(gOut)
		}
		hs, hd := norm(hOut), norm(h.stderr)
		gs, gd := norm(gOut), norm(g.stderr)
		if h.exit != g.exit || hs != gs || hd != gd {
			out = append(out, fmt.Sprintf("hoom %s:\n--- hoy (exit %d) ---\n%s%s\n--- con lo archivado (exit %d) ---\n%s%s",
				strings.Join(laeqComandos[i], " "), h.exit, h.stdout, h.stderr, g.exit, g.stdout, g.stderr))
		}
	}
	if len(malas) > 0 {
		out = append(out, "rutas archivadas que no son de su registro: "+strings.Join(malas, "; "))
	}
	return strings.Join(out, "\n")
}

// laeqVariante archiva segun el plan, corre los lectores y exige la salida
// de hoy. Si difiere, vuelve a correr los lectores sobre lo suelto (por si
// algo de la salida depende del reloj) y exige que coincida con esa.
func laeqVariante(t *testing.T, bin string, p *laeqProy, caso string, plan []laeqArchivoPlan, sinCarpetas, estricto bool) {
	t.Helper()
	ubic, escritos := laeqArchivar(t, p, plan, sinCarpetas)
	got := laeqCorrerTodos(t, bin, p.dir)
	// un lector no escribe: ni sueltos en rutas archivadas ni cambios en los
	// archivos de tarea
	for _, r := range ubic {
		if _, err := os.Lstat(filepath.Join(p.dir, filepath.FromSlash(r))); err == nil {
			t.Fatalf("CA-838 (%s): nada escribe un suelto en una ruta archivada, y aparecio %s", caso, r)
		}
	}
	for rel, quiero := range escritos {
		raw, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(raw, quiero) {
			t.Fatalf("CA-838 (%s): un lector no toca el archivo de tarea %s: %v", caso, rel, err)
		}
	}
	laeqRestaurar(t, p)
	d := laeqDiferencia(p.dir, p.base, got, ubic, estricto)
	if d == "" {
		return
	}
	otra := laeqCorrerTodos(t, bin, p.dir)
	if d2 := laeqDiferencia(p.dir, otra, got, ubic, estricto); d2 != "" {
		t.Fatalf("CA-838 (%s): mover registros a archivos de tarea deja identicas la salida, el stderr y el exit (plan %s):\n%s",
			caso, laeqPlanTexto(plan), d2)
	}
	p.base = otra
}

func laeqPlanTexto(plan []laeqArchivoPlan) string {
	var b strings.Builder
	for _, f := range plan {
		fmt.Fprintf(&b, "\n  %s (cola %q, escapeHTML %v):", f.rel, f.cola, f.escapeHTML)
		for i, r := range f.rutas {
			fmt.Fprintf(&b, "\n    %d %s", i+1, r)
		}
	}
	return b.String()
}

// CA-838: todo archivado en un solo archivo de tarea; y todo archivado
// repartido en tres, con las cuatro carpetas borradas (como quedaria un
// clon: git no guarda carpetas vacias).
func TestCA838_TodoArchivadoDaLaMismaSalida(t *testing.T) {
	bin := qcHoom(t)
	p := laeqProyecto(t, bin)
	laeqVariante(t, bin, p, "todo en un archivo", []laeqArchivoPlan{{rel: laeqNombres[0], rutas: p.rutas}}, false, false)

	var tres [3][]string
	for i, r := range p.rutas {
		tres[i%3] = append(tres[i%3], r)
	}
	plan := []laeqArchivoPlan{
		{rel: laeqNombres[0], rutas: tres[0], cola: "\n"},
		{rel: laeqNombres[1], rutas: tres[1], escapeHTML: true},
		{rel: laeqNombres[2], rutas: tres[2]},
	}
	laeqVariante(t, bin, p, "todo en tres archivos y sin las cuatro carpetas", plan, true, false)
}

// CA-838: la mitad archivada (una ruta si, otra no), en dos archivos, con
// las lineas al reves del orden de las rutas.
func TestCA838_LaMitadArchivadaDaLaMismaSalida(t *testing.T) {
	bin := qcHoom(t)
	p := laeqProyecto(t, bin)
	var a, b []string
	for i := len(p.rutas) - 1; i >= 0; i-- {
		if i%2 == 1 {
			continue
		}
		if len(a) <= len(b) {
			a = append(a, p.rutas[i])
		} else {
			b = append(b, p.rutas[i])
		}
	}
	laeqVariante(t, bin, p, "la mitad", []laeqArchivoPlan{{rel: laeqNombres[0], rutas: a}, {rel: laeqNombres[2], rutas: b, cola: "\n"}}, false, false)
}

// CA-838: un archivo de tarea vacio, o solo con una linea vacia, no tiene
// registros: la salida es exactamente la de hoy, sin normalizar nada y sin
// avisos nuevos. Tambien con .hoom/archivo/ y .hoom/archivo/<AAAA>/ vacias.
func TestCA838_ArchivoDeTareaVacioDaLaSalidaDeHoy(t *testing.T) {
	bin := qcHoom(t)
	p := laeqProyecto(t, bin)
	laeqVariante(t, bin, p, "archivo de tarea vacio", []laeqArchivoPlan{{rel: laeqNombres[0]}}, false, true)
	laeqVariante(t, bin, p, "archivo de tarea con solo una linea vacia", []laeqArchivoPlan{{rel: laeqNombres[0], cola: "\n"}}, false, true)
	laeqVariante(t, bin, p, "dos archivos de tarea vacios", []laeqArchivoPlan{{rel: laeqNombres[1]}, {rel: laeqNombres[2], cola: "\n"}}, false, true)

	for _, sub := range []string{".hoom/archivo", ".hoom/archivo/2026"} {
		if err := os.MkdirAll(filepath.Join(p.dir, filepath.FromSlash(sub)), 0o755); err != nil {
			t.Fatal(err)
		}
		got := laeqCorrerTodos(t, bin, p.dir)
		laeqRestaurar(t, p)
		if d := laeqDiferencia(p.dir, p.base, got, nil, true); d != "" {
			if d2 := laeqDiferencia(p.dir, laeqCorrerTodos(t, bin, p.dir), got, nil, true); d2 != "" {
				t.Fatalf("CA-838: con %s vacia la salida es la de hoy:\n%s", sub, d2)
			}
		}
	}
}

// CA-838: sin .hoom/archivo/ todo es como hoy: los lectores ven todos los
// registros sueltos, nadie avisa ni habla de archivos de tarea, y dos
// corridas seguidas dan la misma salida (el oraculo de los demas casos es
// estable).
func TestCA838_SinCarpetaArchivoEsComoHoy(t *testing.T) {
	bin := qcHoom(t)
	p := laeqProyecto(t, bin) // laeqSalidaDeHoy ya exige que no avise
	if _, err := os.Lstat(filepath.Join(p.dir, ".hoom", "archivo")); err == nil {
		t.Fatal("fixture: el proyecto no tiene .hoom/archivo/")
	}
	otra := laeqCorrerTodos(t, bin, p.dir)
	laeqSalidaDeHoy(t, p, otra)
	if d := laeqDiferencia(p.dir, p.base, otra, nil, true); d != "" {
		if d2 := laeqDiferencia(p.dir, otra, laeqCorrerTodos(t, bin, p.dir), nil, true); d2 != "" {
			t.Fatalf("CA-838: sin .hoom/archivo/ la salida es estable:\n%s", d2)
		}
	}
}

// CA-838 (propiedad): cualquier subconjunto de los registros, repartido al
// azar en uno a tres archivos de tarea, en cualquier orden de lineas, con o
// sin linea vacia final y con o sin escape HTML, da la salida de hoy.
func TestCA838_PropiedadSubconjuntoAlAzarDaLaMismaSalida(t *testing.T) {
	bin := qcHoom(t)
	p := laeqProyecto(t, bin)
	semilla := time.Now().UnixNano()
	if s := os.Getenv("LAEQ_SEMILLA"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("LAEQ_SEMILLA: %v", err)
		}
		semilla = n
	}
	t.Logf("CA-838: semilla %d (LAEQ_SEMILLA=%d la repite)", semilla, semilla)
	rnd := rand.New(rand.NewSource(semilla))
	const iteraciones = 12
	for it := 0; it < iteraciones; it++ {
		prob := []float64{0.1, 0.5, 0.9}[rnd.Intn(3)]
		k := 1 + rnd.Intn(len(laeqNombres))
		nombres := append([]string(nil), laeqNombres...)
		rnd.Shuffle(len(nombres), func(i, j int) { nombres[i], nombres[j] = nombres[j], nombres[i] })
		plan := make([]laeqArchivoPlan, k)
		for i := range plan {
			plan[i] = laeqArchivoPlan{rel: nombres[i], cola: []string{"", "\n"}[rnd.Intn(2)], escapeHTML: rnd.Intn(2) == 0}
		}
		n := 0
		for _, r := range p.rutas {
			if rnd.Float64() < prob {
				f := rnd.Intn(k)
				plan[f].rutas = append(plan[f].rutas, r)
				n++
			}
		}
		if n == 0 { // siempre algo archivado: el caso vacio tiene su test
			r := p.rutas[rnd.Intn(len(p.rutas))]
			plan[0].rutas = append(plan[0].rutas, r)
		}
		for i := range plan {
			rs := plan[i].rutas
			rnd.Shuffle(len(rs), func(a, b int) { rs[a], rs[b] = rs[b], rs[a] })
		}
		laeqVariante(t, bin, p, fmt.Sprintf("semilla %d, iteracion %d", semilla, it), plan, false, false)
	}
}
