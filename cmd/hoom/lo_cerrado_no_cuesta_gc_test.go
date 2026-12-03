// Tests adversariales del spec .hoom/specs/lo-cerrado-no-cuesta.md sobre
// `hoom gc [--borrar] [--dias <n>] [dir]` (CA-825..CA-831, CA-836), contra el
// BINARIO real. Escritos desde el spec, sin leer la implementacion.
//
// Lo que se fija:
//   - sin --borrar no cambia nada y lista con el formato exacto;
//   - con --borrar borra solo la narracion .jsonl de un run terminado (status
//     distinto de running) hace mas de --dias dias, cuyo meta se lee, y deja
//     el meta;
//   - lo ajeno de .hoom/cache se lista con tamano y fecha y nunca se borra;
//   - --dias invalido falla con el texto exacto sin borrar;
//   - los enlaces simbolicos no se siguen;
//   - un .jsonl que no se puede borrar da el error, sigue y sale con 1;
//   - hoom costo y hoom status no cambian despues de borrar.
//
// Todo identificador de este archivo lleva el prefijo lcg.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/runcmd"
)

const (
	lcgErrDias     = "hoom gc: --dias tiene que ser un entero mayor que 0"
	lcgAccion      = "  Accion: hoom gc --borrar"
	lcgAjenoAviso  = "  Lo ajeno no lo escribio hoom: borralo tu si ya no sirve"
	lcgUso         = "hoom gc [--borrar] [--dias <n>] [dir]"
	lcgDia         = 24 * time.Hour
	lcgFlagDescono = "hoom gc: flag desconocido: --bogus"
)

var lcgSeq int

// lcgEnDia devuelve un instante del dia que esta n dias antes de hoy (n
// negativo: en el futuro) cuya fecha es la misma en la zona local y en UTC,
// para que la fecha que imprime gc no dependa de en cual de las dos la
// escribe.
func lcgEnDia(n int) time.Time {
	d := time.Now().Add(-time.Duration(n) * lcgDia)
	for h := 0; h < 24; h++ {
		c := time.Date(d.Year(), d.Month(), d.Day(), h, 30, 0, 0, time.Local)
		if c.UTC().Format("2006-01-02") == c.Format("2006-01-02") {
			return c
		}
	}
	return time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, time.Local)
}

func lcgFecha(t time.Time) string { return t.Format("2006-01-02") }

// lcgID es un id de run con la forma <AAAAMMDD>T<HHMMSS>_<hex>, en UTC.
func lcgID(ini time.Time) string {
	lcgSeq++
	return fmt.Sprintf("%s_%06x", ini.UTC().Format("20060102T150405"), 0xa00000+lcgSeq)
}

// lcgMeta escribe en dir/.hoom/runs el meta del run id.
func lcgMeta(t *testing.T, dir, id, task, status string, ini, fin time.Time, costo *float64) {
	t.Helper()
	m := runcmd.Meta{ID: id, Provider: "claude", Role: "writer", Task: task, Dir: dir, CreatedAt: ini, Status: status, EndedAt: fin}
	if costo != nil {
		m.Usage = &providers.Usage{InputTokens: 100, OutputTokens: 10, CostUSD: costo, Turns: 1}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	lcgArchivo(t, filepath.Join(dir, ".hoom", "runs", id+".meta.json"), raw)
}

// lcgNarracion escribe dir/.hoom/runs/<id>.jsonl con exactamente n bytes.
func lcgNarracion(t *testing.T, dir, id string, n int) string {
	t.Helper()
	p := filepath.Join(dir, ".hoom", "runs", id+".jsonl")
	lcgArchivo(t, p, lcgBytes(n))
	return p
}

func lcgBytes(n int) []byte {
	b := []byte(strings.Repeat("{\"kind\":\"text\",\"detail\":\"x\"}\n", n/29+1))
	return b[:n]
}

func lcgArchivo(t *testing.T, p string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// lcgRunViejo deja un run terminado (done) hace dias dias con su narracion
// de n bytes; devuelve el id y la fecha en que termino.
func lcgRunViejo(t *testing.T, dir, status string, dias, n int) (string, time.Time) {
	t.Helper()
	fin := lcgEnDia(dias)
	ini := fin.Add(-20 * time.Minute)
	id := lcgID(ini)
	lcgMeta(t, dir, id, "alfa", status, ini, fin, nil)
	lcgNarracion(t, dir, id, n)
	return id, fin
}

// lcgFoto es el contenido de todo dir (sin .git): ruta -> sha256, "dir" o
// "link <destino>". No sigue enlaces.
func lcgFoto(t *testing.T, dir string) map[string]string {
	t.Helper()
	foto := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			foto[rel+"/"] = "dir"
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			dest, _ := os.Readlink(p)
			foto[rel] = "link " + dest
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		h := sha256.Sum256(raw)
		foto[rel] = hex.EncodeToString(h[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return foto
}

func lcgDiferencia(a, b map[string]string) []string {
	var out []string
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func lcgExiste(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func lcgLineas(s string) []string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// lcgHoomEscribe deja en dir/.hoom/cache lo que hoom escribe (no es ajeno) y
// lo que nunca se toca fuera de runs y cache.
func lcgHoomEscribe(t *testing.T, dir string) {
	t.Helper()
	h := filepath.Join(dir, ".hoom")
	lcgArchivo(t, filepath.Join(h, "cache", "locks", "kernel.lock"), []byte("pid 1\n"))
	lcgArchivo(t, filepath.Join(h, "cache", "verify-live.jsonl"), []byte("{\"kind\":\"gate\"}\n"))
	lcgArchivo(t, filepath.Join(h, "cache", "cockpit-precios.kdl"), []byte("layout {}\n"))
	lcgArchivo(t, filepath.Join(h, "cache", "tablero", "estado.json"), []byte("{}\n"))
	lcgArchivo(t, filepath.Join(h, "envelopes", "20261001T100000_e00001.json"), []byte("{\"trasplantados\":[]}\n"))
	lcgArchivo(t, filepath.Join(h, "isolated", "test-writer_x", "nota.txt"), []byte("ciego\n"))
}

// lcgAjeno escribe un archivo ajeno de n bytes en .hoom/cache/<nombre> con
// la fecha de modificacion mod.
func lcgAjeno(t *testing.T, dir, nombre string, n int, mod time.Time) string {
	t.Helper()
	p := filepath.Join(dir, ".hoom", "cache", nombre)
	lcgArchivo(t, p, lcgBytes(n))
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
	return p
}

// lcgFixture arma el proyecto de CA-825/826: dos narraciones para borrar
// (done de 812 B y error de 1536 B, terminados hace 40 y 45 dias), las que
// se quedan (en curso, en curso con un ended_at viejo, dentro del plazo,
// ended_at en el futuro, sin meta, meta ilegible, 29 dias) y dos ajenos (5000 B
// y 300 B).
type lcgFix struct {
	dir                       string
	done, errd                string
	finDone, finErr           time.Time
	quedan                    []string // ids cuya narracion se queda
	modBak, modNotas          time.Time
	bak, notas                string
	envelope, isolated, locks string
}

func lcgFixture(t *testing.T) *lcgFix {
	t.Helper()
	f := &lcgFix{dir: vdtRepo(t, "")}
	d := f.dir
	f.done, f.finDone = lcgRunViejo(t, d, runcmd.StatusDone, 40, 812)
	f.errd, f.finErr = lcgRunViejo(t, d, runcmd.StatusError, 45, 1536)

	// en curso desde hace 60 dias, sin ended_at
	ini := lcgEnDia(60)
	enCurso := lcgID(ini)
	lcgMeta(t, d, enCurso, "alfa", runcmd.StatusRunning, ini, time.Time{}, nil)
	lcgNarracion(t, d, enCurso, 700)
	// en curso con un ended_at viejo: el status manda
	ini = lcgEnDia(70)
	raro := lcgID(ini)
	lcgMeta(t, d, raro, "alfa", runcmd.StatusRunning, ini, ini.Add(time.Hour), nil)
	lcgNarracion(t, d, raro, 701)
	// dentro del plazo
	reciente, _ := lcgRunViejo(t, d, runcmd.StatusDone, 2, 702)
	casi, _ := lcgRunViejo(t, d, runcmd.StatusDone, 29, 703)
	// ended_at en el futuro
	fut := time.Now().Add(5 * lcgDia)
	ini = lcgEnDia(50)
	futuro := lcgID(ini)
	lcgMeta(t, d, futuro, "alfa", runcmd.StatusDone, ini, fut, nil)
	lcgNarracion(t, d, futuro, 704)
	// sin meta
	sinMeta := lcgID(lcgEnDia(80))
	lcgNarracion(t, d, sinMeta, 705)
	// meta ilegible
	ilegible := lcgID(lcgEnDia(90))
	lcgArchivo(t, filepath.Join(d, ".hoom", "runs", ilegible+".meta.json"), []byte("{basura"))
	lcgNarracion(t, d, ilegible, 706)
	f.quedan = []string{enCurso, raro, reciente, casi, futuro, sinMeta, ilegible}

	lcgHoomEscribe(t, d)
	f.envelope = filepath.Join(d, ".hoom", "envelopes", "20261001T100000_e00001.json")
	f.isolated = filepath.Join(d, ".hoom", "isolated", "test-writer_x", "nota.txt")
	f.locks = filepath.Join(d, ".hoom", "cache", "locks", "kernel.lock")
	// un run viejo dentro de un worktree: gc del proyecto no lo toca
	wtID := lcgID(lcgEnDia(100))
	wtDir := filepath.Join(d, ".hoom", "worktrees", "precios")
	lcgMeta(t, wtDir, wtID, "precios", runcmd.StatusDone, lcgEnDia(100), lcgEnDia(100).Add(time.Minute), nil)
	lcgNarracion(t, wtDir, wtID, 707)

	f.modBak, f.modNotas = lcgEnDia(50), lcgEnDia(12)
	f.bak = lcgAjeno(t, d, "binario.bak", 5000, f.modBak)
	f.notas = lcgAjeno(t, d, "notas.txt", 300, f.modNotas)
	return f
}

// lcgEsperado son las lineas exactas de hoom gc sobre lcgFixture con la
// palabra dada ("borraria" o "borrado").
func (f *lcgFix) entradas(palabra string) []string {
	type e struct{ ruta, linea string }
	es := []e{
		{".hoom/cache/binario.bak", "ajeno     .hoom/cache/binario.bak  4.9K  " + lcgFecha(f.modBak)},
		{".hoom/cache/notas.txt", "ajeno     .hoom/cache/notas.txt  300B  " + lcgFecha(f.modNotas)},
		{".hoom/runs/" + f.done + ".jsonl", palabra + "  .hoom/runs/" + f.done + ".jsonl  812B  (run terminado el " + lcgFecha(f.finDone) + ")"},
		{".hoom/runs/" + f.errd + ".jsonl", palabra + "  .hoom/runs/" + f.errd + ".jsonl  1.5K  (run terminado el " + lcgFecha(f.finErr) + ")"},
	}
	sort.Slice(es, func(i, j int) bool { return es[i].ruta < es[j].ruta })
	var out []string
	for _, x := range es {
		out = append(out, x.linea)
	}
	return out
}

// CA-825: hoom gc sin --borrar, con runs viejos y ajenos en .hoom/cache, deja
// el arbol igual byte por byte, imprime cada linea ordenada por ruta, el
// total y las dos lineas finales con el formato exacto, y sale con 0.
func TestCA825_GcSinBorrarListaConElFormatoExactoYNoCambiaNada(t *testing.T) {
	bin := qcHoom(t)
	f := lcgFixture(t)
	antes := lcgFoto(t, f.dir)
	s := qcCorrer(t, bin, f.dir, qcSinCorrida, "gc")
	if s.exit != 0 {
		t.Fatalf("CA-825: hoom gc sale con 0: %d\n%s", s.exit, s.todo())
	}
	if d := lcgDiferencia(antes, lcgFoto(t, f.dir)); len(d) != 0 {
		t.Fatalf("CA-825: hoom gc sin --borrar deja el arbol igual byte por byte; cambio %v\n%s", d, s.todo())
	}
	quiero := append(f.entradas("borraria"),
		"total: 2 para borrar (2.3K), 2 ajenos (5.2K)",
		lcgAccion,
		lcgAjenoAviso)
	if got := lcgLineas(s.stdout); strings.Join(got, "\n") != strings.Join(quiero, "\n") {
		t.Fatalf("CA-825: la salida de hoom gc es exactamente:\n%s\n--- fue ---\n%s\n--- stderr ---\n%s",
			strings.Join(quiero, "\n"), s.stdout, s.stderr)
	}
}

// CA-825: el operando [dir] es el proyecto: hoom gc <dir> desde otro lado
// imprime lo mismo que hoom gc dentro de dir, y tampoco cambia nada.
func TestCA825_GcConDirEsElMismoListado(t *testing.T) {
	bin := qcHoom(t)
	f := lcgFixture(t)
	antes := lcgFoto(t, f.dir)
	adentro := qcCorrer(t, bin, f.dir, qcSinCorrida, "gc")
	afuera := qcCorrer(t, bin, t.TempDir(), qcSinCorrida, "gc", f.dir)
	if adentro.exit != 0 || afuera.exit != 0 || adentro.stdout != afuera.stdout {
		t.Fatalf("CA-825: hoom gc <dir> es hoom gc en dir:\n--- adentro (%d) ---\n%s\n--- afuera (%d) ---\n%s",
			adentro.exit, adentro.todo(), afuera.exit, afuera.todo())
	}
	if d := lcgDiferencia(antes, lcgFoto(t, f.dir)); len(d) != 0 {
		t.Fatalf("CA-825: hoom gc <dir> sin --borrar no cambia nada; cambio %v", d)
	}
}

// CA-825: sin nada para borrar ni ajeno, solo la linea del total (sin la
// linea de accion ni la de lo ajeno); con ajenos y nada para borrar, la de lo
// ajeno pero no la de accion.
func TestCA825_LasLineasFinalesSalenSoloCuandoCorresponden(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	lcgHoomEscribe(t, dir)
	reciente, _ := lcgRunViejo(t, dir, runcmd.StatusDone, 3, 500)
	s := qcCorrer(t, bin, dir, qcSinCorrida, "gc")
	if got := lcgLineas(s.stdout); s.exit != 0 || len(got) != 1 || got[0] != "total: 0 para borrar (0B), 0 ajenos (0B)" {
		t.Fatalf("CA-825: sin nada que borrar ni ajeno, solo %q y exit 0: %d\n%s", "total: 0 para borrar (0B), 0 ajenos (0B)", s.exit, s.todo())
	}
	if strings.Contains(s.stdout, reciente) {
		t.Fatalf("CA-825: un run dentro del plazo no se lista: %s", s.stdout)
	}
	mod := lcgEnDia(5)
	lcgAjeno(t, dir, "semgrep-respaldo.tar", 812, mod)
	s = qcCorrer(t, bin, dir, qcSinCorrida, "gc")
	quiero := []string{
		"ajeno     .hoom/cache/semgrep-respaldo.tar  812B  " + lcgFecha(mod),
		"total: 0 para borrar (0B), 1 ajenos (812B)",
		lcgAjenoAviso,
	}
	if got := lcgLineas(s.stdout); s.exit != 0 || strings.Join(got, "\n") != strings.Join(quiero, "\n") {
		t.Fatalf("CA-825: con solo ajenos, sin linea de accion:\n%s\n--- fue (%d) ---\n%s", strings.Join(quiero, "\n"), s.exit, s.todo())
	}
}

// CA-826: hoom gc --borrar borra la narracion de cada run terminado hace mas
// de 30 dias (done y error) y deja su .meta.json; deja el run en curso (con y
// sin ended_at), el terminado dentro del plazo, el de ended_at en el futuro,
// el sin meta y el de meta ilegible; deja .hoom/envelopes, .hoom/worktrees
// (con un run viejo adentro), .hoom/isolated, .hoom/cache/locks/,
// verify-live.jsonl, lo que hoom escribe en cache y lo ajeno. Imprime
// "borrado", sin linea de accion, y sale con 0.
func TestCA826_GcBorrarBorraSoloLasNarracionesViejasTerminadas(t *testing.T) {
	bin := qcHoom(t)
	f := lcgFixture(t)
	antes := lcgFoto(t, f.dir)
	s := qcCorrer(t, bin, f.dir, qcSinCorrida, "gc", "--borrar")
	if s.exit != 0 {
		t.Fatalf("CA-826: hoom gc --borrar sale con 0: %d\n%s", s.exit, s.todo())
	}
	runs := filepath.Join(f.dir, ".hoom", "runs")
	borradas := map[string]bool{}
	for _, id := range []string{f.done, f.errd} {
		rel := filepath.Join(".hoom", "runs", id+".jsonl")
		borradas[rel] = true
		if lcgExiste(filepath.Join(runs, id+".jsonl")) {
			t.Fatalf("CA-826: la narracion del run terminado hace mas de 30 dias se borra: %s\n%s", id, s.todo())
		}
		if !lcgExiste(filepath.Join(runs, id+".meta.json")) {
			t.Fatalf("CA-826: el .meta.json del run %s queda (es el costo de hoom costo)", id)
		}
	}
	despues := lcgFoto(t, f.dir)
	for _, k := range lcgDiferencia(antes, despues) {
		if !borradas[k] {
			t.Fatalf("CA-826: hoom gc --borrar solo borra las dos narraciones viejas; tambien cambio %s\n%s", k, s.todo())
		}
	}
	for _, id := range f.quedan {
		if !lcgExiste(filepath.Join(runs, id+".jsonl")) {
			t.Fatalf("CA-826: la narracion de %s se queda", id)
		}
	}
	for _, p := range []string{f.envelope, f.isolated, f.locks, f.bak, f.notas,
		filepath.Join(f.dir, ".hoom", "cache", "verify-live.jsonl")} {
		if !lcgExiste(p) {
			t.Fatalf("CA-826: hoom gc --borrar no toca %s", p)
		}
	}
	quiero := append(f.entradas("borrado"), "total: 2 para borrar (2.3K), 2 ajenos (5.2K)", lcgAjenoAviso)
	got := lcgLineas(s.stdout)
	if strings.Contains(s.stdout, "Accion:") {
		t.Fatalf("CA-826: con --borrar no hay linea de accion:\n%s", s.stdout)
	}
	if len(got) != len(quiero) {
		t.Fatalf("CA-826: con --borrar la salida es:\n%s\n--- fue ---\n%s", strings.Join(quiero, "\n"), s.stdout)
	}
	for i := range got {
		if strings.HasPrefix(quiero[i], "borrado") {
			// la palabra es borrado; el ancho de la columna no lo fija el spec
			re := regexp.MustCompile(`^borrado +` + regexp.QuoteMeta(strings.TrimLeft(strings.TrimPrefix(quiero[i], "borrado"), " ")) + `$`)
			if !re.MatchString(got[i]) {
				t.Fatalf("CA-826: linea %d: quiero %q, fue %q\n%s", i, quiero[i], got[i], s.stdout)
			}
			continue
		}
		if got[i] != quiero[i] {
			t.Fatalf("CA-826: linea %d: quiero %q, fue %q\n%s", i, quiero[i], got[i], s.stdout)
		}
	}
	// otra vez: ya no hay nada para borrar
	s = qcCorrer(t, bin, f.dir, qcSinCorrida, "gc", "--borrar")
	if s.exit != 0 || !strings.Contains(s.stdout, "total: 0 para borrar (0B), 2 ajenos (5.2K)") {
		t.Fatalf("CA-826: una segunda pasada no encuentra nada para borrar: %d\n%s", s.exit, s.todo())
	}
}

// CA-826 (caso limite): hoom gc en un worktree de tarea actua sobre el .hoom/
// de ese arbol: lista y borra su run viejo, y no el del proyecto; y el gc del
// proyecto no toca el .hoom/ del worktree.
func TestCA826_GcEnUnWorktreeActuaSobreSuArbol(t *testing.T) {
	bin := qcHoom(t)
	root := vdtRepo(t, "")
	wt := filepath.Join(root, ".hoom", "worktrees", "precios")
	qcGit(t, root, "worktree", "add", "-q", "-b", "hoom/precios", wt, "main")
	enRaiz, _ := lcgRunViejo(t, root, runcmd.StatusDone, 40, 600)
	enWT, _ := lcgRunViejo(t, wt, runcmd.StatusDone, 40, 601)

	s := qcCorrer(t, bin, wt, qcSinCorrida, "gc")
	if s.exit != 0 || !strings.Contains(s.stdout, ".hoom/runs/"+enWT+".jsonl") || strings.Contains(s.stdout, enRaiz) {
		t.Fatalf("CA-826: hoom gc en el worktree lista su run (%s) y no el del proyecto (%s): %d\n%s", enWT, enRaiz, s.exit, s.todo())
	}
	s = qcCorrer(t, bin, root, qcSinCorrida, "gc", "--borrar")
	if s.exit != 0 || strings.Contains(s.stdout, enWT) {
		t.Fatalf("CA-826: hoom gc --borrar en el proyecto no mira el worktree: %d\n%s", s.exit, s.todo())
	}
	if !lcgExiste(filepath.Join(wt, ".hoom", "runs", enWT+".jsonl")) {
		t.Fatalf("CA-826: hoom gc --borrar del proyecto no toca .hoom/worktrees")
	}
	if lcgExiste(filepath.Join(root, ".hoom", "runs", enRaiz+".jsonl")) {
		t.Fatalf("CA-826: hoom gc --borrar del proyecto borra su run viejo\n%s", s.todo())
	}
	s = qcCorrer(t, bin, wt, qcSinCorrida, "gc", "--borrar")
	if s.exit != 0 || lcgExiste(filepath.Join(wt, ".hoom", "runs", enWT+".jsonl")) ||
		!lcgExiste(filepath.Join(wt, ".hoom", "runs", enWT+".meta.json")) {
		t.Fatalf("CA-826: hoom gc --borrar en el worktree borra la narracion de su run y deja el meta: %d\n%s", s.exit, s.todo())
	}
}

// CA-827: lo ajeno de .hoom/cache (un directorio como semgrep, que escribe el
// gate del proyecto, y archivos sueltos) sale con su tamano y su fecha de
// modificacion, y ni hoom gc ni hoom gc --borrar lo borran. Lo que hoom
// escribe en cache (locks/, verify-live.jsonl, cockpit-*.kdl, tablero/) no
// es ajeno.
func TestCA827_LoAjenoSeListaYNoSeBorra(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	lcgHoomEscribe(t, dir)
	sem := filepath.Join(dir, ".hoom", "cache", "semgrep")
	lcgArchivo(t, filepath.Join(sem, "reglas.yml"), lcgBytes(2000))
	lcgArchivo(t, filepath.Join(sem, "sub", "resultado.json"), lcgBytes(1000))
	modSem := lcgEnDia(20)
	if err := os.Chtimes(sem, modSem, modSem); err != nil {
		t.Fatal(err)
	}
	modBak := lcgEnDia(200)
	lcgAjeno(t, dir, "hoom.v0.15.bak", 1536, modBak)
	lcgRunViejo(t, dir, runcmd.StatusDone, 40, 100)
	antes := lcgFoto(t, dir)

	s := qcCorrer(t, bin, dir, qcSinCorrida, "gc")
	if s.exit != 0 {
		t.Fatalf("CA-827: hoom gc sale con 0: %d\n%s", s.exit, s.todo())
	}
	reSem := regexp.MustCompile(`(?m)^ajeno     \.hoom/cache/semgrep/?  [0-9]+(\.[0-9])?[BKMG]  ` + lcgFecha(modSem) + `$`)
	if !reSem.MatchString(s.stdout) {
		t.Fatalf("CA-827: el directorio semgrep sale como ajeno con su tamano y su fecha %s:\n%s", lcgFecha(modSem), s.stdout)
	}
	if !strings.Contains(s.stdout, "ajeno     .hoom/cache/hoom.v0.15.bak  1.5K  "+lcgFecha(modBak)+"\n") {
		t.Fatalf("CA-827: el archivo ajeno sale con 1.5K y su fecha %s:\n%s", lcgFecha(modBak), s.stdout)
	}
	for _, nombre := range []string{"locks", "verify-live.jsonl", "cockpit-precios.kdl", "tablero"} {
		if strings.Contains(s.stdout, ".hoom/cache/"+nombre) {
			t.Fatalf("CA-827: %s lo escribe hoom: no es ajeno:\n%s", nombre, s.stdout)
		}
	}
	if !strings.Contains(s.stdout, ", 2 ajenos (") || !strings.Contains(s.stdout, lcgAjenoAviso+"\n") {
		t.Fatalf("CA-827: el total cuenta 2 ajenos y sale la linea de lo ajeno:\n%s", s.stdout)
	}
	if d := lcgDiferencia(antes, lcgFoto(t, dir)); len(d) != 0 {
		t.Fatalf("CA-827: hoom gc no borra lo ajeno; cambio %v", d)
	}
	s = qcCorrer(t, bin, dir, qcSinCorrida, "gc", "--borrar")
	if s.exit != 0 {
		t.Fatalf("CA-827: hoom gc --borrar sale con 0: %d\n%s", s.exit, s.todo())
	}
	despues := lcgFoto(t, dir)
	for k, v := range antes {
		if strings.HasPrefix(k, filepath.Join(".hoom", "cache")) && despues[k] != v {
			t.Fatalf("CA-827: hoom gc --borrar nunca borra ni cambia lo de .hoom/cache: %s\n%s", k, s.todo())
		}
	}
	if !reSem.MatchString(s.stdout) {
		t.Fatalf("CA-827: con --borrar lo ajeno se sigue listando como ajeno:\n%s", s.stdout)
	}
}

// CA-828: --dias 0, --dias -3, --dias x (y 1.5) fallan con el texto exacto,
// sin borrar nada, con y sin --borrar; un flag desconocido falla como en los
// demas verbos (exit 2, "hoom gc: flag desconocido: --bogus").
func TestCA828_DiasInvalidoYFlagDesconocidoFallanSinBorrar(t *testing.T) {
	bin := qcHoom(t)
	f := lcgFixture(t)
	antes := lcgFoto(t, f.dir)
	for _, v := range []string{"0", "-3", "x", "1.5", ""} {
		for _, args := range [][]string{{"gc", "--dias", v}, {"gc", "--borrar", "--dias", v}, {"gc", "--dias=" + v, "--borrar"}} {
			s := qcCorrer(t, bin, f.dir, qcSinCorrida, args...)
			if s.exit == 0 || !strings.Contains(s.stderr, lcgErrDias) {
				t.Fatalf("CA-828: hoom %q falla con %q en stderr: %d\n%s", args, lcgErrDias, s.exit, s.todo())
			}
			if strings.Contains(s.stdout, "borrado") {
				t.Fatalf("CA-828: hoom %q no borra nada:\n%s", args, s.stdout)
			}
			if d := lcgDiferencia(antes, lcgFoto(t, f.dir)); len(d) != 0 {
				t.Fatalf("CA-828: hoom %q no borra nada; cambio %v", args, d)
			}
		}
	}
	for _, args := range [][]string{{"gc", "--bogus"}, {"gc", "--borrar", "--bogus"}, {"gc", "--bogus", "--borrar"}} {
		s := qcCorrer(t, bin, f.dir, qcSinCorrida, args...)
		if s.exit != 2 || !strings.Contains(s.stderr, lcgFlagDescono) {
			t.Fatalf("CA-828: hoom %q es un error de uso (exit 2) con %q: %d\n%s", args, lcgFlagDescono, s.exit, s.todo())
		}
		if d := lcgDiferencia(antes, lcgFoto(t, f.dir)); len(d) != 0 {
			t.Fatalf("CA-828: hoom %q no borra nada; cambio %v", args, d)
		}
	}
	// dos operandos: tambien un error de uso, sin borrar
	if s := qcCorrer(t, bin, f.dir, qcSinCorrida, "gc", "--borrar", f.dir, f.dir); s.exit != 2 {
		t.Fatalf("CA-828: hoom gc con dos operandos es un error de uso (exit 2): %d\n%s", s.exit, s.todo())
	}
	if d := lcgDiferencia(antes, lcgFoto(t, f.dir)); len(d) != 0 {
		t.Fatalf("CA-828: un pedido rechazado no borra nada; cambio %v", d)
	}
}

// CA-828: --dias 7 cambia el plazo: un run terminado hace 10 dias se lista y
// se borra con --dias 7 y no con el plazo por defecto (30); uno de hace 3
// dias se queda.
func TestCA828_DiasCambiaElPlazo(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	diez, fin := lcgRunViejo(t, dir, runcmd.StatusDone, 10, 900)
	tres, _ := lcgRunViejo(t, dir, runcmd.StatusDone, 3, 901)
	s := qcCorrer(t, bin, dir, qcSinCorrida, "gc")
	if s.exit != 0 || strings.Contains(s.stdout, diez) || !strings.Contains(s.stdout, "total: 0 para borrar") {
		t.Fatalf("CA-828: con el plazo por defecto (30) el run de hace 10 dias no se lista: %d\n%s", s.exit, s.todo())
	}
	linea := "borraria  .hoom/runs/" + diez + ".jsonl  900B  (run terminado el " + lcgFecha(fin) + ")"
	for _, args := range [][]string{{"gc", "--dias", "7"}, {"gc", "--dias=7"}, {"gc", "--dias", "7", dir}} {
		s = qcCorrer(t, bin, dir, qcSinCorrida, args...)
		if s.exit != 0 || !strings.Contains(s.stdout, linea+"\n") || strings.Contains(s.stdout, tres) ||
			!strings.Contains(s.stdout, "total: 1 para borrar (900B), 0 ajenos (0B)") {
			t.Fatalf("CA-828: hoom %q lista %q y no el de hace 3 dias: %d\n%s", args, linea, s.exit, s.todo())
		}
	}
	s = qcCorrer(t, bin, dir, qcSinCorrida, "gc", "--borrar", "--dias", "7")
	runs := filepath.Join(dir, ".hoom", "runs")
	if s.exit != 0 || lcgExiste(filepath.Join(runs, diez+".jsonl")) || !lcgExiste(filepath.Join(runs, tres+".jsonl")) ||
		!lcgExiste(filepath.Join(runs, diez+".meta.json")) {
		t.Fatalf("CA-828: hoom gc --borrar --dias 7 borra la narracion de hace 10 dias y deja la de 3 y el meta: %d\n%s", s.exit, s.todo())
	}
}

// lcgAfuera arma, fuera del proyecto, un directorio con un archivo de
// contenido conocido y devuelve el directorio y la foto.
func lcgAfuera(t *testing.T, nombres ...string) (string, map[string]string) {
	t.Helper()
	afuera := t.TempDir()
	for _, n := range nombres {
		lcgArchivo(t, filepath.Join(afuera, n), []byte("no es de hoom: "+n+"\n"))
	}
	return afuera, lcgFoto(t, afuera)
}

// CA-829: un enlace simbolico en .hoom/runs (una narracion de un run viejo
// que apunta a un archivo fuera del proyecto) o en .hoom/cache (a un
// directorio de afuera) no se sigue: con hoom gc y con hoom gc --borrar, el
// destino queda intacto.
func TestCA829_EnlacesEnRunsYCacheNoSeSiguen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("enlaces simbolicos de unix")
	}
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	id, _ := lcgRunViejo(t, dir, runcmd.StatusDone, 40, 300)
	narr := filepath.Join(dir, ".hoom", "runs", id+".jsonl")
	afuera, fotoAfuera := lcgAfuera(t, "destino.jsonl", "otro/hondo.txt")
	if err := os.Remove(narr); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(afuera, "destino.jsonl"), narr); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(afuera, filepath.Join(dir, ".hoom", "cache", "enlace")); err != nil {
		t.Fatal(err)
	}
	// una narracion vieja de verdad, para que --borrar tenga trabajo
	otro, _ := lcgRunViejo(t, dir, runcmd.StatusDone, 41, 301)

	for _, args := range [][]string{{"gc"}, {"gc", "--borrar"}} {
		s := qcCorrer(t, bin, dir, qcSinCorrida, args...)
		if d := lcgDiferencia(fotoAfuera, lcgFoto(t, afuera)); len(d) != 0 {
			t.Fatalf("CA-829: hoom %q no sigue los enlaces: el destino de afuera cambio %v\n%s", args, d, s.todo())
		}
		if strings.Contains(s.stdout, "hondo.txt") || strings.Contains(s.stdout, afuera) {
			t.Fatalf("CA-829: hoom %q no recorre el destino de un enlace:\n%s", args, s.stdout)
		}
	}
	if lcgExiste(filepath.Join(dir, ".hoom", "runs", otro+".jsonl")) {
		t.Fatalf("CA-829: el enlace no impide borrar la narracion vieja de verdad")
	}
}

// CA-829: .hoom/runs, .hoom/cache o .hoom mismos como enlaces a un
// directorio de afuera con runs viejos: hoom gc --borrar no borra nada a
// traves del enlace.
func TestCA829_DirectoriosEnlazadosNoSeSiguen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("enlaces simbolicos de unix")
	}
	bin := qcHoom(t)
	for _, enlazado := range []string{"runs", "cache", ""} {
		dir := vdtRepo(t, "")
		ext := t.TempDir()
		// en ext, lo que seria un .hoom con runs viejos y cache ajena
		lcgRunViejo(t, ext, runcmd.StatusDone, 40, 400)
		lcgAjeno(t, ext, "respaldo.bin", 400, lcgEnDia(40))
		foto := lcgFoto(t, ext)
		var link, dest string
		switch enlazado {
		case "":
			// .hoom entero: se conserva el .gitignore del repo en ext
			raw, err := os.ReadFile(filepath.Join(dir, ".hoom", ".gitignore"))
			if err != nil {
				t.Fatal(err)
			}
			lcgArchivo(t, filepath.Join(ext, ".hoom", ".gitignore"), raw)
			foto = lcgFoto(t, ext)
			if err := os.RemoveAll(filepath.Join(dir, ".hoom")); err != nil {
				t.Fatal(err)
			}
			link, dest = filepath.Join(dir, ".hoom"), filepath.Join(ext, ".hoom")
		default:
			link, dest = filepath.Join(dir, ".hoom", enlazado), filepath.Join(ext, ".hoom", enlazado)
		}
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
		s := qcCorrer(t, bin, dir, qcSinCorrida, "gc", "--borrar")
		if d := lcgDiferencia(foto, lcgFoto(t, ext)); len(d) != 0 {
			t.Fatalf("CA-829: con .hoom/%s enlazado afuera, hoom gc --borrar no borra a traves del enlace; cambio %v\n%s", enlazado, d, s.todo())
		}
	}
}

// CA-830: si un .jsonl no se puede borrar, hoom gc --borrar imprime "no se
// pudo borrar <ruta>: <error>" en stderr, borra el resto y sale con 1.
func TestCA830_UnaNarracionQueNoSePuedeBorrar(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "freebsd" {
		t.Skip("marca un archivo como inmutable con chflags uchg (darwin, freebsd)")
	}
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	trabado, _ := lcgRunViejo(t, dir, runcmd.StatusDone, 40, 500)
	a, _ := lcgRunViejo(t, dir, runcmd.StatusDone, 41, 501)
	b, _ := lcgRunViejo(t, dir, runcmd.StatusError, 42, 502)
	p := filepath.Join(dir, ".hoom", "runs", trabado+".jsonl")
	if out, err := exec.Command("chflags", "uchg", p).CombinedOutput(); err != nil {
		t.Skipf("chflags uchg no anda aca: %v %s", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("chflags", "nouchg", p).Run() })
	if err := os.Remove(p); err == nil {
		t.Fatalf("fixture: el archivo con uchg no deberia poder borrarse")
	}

	s := qcCorrer(t, bin, dir, qcSinCorrida, "gc", "--borrar")
	if s.exit != 1 {
		t.Fatalf("CA-830: con un .jsonl que no se puede borrar, hoom gc --borrar sale con 1: %d\n%s", s.exit, s.todo())
	}
	re := regexp.MustCompile(`(?m)^no se pudo borrar \S*\.hoom/runs/` + regexp.QuoteMeta(trabado) + `\.jsonl: \S.*$`)
	if !re.MatchString(s.stderr) {
		t.Fatalf("CA-830: stderr dice \"no se pudo borrar <ruta>: <error>\" de %s:\n%s", trabado, s.stderr)
	}
	runs := filepath.Join(dir, ".hoom", "runs")
	for _, id := range []string{a, b} {
		if lcgExiste(filepath.Join(runs, id+".jsonl")) {
			t.Fatalf("CA-830: sigue con el resto: la narracion de %s se borra\n%s", id, s.todo())
		}
	}
	if !lcgExiste(p) {
		t.Fatalf("CA-830: fixture: el archivo trabado sigue ahi")
	}
}

// lcgStatusRuns son los ids de los runs que lista hoom status --json.
func lcgStatusRuns(t *testing.T, bin, dir string) []string {
	t.Helper()
	s := qcCorrer(t, bin, dir, qcSinCorrida, "status", "--json")
	if s.exit != 0 {
		t.Fatalf("CA-831: hoom status --json sale con 0: %d\n%s", s.exit, s.todo())
	}
	var m struct {
		Runs []map[string]any `json:"runs"`
	}
	if err := json.Unmarshal([]byte(s.stdout), &m); err != nil {
		t.Fatalf("CA-831: hoom status --json es JSON: %v\n%s", err, s.stdout)
	}
	var ids []string
	for _, r := range m.Runs {
		ids = append(ids, fmt.Sprint(r["id"]))
	}
	sort.Strings(ids)
	return ids
}

// CA-831: despues de hoom gc --borrar, hoom costo (texto y --json, sin slug y
// con slug) da el mismo reporte que antes, y hoom status sigue listando los
// mismos runs (los de narracion borrada incluidos: leen el meta).
func TestCA831_CostoYStatusNoCambianDespuesDeBorrar(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	var viejos []string
	for i, c := range []float64{0.5, 1.25} {
		fin := lcgEnDia(40 + i)
		ini := fin.Add(-10 * time.Minute)
		id := lcgID(ini)
		costo := c
		lcgMeta(t, dir, id, "alfa", runcmd.StatusDone, ini, fin, &costo)
		lcgNarracion(t, dir, id, 1000+i)
		viejos = append(viejos, id)
	}
	ini := time.Now().Add(-time.Hour)
	reciente := lcgID(ini)
	costo := 0.75
	lcgMeta(t, dir, reciente, "beta", runcmd.StatusDone, ini, ini.Add(10*time.Minute), &costo)
	lcgNarracion(t, dir, reciente, 1002)

	pedidos := [][]string{{"costo"}, {"costo", "--json"}, {"costo", "alfa"}, {"costo", "alfa", "--json"}}
	antes := map[string]qcSalida{}
	for _, p := range pedidos {
		antes[strings.Join(p, " ")] = qcCorrer(t, bin, dir, qcSinCorrida, p...)
	}
	if a := antes["costo alfa"]; a.exit != 0 || !strings.Contains(a.stdout, "1.75") {
		t.Fatalf("CA-831: fixture: hoom costo alfa cuenta los dos runs viejos (1.75 USD): %d\n%s", a.exit, a.todo())
	}
	statusAntes := lcgStatusRuns(t, bin, dir)

	s := qcCorrer(t, bin, dir, qcSinCorrida, "gc", "--borrar")
	if s.exit != 0 {
		t.Fatalf("CA-831: hoom gc --borrar sale con 0: %d\n%s", s.exit, s.todo())
	}
	for _, id := range viejos {
		if lcgExiste(filepath.Join(dir, ".hoom", "runs", id+".jsonl")) {
			t.Fatalf("CA-831: fixture: la narracion de %s se borro\n%s", id, s.todo())
		}
	}
	for _, p := range pedidos {
		k := strings.Join(p, " ")
		d := qcCorrer(t, bin, dir, qcSinCorrida, p...)
		if d.exit != antes[k].exit || d.stdout != antes[k].stdout {
			t.Fatalf("CA-831: hoom %s da el mismo reporte despues de hoom gc --borrar:\n--- antes (%d) ---\n%s\n--- despues (%d) ---\n%s",
				k, antes[k].exit, antes[k].todo(), d.exit, d.todo())
		}
	}
	if despues := lcgStatusRuns(t, bin, dir); strings.Join(despues, ",") != strings.Join(statusAntes, ",") {
		t.Fatalf("CA-831: hoom status sigue listando los runs: antes %v, despues %v", statusAntes, despues)
	}
}

// CA-836: hoom --help lista gc y hoom gc --help (y -h) muestra el uso del
// spec con exit 0.
func TestCA836_LaAyudaListaGc(t *testing.T) {
	hallada := false
	for _, l := range strings.Split(usage, "\n") {
		if strings.HasPrefix(l, "  gc ") {
			hallada = true
		}
	}
	if !hallada {
		t.Fatalf("CA-836: la ayuda general tiene una linea '  gc ...':\n%s", usage)
	}
	bin := qcHoom(t)
	dir := vdtRepo(t, "")
	for _, args := range [][]string{{"--help"}, {"help"}} {
		s := qcCorrer(t, bin, dir, qcSinCorrida, args...)
		ok := false
		for _, l := range strings.Split(s.todo(), "\n") {
			if strings.HasPrefix(l, "  gc ") {
				ok = true
			}
		}
		if s.exit != 0 || !ok {
			t.Fatalf("CA-836: hoom %v sale con 0 y lista gc: %d\n%s", args, s.exit, s.todo())
		}
	}
	antes := lcgFoto(t, dir)
	for _, args := range [][]string{{"gc", "--help"}, {"gc", "-h"}} {
		s := qcCorrer(t, bin, dir, qcSinCorrida, args...)
		if s.exit != 0 || !strings.Contains(s.todo(), lcgUso) {
			t.Fatalf("CA-836: hoom %v muestra %q y sale con 0: %d\n%s", args, lcgUso, s.exit, s.todo())
		}
	}
	if d := lcgDiferencia(antes, lcgFoto(t, dir)); len(d) != 0 {
		t.Fatalf("CA-836: la ayuda no cambia nada; cambio %v", d)
	}
}
