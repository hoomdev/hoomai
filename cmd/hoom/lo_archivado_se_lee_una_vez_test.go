// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee-una-vez.md
// contra el binario real de hoom:
//
//   - CA-884: en un proyecto con archivos de tarea commiteados y sin
//     commitear, los 8 comandos (`finding list --json`, `status --json`,
//     `check --json`, `report --json`, `costo --json`, `board --json`,
//     `item show <slug> --json`, `spec status <spec>`) dan stdout, stderr y
//     exit identicos con y sin HOOM_ARCHIVO_SIN_CACHE=1 (normalizando solo
//     `now` en `status --json`).
//   - CA-885: en un proyecto con 8 tarjetas, 3 de ellas con archivos de tarea
//     sin commitear donde la mitad de los registros ya estan en HEAD como
//     sueltos (mismos bytes) y la otra mitad son nuevos, `hoom board --json`
//     lanza exactamente la misma cantidad de git con 2 que con 300 registros
//     sin commitear, y a lo sumo 2 mas que con 0; `unsynced` de cada tarjeta
//     lista exactamente sus registros nuevos como `<archivo>:<linea> (<ruta>)`
//     (y un registro ya presente en HEAD:<archivo> tampoco aparece).
//   - CA-887: con 2.000 registros sinteticos sellados sin commitear en 40
//     archivos de tarea y 10 tarjetas, `hoom board --json` termina en menos
//     de 15 s y con exit 0.
//
// Compila el binario: se omite con -short (via qcHoom). Escritos desde el spec
// y los helpers de este paquete, sin leer la implementacion. Todo
// identificador privado lleva el prefijo luv.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
)

var luvT0 = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

type luvCardJSON struct {
	Slug     string   `json:"slug"`
	Column   string   `json:"column"`
	Unsynced []string `json:"unsynced"`
}

type luvBoardJSON struct {
	Columns []struct {
		ID    string        `json:"id"`
		Cards []luvCardJSON `json:"cards"`
	} `json:"columns"`
	Warnings []string `json:"warnings"`
}

type luvRegSuelto struct {
	rel string
	raw []byte
}

func luvShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// luvCorrer ejecuta bin en dir limpiando HOOM_ROLE, HOOM_RUN, HOOM_PROVIDER,
// HOOM_TASK y HOOM_ARCHIVO_SIN_CACHE heredadas, y aplicando env (si env trae
// PATH, reemplaza el PATH heredado).
func luvCorrer(t *testing.T, bin, dir string, env map[string]string, args ...string) qcSalida {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	_, overridePath := env["PATH"]
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HOOM_ROLE=") || strings.HasPrefix(kv, "HOOM_RUN=") ||
			strings.HasPrefix(kv, "HOOM_PROVIDER=") || strings.HasPrefix(kv, "HOOM_TASK=") ||
			strings.HasPrefix(kv, "HOOM_ARCHIVO_SIN_CACHE=") {
			continue
		}
		if overridePath && strings.HasPrefix(kv, "PATH=") {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if cmd.ProcessState == nil {
		t.Fatalf("no pude ejecutar hoom %v: %v", args, err)
	}
	return qcSalida{exit: cmd.ProcessState.ExitCode(), stdout: out.String(), stderr: errb.String()}
}

// luvGitEspia instala un git de prueba primero en un directorio temporal:
// registra cada llamada (una linea con sus argumentos) y delega al git real.
// En Windows devuelve "", "" para permitir que las aserciones funcionales
// sigan corriendo.
func luvGitEspia(t *testing.T) (dir, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return "", ""
	}
	gitReal, err := exec.LookPath("git")
	if err != nil {
		t.Skip("sin git en el PATH")
	}
	if gitReal, err = filepath.Abs(gitReal); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	log = filepath.Join(dir, "llamadas.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + luvShellQuote(log) + "\nexec " + luvShellQuote(gitReal) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, log
}

func luvCorrerConEspia(t *testing.T, bin, dir, gitDir, log string, args ...string) (qcSalida, []string) {
	t.Helper()
	if gitDir == "" {
		return luvCorrer(t, bin, dir, nil, args...), nil
	}
	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		"PATH": gitDir + string(os.PathListSeparator) + os.Getenv("PATH"),
	}
	res := luvCorrer(t, bin, dir, env, args...)
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var llamadas []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) != "" {
			llamadas = append(llamadas, l)
		}
	}
	return res, llamadas
}

func luvReviewRecord(t *testing.T, slug string, idx int, extra string) luvRegSuelto {
	t.Helper()
	id := fmt.Sprintf("20261205T100000_%06x", idx)
	rec := reviewcmd.Record{
		ID:          id,
		CreatedAt:   luvT0.Add(time.Duration(idx) * time.Second),
		Task:        slug,
		Spec:        ".hoom/specs/" + slug + ".md",
		Fingerprint: "huella-" + slug + "-" + extra,
		VerdictID:   "",
		Verdict:     "green",
		Lenses:      []string{"risk"},
		Provider:    "codex",
		Writer:      "claude",
		Cross:       reviewcmd.CrossYes,
		Findings:    []string{},
		Usage:       []reviewcmd.LensUsage{},
		Runs:        []reviewcmd.LensRun{},
		Cobertura:   reviewcmd.CoberturaCompleta,
		Base:        "main",
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	return luvRegSuelto{
		rel: ".hoom/reviews/" + id + ".json",
		raw: raw,
	}
}

func luvEscribirBytes(t *testing.T, dir, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func luvOrdenarPorRutaMostrada(xs []string) {
	sort.Slice(xs, func(i, j int) bool {
		a, b := archivo.RutaMostrada(xs[i]), archivo.RutaMostrada(xs[j])
		if a != b {
			return a < b
		}
		return xs[i] < xs[j]
	})
}

func luvParseBoard(t *testing.T, ca string, s qcSalida) map[string]luvCardJSON {
	t.Helper()
	if s.exit != 0 {
		t.Fatalf("%s: hoom board --json salio %d\n%s", ca, s.exit, s.todo())
	}
	var b luvBoardJSON
	if err := json.Unmarshal([]byte(s.stdout), &b); err != nil {
		t.Fatalf("%s: hoom board --json no devolvio JSON valido: %v\n%s", ca, err, s.stdout)
	}
	cards := make(map[string]luvCardJSON)
	for _, col := range b.Columns {
		for _, c := range col.Cards {
			cards[c.Slug] = c
		}
	}
	return cards
}

// ---------------------------------------------------------------------------
// CA-884: equivalencia con y sin HOOM_ARCHIVO_SIN_CACHE=1
// ---------------------------------------------------------------------------

// CA-884: en un proyecto con archivos de tarea commiteados y sin commitear,
// los 8 comandos (`finding list --json`, `status --json`, `check --json`,
// `report --json`, `costo --json`, `board --json`, `item show <slug> --json`,
// `spec status <spec>`) dan stdout, stderr y exit identicos con y sin
// HOOM_ARCHIVO_SIN_CACHE=1 (normalizando solo `now` en `status --json`).
func TestCA884_OchoComandosIdenticosConYSinCache(t *testing.T) {
	bin := qcHoom(t)
	p := laeqProyecto(t, bin)
	dir := p.dir

	// Agregar una segunda tarjeta cerrada con su propio archivo de tarea commiteado.
	lcsItem(t, dir, "cerrada", "Cerrada historica", true)
	rvCerrada := luvReviewRecord(t, "cerrada", 9001, "hist")
	luvEscribirBytes(t, dir, ".hoom/archivo/2025/cerrada.jsonl", laeqCodificar(t, rvCerrada.rel, rvCerrada.raw, false))

	// Repartir los registros de laeq en:
	// - grupo 1: archivados y commiteados (en dos archivos de distintos anios)
	// - grupo 2: archivados sin commitear (archivo nuevo + linea agregada al commiteado)
	// - grupo 3: sueltos commiteados
	if len(p.rutas) < 9 {
		t.Fatalf("CA-884 fixture: esperaba al menos 9 registros, hubo %d", len(p.rutas))
	}
	corte1 := len(p.rutas) / 3
	corte2 := (2 * len(p.rutas)) / 3
	gComm := p.rutas[:corte1]
	gSinCommit := p.rutas[corte1:corte2]

	// Escribir archivos commiteados y borrar sus sueltos.
	var bHist, bComm bytes.Buffer
	for i, r := range gComm {
		linea := laeqCodificar(t, r, p.registros[r], i%2 == 1)
		if i%2 == 0 {
			bHist.Write(linea)
		} else {
			bComm.Write(linea)
		}
		lcsBorrar(t, dir, r)
	}
	luvEscribirBytes(t, dir, ".hoom/archivo/2025/laeq-hist.jsonl", bHist.Bytes())
	luvEscribirBytes(t, dir, ".hoom/archivo/2026/laeq-comm.jsonl", bComm.Bytes())
	lcsCommit(t, dir, "archivos de tarea y sueltos commiteados")

	// Escribir archivos sin commitear: uno nuevo + anexar una linea al ya commiteado.
	var bNuevo bytes.Buffer
	for i, r := range gSinCommit {
		linea := laeqCodificar(t, r, p.registros[r], false)
		if i == 0 {
			bComm.Write(linea)
			luvEscribirBytes(t, dir, ".hoom/archivo/2026/laeq-comm.jsonl", bComm.Bytes())
		} else {
			bNuevo.Write(linea)
		}
		lcsBorrar(t, dir, r)
	}
	luvEscribirBytes(t, dir, ".hoom/archivo/2026/laeq-sin-commit.jsonl", bNuevo.Bytes())

	// Precondiciones: hay archivos de tarea commiteados en HEAD y sin commitear.
	if headArch := lcsGitS(t, dir, "ls-tree", "-r", "--name-only", "HEAD", "--", ".hoom/archivo"); headArch == "" {
		t.Fatalf("CA-884 fixture: debe haber archivos de tarea commiteados en HEAD")
	}
	if dirtyArch := lcsGitS(t, dir, "status", "--porcelain", "--", ".hoom/archivo"); dirtyArch == "" {
		t.Fatalf("CA-884 fixture: debe haber archivos de tarea sin commitear")
	}

	// Correr los 8 comandos con cache (por defecto) y sin cache (HOOM_ARCHIVO_SIN_CACHE=1).
	for i, args := range laeqComandos {
		conCache := luvCorrer(t, bin, dir, nil, args...)
		sinCache := luvCorrer(t, bin, dir, map[string]string{"HOOM_ARCHIVO_SIN_CACHE": "1"}, args...)

		if conCache.exit == 2 || strings.TrimSpace(conCache.stdout) == "" {
			t.Fatalf("CA-884: hoom %v no devolvio salida valida: exit=%d\n%s", args, conCache.exit, conCache.todo())
		}
		gotCon, gotSin := conCache.stdout, sinCache.stdout
		if laeqEsStatusJSON(i) {
			gotCon = laeqSinReloj(gotCon)
			gotSin = laeqSinReloj(gotSin)
		}
		if conCache.exit != sinCache.exit || gotCon != gotSin || conCache.stderr != sinCache.stderr {
			t.Fatalf("CA-884: hoom %s difiere con vs sin HOOM_ARCHIVO_SIN_CACHE=1:\n--- con cache (exit %d) ---\nstdout:\n%s\nstderr:\n%s\n--- sin cache (exit %d) ---\nstdout:\n%s\nstderr:\n%s",
				strings.Join(args, " "), conCache.exit, conCache.stdout, conCache.stderr, sinCache.exit, sinCache.stdout, sinCache.stderr)
		}
	}
}

// ---------------------------------------------------------------------------
// CA-885: tablero con sellado sin commitear — llamadas a git constantes y
// unsynced exacto (incluyendo HEAD:<archivo>)
// ---------------------------------------------------------------------------

// CA-885: proyecto con 8 tarjetas, 3 de ellas con archivos de tarea sin
// commitear donde la mitad de los registros ya estan en HEAD como sueltos
// (con los mismos bytes) y la otra mitad son nuevos. `hoom board --json` lanza
// EXACTAMENTE la misma cantidad de git con 2 que con 300 registros sin
// commitear (y con 6 en las 3 tarjetas), y a lo sumo 2 mas que con 0; y el
// `unsynced` de cada tarjeta lista exactamente sus registros nuevos como
// `<archivo>:<linea> (<ruta>)` (y las otras 5 tarjetas no los listan).
func TestCA885_TableroSinCommitearGitConstanteYUnsyncedExacto(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)

	slugs := []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"}
	activas := []string{"t1", "t2", "t3"}
	for _, s := range slugs {
		lcsItem(t, dir, s, "Tarjeta "+s, true)
	}

	// Crear 150 registros sueltos commiteados en HEAD: 50 para cada una de las
	// 3 tarjetas activas (t1, t2, t3).
	const porTarjeta = 50
	sueltosHead := make(map[string][]luvRegSuelto, len(activas))
	seq := 1
	for _, s := range activas {
		for j := 0; j < porTarjeta; j++ {
			reg := luvReviewRecord(t, s, seq, "head")
			seq++
			luvEscribirBytes(t, dir, reg.rel, reg.raw)
			sueltosHead[s] = append(sueltosHead[s], reg)
		}
	}
	lcsCommit(t, dir, "ocho tarjetas y 150 registros sueltos en HEAD")
	if st := lcsStatus(t, dir); st != "" {
		t.Fatalf("CA-885 fixture: arbol limpio antes de medir: %q", st)
	}

	gitDir, log := luvGitEspia(t)

	// --- Fase 0: 0 registros sin commitear ---
	s0, ll0 := luvCorrerConEspia(t, bin, dir, gitDir, log, "board", "--json")
	cards0 := luvParseBoard(t, "CA-885 (0 sin commitear)", s0)
	if len(cards0) != len(slugs) {
		t.Fatalf("CA-885 (0): esperaba %d tarjetas, hubo %d", len(slugs), len(cards0))
	}
	for _, s := range slugs {
		if len(cards0[s].Unsynced) != 0 {
			t.Fatalf("CA-885 (0): %s debe tener unsynced vacio, fue %q", s, cards0[s].Unsynced)
		}
	}
	if gitDir != "" && len(ll0) == 0 {
		t.Fatalf("CA-885: el git espia no registro ninguna llamada en fase 0")
	}

	// --- Fase 1: 2 registros sin commitear (1 en HEAD como suelto + 1 nuevo) ---
	archT1 := ".hoom/archivo/2026/t1.jsonl"
	nuevaT1 := luvReviewRecord(t, "t1", seq, "nueva-f1")
	seq++
	lcsBorrar(t, dir, sueltosHead["t1"][0].rel)
	var buf2 bytes.Buffer
	buf2.Write(laeqCodificar(t, sueltosHead["t1"][0].rel, sueltosHead["t1"][0].raw, false))
	buf2.Write(laeqCodificar(t, nuevaT1.rel, nuevaT1.raw, false))
	luvEscribirBytes(t, dir, archT1, buf2.Bytes())

	s2, ll2 := luvCorrerConEspia(t, bin, dir, gitDir, log, "board", "--json")
	cards2 := luvParseBoard(t, "CA-885 (2 sin commitear)", s2)
	wantT1 := []string{fmt.Sprintf("%s:2 (%s)", archT1, nuevaT1.rel)}
	if !reflect.DeepEqual(cards2["t1"].Unsynced, wantT1) {
		t.Fatalf("CA-885 (2): unsynced de t1:\ngot:  %q\nwant: %q", cards2["t1"].Unsynced, wantT1)
	}
	for _, s := range slugs[1:] {
		if len(cards2[s].Unsynced) != 0 {
			t.Fatalf("CA-885 (2): %s no debe tener unsynced, fue %q", s, cards2[s].Unsynced)
		}
	}

	// --- Fase 2: 6 registros sin commitear (2 en cada una de las 3 tarjetas) ---
	want6 := map[string][]string{"t1": wantT1}
	for _, s := range []string{"t2", "t3"} {
		arch := ".hoom/archivo/2026/" + s + ".jsonl"
		nueva := luvReviewRecord(t, s, seq, "nueva-f2")
		seq++
		lcsBorrar(t, dir, sueltosHead[s][0].rel)
		var b bytes.Buffer
		b.Write(laeqCodificar(t, sueltosHead[s][0].rel, sueltosHead[s][0].raw, false))
		b.Write(laeqCodificar(t, nueva.rel, nueva.raw, false))
		luvEscribirBytes(t, dir, arch, b.Bytes())
		want6[s] = []string{fmt.Sprintf("%s:2 (%s)", arch, nueva.rel)}
	}
	s6, ll6 := luvCorrerConEspia(t, bin, dir, gitDir, log, "board", "--json")
	cards6 := luvParseBoard(t, "CA-885 (6 sin commitear)", s6)
	for _, s := range activas {
		if !reflect.DeepEqual(cards6[s].Unsynced, want6[s]) {
			t.Fatalf("CA-885 (6): unsynced de %s:\ngot:  %q\nwant: %q", s, cards6[s].Unsynced, want6[s])
		}
	}
	for _, s := range slugs[3:] {
		if len(cards6[s].Unsynced) != 0 {
			t.Fatalf("CA-885 (6): %s no debe tener unsynced, fue %q", s, cards6[s].Unsynced)
		}
	}

	// --- Fase 3: 300 registros sin commitear (100 por tarjeta en t1, t2, t3:
	// 50 ya en HEAD como sueltos + 50 nuevos, intercalados) ---
	want300 := make(map[string][]string, len(activas))
	for _, s := range activas {
		arch := ".hoom/archivo/2026/" + s + ".jsonl"
		var b bytes.Buffer
		var esperados []string
		for j := 0; j < porTarjeta; j++ {
			if j > 0 { // el indice 0 ya fue borrado en fase 1/2
				lcsBorrar(t, dir, sueltosHead[s][j].rel)
			}
			// Linea impar (2*j+1): registro ya en HEAD como suelto (mismos bytes)
			b.Write(laeqCodificar(t, sueltosHead[s][j].rel, sueltosHead[s][j].raw, false))
			// Linea par (2*j+2): registro nuevo (no esta en HEAD)
			nuevo := luvReviewRecord(t, s, seq, "nueva-f3")
			seq++
			b.Write(laeqCodificar(t, nuevo.rel, nuevo.raw, false))
			esperados = append(esperados, fmt.Sprintf("%s:%d (%s)", arch, 2*j+2, nuevo.rel))
		}
		luvOrdenarPorRutaMostrada(esperados)
		want300[s] = esperados
		luvEscribirBytes(t, dir, arch, b.Bytes())
	}

	s300, ll300 := luvCorrerConEspia(t, bin, dir, gitDir, log, "board", "--json")
	cards300 := luvParseBoard(t, "CA-885 (300 sin commitear)", s300)
	for _, s := range activas {
		if !reflect.DeepEqual(cards300[s].Unsynced, want300[s]) {
			t.Fatalf("CA-885 (300): unsynced de %s debe listar exactamente sus 50 registros nuevos:\ngot (%d):  %q\nwant (%d): %q",
				s, len(cards300[s].Unsynced), cards300[s].Unsynced, len(want300[s]), want300[s])
		}
	}
	for _, s := range slugs[3:] {
		if len(cards300[s].Unsynced) != 0 {
			t.Fatalf("CA-885 (300): la tarjeta %s no debe listar registros de otras tarjetas: %q", s, cards300[s].Unsynced)
		}
	}

	if gitDir == "" {
		t.Skip("el conteo de invocaciones a git con espia se omite en Windows")
	}
	t.Logf("CA-885: invocaciones a git: 0->%d, 2->%d, 6->%d, 300->%d", len(ll0), len(ll2), len(ll6), len(ll300))
	if len(ll2) != len(ll300) {
		t.Fatalf("CA-885: hoom board --json debe lanzar exactamente la misma cantidad de git con 2 (%d) que con 300 (%d) registros sin commitear\n--- 2 ---\n%s\n--- 300 ---\n%s",
			len(ll2), len(ll300), strings.Join(ll2, "\n"), strings.Join(ll300, "\n"))
	}
	if len(ll6) != len(ll300) {
		t.Fatalf("CA-885: hoom board --json debe lanzar la misma cantidad de git con 6 (%d) que con 300 (%d) registros sin commitear",
			len(ll6), len(ll300))
	}
	if len(ll300) > len(ll0)+2 {
		t.Fatalf("CA-885: con 300 registros sin commitear debe lanzar a lo sumo 2 git mas que con 0 (%d vs %d, limite %d)\n--- 0 ---\n%s\n--- 300 ---\n%s",
			len(ll300), len(ll0), len(ll0)+2, strings.Join(ll0, "\n"), strings.Join(ll300, "\n"))
	}
}

// CA-885 (contrato HEAD:<archivo>): un registro ya presente en HEAD:<archivo>
// (el mismo archivo de tarea ya commiteado al que se le agregaron lineas
// nuevas) no aparece en unsynced; solo aparecen las lineas nuevas (y si una
// linea existente cambia sus bytes respecto a HEAD:<archivo>, si aparece).
func TestCA885_RegistroYaEnHeadDelArchivoDeTareaNoApareceEnUnsynced(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)

	slugs := []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7", "t8"}
	for _, s := range slugs {
		lcsItem(t, dir, s, "Tarjeta "+s, true)
	}

	const archT1 = ".hoom/archivo/2026/t1.jsonl"
	viejo1 := luvReviewRecord(t, "t1", 1, "viejo1")
	viejo2 := luvReviewRecord(t, "t1", 2, "viejo2")
	sueltoHead := luvReviewRecord(t, "t1", 3, "suelto-head")
	nueva := luvReviewRecord(t, "t1", 4, "nueva-sin-commit")

	// Commitear t1.jsonl con viejo1 y viejo2 (solo archivados en HEAD) mas sueltoHead suelto en HEAD.
	var comm bytes.Buffer
	comm.Write(laeqCodificar(t, viejo1.rel, viejo1.raw, false))
	comm.Write(laeqCodificar(t, viejo2.rel, viejo2.raw, false))
	luvEscribirBytes(t, dir, archT1, comm.Bytes())
	luvEscribirBytes(t, dir, sueltoHead.rel, sueltoHead.raw)
	lcsCommit(t, dir, "t1.jsonl commiteado y un suelto en HEAD")

	// Sin cambios: todos los unsynced vacios.
	cards0 := luvParseBoard(t, "CA-885 HEAD:<archivo> limpio", luvCorrer(t, bin, dir, nil, "board", "--json"))
	for _, s := range slugs {
		if len(cards0[s].Unsynced) != 0 {
			t.Fatalf("CA-885 HEAD:<archivo> limpio: %s unsynced=%q", s, cards0[s].Unsynced)
		}
	}

	// Agregar sin commitear al mismo archivo t1.jsonl:
	// - linea 3: sueltoHead (ya en HEAD:<ruta> con los mismos bytes) y borrar su suelto
	// - linea 4: nueva (no esta en HEAD)
	lcsBorrar(t, dir, sueltoHead.rel)
	var anexado bytes.Buffer
	anexado.Write(comm.Bytes())
	anexado.Write(laeqCodificar(t, sueltoHead.rel, sueltoHead.raw, false))
	anexado.Write(laeqCodificar(t, nueva.rel, nueva.raw, false))
	luvEscribirBytes(t, dir, archT1, anexado.Bytes())

	cards1 := luvParseBoard(t, "CA-885 HEAD:<archivo> anexado", luvCorrer(t, bin, dir, nil, "board", "--json"))
	want1 := []string{fmt.Sprintf("%s:4 (%s)", archT1, nueva.rel)}
	if !reflect.DeepEqual(cards1["t1"].Unsynced, want1) {
		t.Fatalf("CA-885: los registros ya en HEAD:<archivo> y HEAD:<ruta> no aparecen en unsynced, solo los nuevos:\ngot:  %q\nwant: %q",
			cards1["t1"].Unsynced, want1)
	}
	for _, s := range slugs[1:] {
		if len(cards1[s].Unsynced) != 0 {
			t.Fatalf("CA-885: %s no debe tener unsynced: %q", s, cards1[s].Unsynced)
		}
	}

	// Caso hostil: cambiar los bytes de la linea 1 (viejo1) respecto a
	// HEAD:<archivo> hace que si aparezca en unsynced junto a la linea 4.
	viejo1Mod := luvReviewRecord(t, "t1", 1, "viejo1-modificado")
	if viejo1Mod.rel != viejo1.rel || bytes.Equal(viejo1Mod.raw, viejo1.raw) {
		t.Fatalf("fixture: viejo1Mod debe tener misma ruta y distintos bytes")
	}
	var editado bytes.Buffer
	editado.Write(laeqCodificar(t, viejo1Mod.rel, viejo1Mod.raw, false))
	editado.Write(laeqCodificar(t, viejo2.rel, viejo2.raw, false))
	editado.Write(laeqCodificar(t, sueltoHead.rel, sueltoHead.raw, false))
	editado.Write(laeqCodificar(t, nueva.rel, nueva.raw, false))
	luvEscribirBytes(t, dir, archT1, editado.Bytes())

	cards2 := luvParseBoard(t, "CA-885 HEAD:<archivo> linea modificada", luvCorrer(t, bin, dir, nil, "board", "--json"))
	want2 := []string{
		fmt.Sprintf("%s:1 (%s)", archT1, viejo1.rel),
		fmt.Sprintf("%s:4 (%s)", archT1, nueva.rel),
	}
	luvOrdenarPorRutaMostrada(want2)
	if !reflect.DeepEqual(cards2["t1"].Unsynced, want2) {
		t.Fatalf("CA-885: una linea modificada respecto a HEAD:<archivo> si debe aparecer en unsynced:\ngot:  %q\nwant: %q",
			cards2["t1"].Unsynced, want2)
	}
}

// ---------------------------------------------------------------------------
// CA-887: 2.000 registros sinteticos sellados sin commitear < 15 s
// ---------------------------------------------------------------------------

// CA-887: proyecto sintetico con 2.000 registros sellados sin commitear
// repartidos en 40 archivos de tarea y 10 tarjetas; `hoom board --json`
// termina en menos de 15 s y con exit 0.
func TestCA887_DosMilRegistrosSinCommitearTerminanEnMenosDe15s(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)

	const (
		numTarjetas      = 10
		archivosPorTarj  = 4  // 10 * 4 = 40 archivos de tarea
		registrosPorArch = 50 // 40 * 50 = 2.000 registros
		tope             = 15 * time.Second
	)

	var slugs []string
	type planArchivo struct {
		rel  string
		regs []luvRegSuelto
	}
	planes := make([]planArchivo, 0, numTarjetas*archivosPorTarj)

	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "reviews"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "archivo", "2026"), 0o755); err != nil {
		t.Fatal(err)
	}

	seq := 1
	for i := 1; i <= numTarjetas; i++ {
		slug := fmt.Sprintf("t%02d", i)
		slugs = append(slugs, slug)
		lcsItem(t, dir, slug, "Tarjeta "+slug, true)
		for a := 1; a <= archivosPorTarj; a++ {
			plan := planArchivo{
				rel:  fmt.Sprintf(".hoom/archivo/2026/%s-%d.jsonl", slug, a),
				regs: make([]luvRegSuelto, 0, registrosPorArch),
			}
			for r := 0; r < registrosPorArch; r++ {
				reg := luvReviewRecord(t, slug, seq, "ca887")
				seq++
				if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(reg.rel)), reg.raw, 0o644); err != nil {
					t.Fatal(err)
				}
				plan.regs = append(plan.regs, reg)
			}
			planes = append(planes, plan)
		}
	}
	if len(planes) != 40 || seq-1 != 2000 {
		t.Fatalf("CA-887 fixture: esperaba 40 archivos y 2000 registros, arme %d y %d", len(planes), seq-1)
	}

	// Un unico commit para los 10 items y los 2.000 sueltos.
	lcsCommit(t, dir, "10 tarjetas y 2000 registros sueltos")

	// Borrar los 2.000 sueltos y escribir los 40 archivos de tarea (sin commitear).
	for _, plan := range planes {
		var buf bytes.Buffer
		for _, reg := range plan.regs {
			if err := os.Remove(filepath.Join(dir, filepath.FromSlash(reg.rel))); err != nil {
				t.Fatal(err)
			}
			buf.Write(laeqCodificar(t, reg.rel, reg.raw, false))
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(plan.rel)), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	inicio := time.Now()
	res := luvCorrer(t, bin, dir, nil, "board", "--json")
	dur := time.Since(inicio)

	t.Logf("CA-887: hoom board --json con 2000 registros en 40 archivos y 10 tarjetas tardo %s", dur)
	if res.exit != 0 {
		t.Fatalf("CA-887: hoom board --json debe salir con 0, salio %d (en %s)\n%s", res.exit, dur, res.todo())
	}
	if dur >= tope {
		t.Fatalf("CA-887: hoom board --json tardo %s, debe terminar en menos de %s", dur, tope)
	}

	// Comprobar ademas que el JSON es valido, trae las 10 tarjetas y que
	// git cat-file --batch resolvio los 2.000 registros sin fallar ni dejarlos
	// en unsynced.
	cards := luvParseBoard(t, "CA-887", res)
	if len(cards) != numTarjetas {
		t.Fatalf("CA-887: esperaba %d tarjetas en el tablero, hubo %d", numTarjetas, len(cards))
	}
	for _, slug := range slugs {
		c, ok := cards[slug]
		if !ok {
			t.Fatalf("CA-887: falta la tarjeta %s en el tablero", slug)
		}
		if len(c.Unsynced) != 0 {
			t.Fatalf("CA-887: los 2000 registros ya estaban en HEAD como sueltos (mismos bytes), %s no debe listar unsynced (%d): %q",
				slug, len(c.Unsynced), c.Unsynced[:min(5, len(c.Unsynced))])
		}
	}
}
