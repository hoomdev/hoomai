// Tests adversariales del spec .hoom/specs/lo-cerrado-no-cuesta.md sobre
// `hoom check` desde el mas nuevo (CA-834), contra el binario real y contra
// checkcmd.Run. Escritos desde el spec, sin leer la implementacion.
//
// El oraculo de "la misma referencia que antes" es el selector de siempre:
// verdict.LatestComplete sobre TODOS los veredictos que lee
// verdict.LoadAllWithWarnings. Recorrer los nombres del mas nuevo al mas
// viejo tiene que dar ese mismo veredicto en todos los casos: el mas nuevo
// parcial, rojo o ilegible, dos veredictos en el mismo segundo (con el orden
// de nombre al reves del de created_at), un nombre que no es de EsNombre, un
// veredicto cuyo nombre no lleva el segundo de su created_at.
//
// P4: un .json ilegible mas viejo que la referencia no da aviso (la salida
// es la misma que sin el); si hay que leer todos, si lo da.
//
// Todo identificador de este archivo lleva el prefijo lck.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/checkcmd"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// lckT0 es el instante de la referencia de estos tests (en el pasado y fijo:
// la salida no depende del reloj).
var lckT0 = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

var lckHex int

// lckVer escribe con verdict.Write un veredicto completo (o parcial) con la
// huella actual de dir y el gate test en status; devuelve el veredicto y su
// ruta.
func lckVer(t *testing.T, dir string, at time.Time, status string, partial bool) (*verdict.Verdict, string) {
	t.Helper()
	return lckVerNota(t, dir, at, status, partial, "")
}

// lckVerNota es lckVer con nota en el OutputTail del gate test: no cambia su
// estado ni el del veredicto, pero si el contenido, y con el el nombre que le
// da verdict.Write (el hash del contenido).
func lckVerNota(t *testing.T, dir string, at time.Time, status string, partial bool, nota string) (*verdict.Verdict, string) {
	t.Helper()
	gates := []verdict.GateResult{{Name: "test", Required: true, Status: status, OutputTail: nota}}
	if partial {
		gates = append(gates, verdict.GateResult{Name: "build", Required: true, Status: verdict.StatusSkipped})
	}
	v := &verdict.Verdict{Project: "demo", CreatedAt: at, Partial: partial, Git: gitx.Snapshot(dir, "main"), Gates: gates}
	v.Finalize()
	p, err := verdict.Write(dir, v)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	if !verdict.EsNombre(filepath.Base(p)) {
		t.Fatalf("fixture: verdict.Write escribe un nombre de EsNombre: %s", p)
	}
	return v, p
}

// lckIlegible deja en .hoom/verdicts un .json ilegible con nombre de
// EsNombre del segundo de at; devuelve su nombre sin .json.
func lckIlegible(t *testing.T, dir string, at time.Time) string {
	t.Helper()
	lckHex++
	nombre := fmt.Sprintf("%s_%08x.json", at.UTC().Format("2006-01-02T15-04-05Z"), 0xdead0000+lckHex)
	if !verdict.EsNombre(nombre) {
		t.Fatalf("fixture: %s es un nombre de EsNombre", nombre)
	}
	p := filepath.Join(dir, ".hoom", "verdicts", nombre)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{basura"), 0o644); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(nombre, ".json")
}

// lckOraculo es la referencia de siempre: LatestComplete de todos.
func lckOraculo(t *testing.T, dir string) string {
	t.Helper()
	vs, _, err := verdict.LoadAllWithWarnings(dir)
	if err != nil {
		t.Fatalf("fixture: LoadAllWithWarnings: %v", err)
	}
	if v := verdict.LatestComplete(vs); v != nil {
		return v.ID
	}
	return ""
}

type lckRes struct {
	texto, js qcSalida
	res       checkcmd.Result
}

// lckCheck corre checkcmd.Run, hoom check y hoom check --json, y exige que
// los tres den la referencia del oraculo y el mismo exit.
func lckCheck(t *testing.T, ca, caso, bin, dir string) lckRes {
	t.Helper()
	quiero := lckOraculo(t, dir)
	res, err := checkcmd.Run(dir, "main")
	if err != nil {
		t.Fatalf("%s (%s): checkcmd.Run: %v", ca, caso, err)
	}
	if res.VerdictID != quiero {
		t.Fatalf("%s (%s): la referencia es la de siempre (LatestComplete de todos) %q; checkcmd.Run dio %q: %+v", ca, caso, quiero, res.VerdictID, res)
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
	if m.VerdictID != quiero || m.OK != res.OK {
		t.Fatalf("%s (%s): hoom check --json trae verdict_id %q y ok %v: %+v\n%s", ca, caso, quiero, res.OK, m, js.todo())
	}
	if texto.exit != res.ExitCode() || js.exit != res.ExitCode() {
		t.Fatalf("%s (%s): hoom check sale con %d como checkcmd.Run: texto %d, json %d\n%s", ca, caso, res.ExitCode(), texto.exit, js.exit, texto.todo())
	}
	return lckRes{texto: texto, js: js, res: res}
}

func lckAvisa(r lckRes, stem string) bool {
	return strings.Contains(r.texto.todo(), stem)
}

// CA-834: el mas nuevo es parcial (rojo): la referencia es el completo verde
// de antes, check VERDE.
func TestCA834_ElMasNuevoParcialNoEsLaReferencia(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	lckVer(t, dir, lckT0.Add(-time.Hour), verdict.StatusFail, false)
	verde, _ := lckVer(t, dir, lckT0, verdict.StatusPass, false)
	lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusFail, true)
	lckVer(t, dir, lckT0.Add(2*time.Minute), verdict.StatusPass, true)
	r := lckCheck(t, "CA-834", "mas nuevo parcial", bin, dir)
	if !r.res.OK || r.res.VerdictID != verde.ID || !strings.Contains(r.texto.todo(), "VERDE") {
		t.Fatalf("CA-834: con el mas nuevo parcial la referencia es el completo verde %s: %+v\n%s", verde.ID, r.res, r.texto.todo())
	}
}

// CA-834: el mas nuevo es un completo rojo: es la referencia, check ROJO con
// exit 1.
func TestCA834_ElMasNuevoRojoEsLaReferencia(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	lckVer(t, dir, lckT0, verdict.StatusPass, false)
	rojo, _ := lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusFail, false)
	r := lckCheck(t, "CA-834", "mas nuevo rojo", bin, dir)
	if r.res.OK || r.res.VerdictID != rojo.ID || r.texto.exit != 1 || !strings.Contains(r.texto.todo(), "ROJO") {
		t.Fatalf("CA-834: con el mas nuevo rojo la referencia es %s y check es ROJO (exit 1): %+v\n%s", rojo.ID, r.res, r.texto.todo())
	}
}

// CA-834: el mas nuevo es ilegible (y el segundo mas nuevo es parcial): la
// referencia es el completo de antes, y como check llego a leer el ilegible,
// avisa de el.
func TestCA834_ElMasNuevoIlegible(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	verde, _ := lckVer(t, dir, lckT0, verdict.StatusPass, false)
	lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusFail, true)
	stem := lckIlegible(t, dir, lckT0.Add(2*time.Minute))
	r := lckCheck(t, "CA-834", "mas nuevo ilegible", bin, dir)
	if !r.res.OK || r.res.VerdictID != verde.ID {
		t.Fatalf("CA-834: con el mas nuevo ilegible la referencia es el completo verde %s: %+v", verde.ID, r.res)
	}
	if !lckAvisa(r, stem) {
		t.Fatalf("CA-834: check avisa del veredicto ilegible que llego a leer (%s):\n%s", stem, r.texto.todo())
	}
}

// lckMismoSegundo escribe en el segundo de seg dos veredictos: primero uno
// con created_at seg+100ms y despues otro con created_at seg+900ms cuyo
// NOMBRE ordena antes (el orden de nombre al reves del de created_at).
// Cada intento de despues recibe su numero y lo deja en el contenido, para
// que el hash del nombre cambie entre intentos.
// Devuelve (el de antes, el de despues).
func lckMismoSegundo(t *testing.T, dir string, seg time.Time, antes func(at time.Time) (*verdict.Verdict, string), despues func(at time.Time, intento int) (*verdict.Verdict, string)) (*verdict.Verdict, *verdict.Verdict) {
	t.Helper()
	a, pa := antes(seg.Add(100 * time.Millisecond))
	for i := 0; i < 200; i++ {
		b, pb := despues(seg.Add(900*time.Millisecond), i)
		if filepath.Base(pb) < filepath.Base(pa) {
			if !strings.HasPrefix(filepath.Base(pb), seg.UTC().Format("2006-01-02T15-04-05Z")) ||
				!strings.HasPrefix(filepath.Base(pa), seg.UTC().Format("2006-01-02T15-04-05Z")) {
				t.Fatalf("fixture: los dos veredictos llevan el segundo %s en el nombre: %s %s", seg, pa, pb)
			}
			return a, b
		}
		if err := os.Remove(pb); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("fixture: no consegui un nombre que ordene antes que %s", pa)
	return nil, nil
}

// CA-834: dos veredictos completos en el mismo segundo: dentro del segundo
// decide created_at, como en LatestComplete, no el orden de los nombres; en
// las dos direcciones (el mas nuevo verde o rojo). Y si el mas nuevo del
// segundo es parcial, la referencia es el completo de ese mismo segundo.
func TestCA834_DosVeredictosEnElMismoSegundo(t *testing.T) {
	bin := qcHoom(t)
	seg := lckT0.Add(time.Hour)
	con := func(dir, status string, partial bool) func(time.Time) (*verdict.Verdict, string) {
		return func(at time.Time) (*verdict.Verdict, string) { return lckVer(t, dir, at, status, partial) }
	}
	conIntento := func(dir, status string, partial bool) func(time.Time, int) (*verdict.Verdict, string) {
		return func(at time.Time, intento int) (*verdict.Verdict, string) {
			return lckVerNota(t, dir, at, status, partial, fmt.Sprintf("intento %d", intento))
		}
	}
	for _, c := range []struct {
		nombre                    string
		antes, despues            string
		despuesParcial, quieroDsp bool
	}{
		{"el mas nuevo del segundo es verde", verdict.StatusFail, verdict.StatusPass, false, true},
		{"el mas nuevo del segundo es rojo", verdict.StatusPass, verdict.StatusFail, false, true},
		{"el mas nuevo del segundo es parcial", verdict.StatusPass, verdict.StatusFail, true, false},
	} {
		dir := vdtRepo(t, "")
		// uno mas viejo, de otro segundo, que no es la referencia
		lckVer(t, dir, lckT0, verdict.StatusFail, false)
		a, b := lckMismoSegundo(t, dir, seg, con(dir, c.antes, false), conIntento(dir, c.despues, c.despuesParcial))
		quiero := a
		if c.quieroDsp {
			quiero = b
		}
		r := lckCheck(t, "CA-834", c.nombre, bin, dir)
		if r.res.VerdictID != quiero.ID {
			t.Fatalf("CA-834 (%s): dentro del segundo decide created_at: la referencia es %s, fue %s", c.nombre, quiero.ID, r.res.VerdictID)
		}
		if wantOK := quiero.Verdict == "green"; r.res.OK != wantOK {
			t.Fatalf("CA-834 (%s): check es %v por la referencia %s (%s): %+v", c.nombre, wantOK, quiero.ID, quiero.Verdict, r.res)
		}
	}
}

// CA-834 (P4): un .json ilegible mas viejo que la referencia no da aviso: la
// salida de hoom check (texto y --json) y su exit son los mismos que sin el.
func TestCA834_IlegibleMasViejoQueLaReferenciaNoAvisa(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	lckVer(t, dir, lckT0.Add(-2*time.Hour), verdict.StatusFail, false)
	lckVer(t, dir, lckT0, verdict.StatusPass, false)
	lckVer(t, dir, lckT0.Add(time.Minute), verdict.StatusFail, true)
	sin := lckCheck(t, "CA-834", "sin el ilegible", bin, dir)
	stem := lckIlegible(t, dir, lckT0.Add(-time.Hour))
	con := lckCheck(t, "CA-834", "con un ilegible mas viejo", bin, dir)
	if lckAvisa(con, stem) {
		t.Fatalf("CA-834: un ilegible mas viejo que la referencia no da aviso (%s):\n%s", stem, con.texto.todo())
	}
	for _, par := range []struct {
		nombre   string
		sin, con qcSalida
	}{{"hoom check", sin.texto, con.texto}, {"hoom check --json", sin.js, con.js}} {
		if par.sin.exit != par.con.exit || par.sin.stdout != par.con.stdout || par.sin.stderr != par.con.stderr {
			t.Fatalf("CA-834: %s da la misma salida con un ilegible mas viejo que la referencia:\n--- sin (%d) ---\n%s\n--- con (%d) ---\n%s",
				par.nombre, par.sin.exit, par.sin.todo(), par.con.exit, par.con.todo())
		}
	}
}

// CA-834: con un nombre que no es de EsNombre en la carpeta, check lee
// todos, como hoy: avisa del ilegible mas viejo y la referencia es la de
// siempre.
func TestCA834_UnNombreQueNoEsDeEsNombreHaceLeerTodos(t *testing.T) {
	bin := qcHoom(t)
	for _, otro := range []string{"copia-a-mano.json", "notas.txt"} {
		dir := vdtRepo(t, "")
		_, pViejo := lckVer(t, dir, lckT0.Add(-2*time.Hour), verdict.StatusFail, false)
		verde, _ := lckVer(t, dir, lckT0, verdict.StatusPass, false)
		stem := lckIlegible(t, dir, lckT0.Add(-time.Hour))
		raw, err := os.ReadFile(pViejo)
		if err != nil {
			t.Fatal(err)
		}
		if verdict.EsNombre(otro) {
			t.Fatalf("fixture: %s no es de EsNombre", otro)
		}
		if err := os.WriteFile(filepath.Join(dir, ".hoom", "verdicts", otro), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		r := lckCheck(t, "CA-834", "con "+otro, bin, dir)
		if r.res.VerdictID != verde.ID || !r.res.OK {
			t.Fatalf("CA-834 (con %s): la referencia sigue siendo %s: %+v", otro, verde.ID, r.res)
		}
		if !lckAvisa(r, stem) {
			t.Fatalf("CA-834 (con %s): un nombre que no es de EsNombre hace leer todos, y el ilegible mas viejo da aviso (%s):\n%s",
				otro, stem, r.texto.todo())
		}
	}
}

// CA-834: un veredicto leido que no lleva en su nombre el segundo de su
// created_at (un completo rojo de hace 3 horas guardado con el nombre del
// segundo mas nuevo) hace leer todos, como hoy: la referencia es la de
// LatestComplete (el verde, mas nuevo por created_at), no el que ordena
// primero por nombre, y el ilegible mas viejo da aviso.
func TestCA834_NombreQueNoLlevaSuCreatedAtHaceLeerTodos(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	verde, _ := lckVer(t, dir, lckT0, verdict.StatusPass, false)
	stem := lckIlegible(t, dir, lckT0.Add(-time.Hour))
	_, p := lckVer(t, dir, lckT0.Add(-3*time.Hour), verdict.StatusFail, false)
	falso := filepath.Join(filepath.Dir(p), lckT0.Add(time.Hour).UTC().Format("2006-01-02T15-04-05Z")+"_0badc0de.json")
	if !verdict.EsNombre(filepath.Base(falso)) {
		t.Fatalf("fixture: %s es de EsNombre", falso)
	}
	if err := os.Rename(p, falso); err != nil {
		t.Fatal(err)
	}
	r := lckCheck(t, "CA-834", "nombre sin su created_at", bin, dir)
	if r.res.VerdictID != verde.ID || !r.res.OK {
		t.Fatalf("CA-834: con un veredicto cuyo nombre no lleva su created_at, la referencia es la de LatestComplete (%s): %+v", verde.ID, r.res)
	}
	if !lckAvisa(r, stem) {
		t.Fatalf("CA-834: con un nombre que no lleva su created_at check lee todos y avisa del ilegible mas viejo (%s):\n%s", stem, r.texto.todo())
	}
}
