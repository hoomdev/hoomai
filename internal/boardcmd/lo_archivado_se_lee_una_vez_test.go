// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee-una-vez.md en
// internal/boardcmd:
//
//   - CA-882: en un proyecto sin espacios de trabajo y con K archivos de
//     tarea, el primer boardcmd.Build sube archivo.Parseados(root) en K y el
//     segundo en 0, incluso pasando root escrito distinto (root+"/.", ruta con
//     sub/.. o ruta relativa temporal). Una segunda llamada a archivo.Leer,
//     archivo.Recorrer, archivo.Buscar o archivo.SoloArchivados tampoco lo sube.
//   - Contrato "La historia de una tarjeta sellada" (TimelineFor):
//     1) Con un commit de sellado que tiene varios archivos de tarea en
//     .hoom/archivo/2026/ y borra varios sueltos de la tarjeta, TimelineFor
//     da las mismas entradas antes y despues (no agrega entradas de
//     borrado) y las invocaciones a git con cat-file usan --batch y no
//     crecen linealmente con la cantidad de archivos de tarea ni de
//     registros borrados (2 vs 15 -> mismo numero de llamadas a git
//     cat-file).
//     2) Un enlace simbolico en git (modo 120000 via git update-index --add
//     --cacheinfo 120000,...) bajo .hoom/archivo/2026/enlace.jsonl cuyo
//     contenido parece una linea de registro NO se trata como un archivo de
//     tarea regular (mientras que un archivo regular 100755 si).
//
// Escritos desde el spec y los helpers de este paquete, sin leer la
// implementacion. Todo identificador privado lleva el prefijo luv.
package boardcmd

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
)

func luvShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// luvGitEspia instala un script `git` en un directorio temporal que anota cada
// invocacion (una linea con sus argumentos) en log y ejecuta el git real.
func luvGitEspia(t *testing.T) (dir, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el git espia usa un script de sh")
	}
	gitReal, err := exec.LookPath("git")
	if err != nil {
		t.Skip("sin git en el PATH")
	}
	if gitReal, err = filepath.Abs(gitReal); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	log = filepath.Join(dir, "git.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + luvShellQuote(log) + "\nexec " + luvShellQuote(gitReal) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, log
}

func luvLeerLogGit(t *testing.T, log string) []string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func luvCatFileDe(llamadas []string) []string {
	var out []string
	for _, l := range llamadas {
		if strings.Contains(l, "cat-file") {
			out = append(out, l)
		}
	}
	return out
}

func luvGitHashObject(t *testing.T, dir string, data []byte) string {
	t.Helper()
	cmd := exec.Command("git", "hash-object", "-w", "--stdin")
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git hash-object: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func luvMismaHistoria(t *testing.T, contexto string, antes, despues Timeline) {
	t.Helper()
	if a, b := lamJSON(t, antes.Entries), lamJSON(t, despues.Entries); a != b {
		t.Fatalf("%s: TimelineFor da las mismas entradas antes y despues:\nantes:\n%s\ndespues:\n%s",
			contexto, hiListado(antes), hiListado(despues))
	}
	if !reflect.DeepEqual(antes.Notes, despues.Notes) {
		t.Fatalf("%s: las notas no cambian: %q -> %q", contexto, antes.Notes, despues.Notes)
	}
	if lamJSON(t, antes.Card) != lamJSON(t, despues.Card) {
		t.Fatalf("%s: la card no cambia:\nantes:   %s\ndespues: %s", contexto, lamJSON(t, antes.Card), lamJSON(t, despues.Card))
	}
}

// CA-882: en un proyecto sin espacios de trabajo y con K archivos de tarea,
// el primer boardcmd.Build sube archivo.Parseados(root) en K y el segundo en
// 0, aunque la raiz se escriba distinto (root+"/.", ruta con sub/.. o ruta
// relativa temporal). Una segunda llamada a archivo.Leer, archivo.Recorrer,
// archivo.Buscar o archivo.SoloArchivados tampoco lo sube.
func TestCA882_BuildYLectoresParseanUnaSolaVez(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	root := bdRepo(t, "findings:\n  block_on: high\n")

	const k = 4
	archivos := []string{
		".hoom/archivo/2025/t1.jsonl",
		".hoom/archivo/2026/t2.jsonl",
		".hoom/archivo/2026/t3.jsonl",
		".hoom/archivo/2026/t4.jsonl",
	}
	hechoExtra := "hecho_en: 2026-11-30T10:00:00Z\ncommit_final: 3f2a1b4c5d6e7f8091a2b3c4d5e6f708192a3b4c\n"
	var unaRutaArchivada string

	for i := 0; i < k; i++ {
		slug := fmt.Sprintf("t%d", i+1)
		bdItemArchivo(t, root, slug, "Tarjeta "+slug, hechoExtra)
		spec := ".hoom/specs/" + slug + ".md"
		bdEscribir(t, root, spec, bdSpecTexto("- CA-1: algo. [verifica: true]", true))
		v := bdVeredictoDisco(t, root, spec, bdT0.Add(time.Duration(i)*time.Minute), false, bdGatesVerdes())
		f, err := finding.Register(root, "main", finding.Draft{
			Severity:    "low",
			Lens:        "risk",
			File:        "app.go",
			Description: "hallazgo de " + slug,
			Author:      "reviewer@codex",
			Task:        slug,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := finding.Resolve(root, f.ID, finding.StatusRefuted, "TestLuv lo tumba", "writer"); err != nil {
			t.Fatal(err)
		}
		rv := reviewcmd.Record{
			ID:        fmt.Sprintf("20261121T10%02d00_a0088%d", i, i),
			CreatedAt: bdT0.Add(time.Duration(i+1) * time.Hour),
			Task:      slug,
			Spec:      spec,
			VerdictID: v.ID,
			Verdict:   "green",
			Lenses:    reviewcmd.Lentes,
			Findings:  []string{},
		}
		bdReviewDisco(t, root, rv)
		rels := []string{
			".hoom/verdicts/" + v.ID + ".json",
			".hoom/findings/" + f.ID + ".json",
			".hoom/findings/" + f.ID + ".res.json",
			".hoom/reviews/" + rv.ID + ".json",
		}
		lamArchivar(t, root, archivos[i], true, rels...)
		if unaRutaArchivada == "" {
			unaRutaArchivada = rels[1]
		}
	}
	// Tambien una tarjeta abierta en la raiz (sin worktree) con spec y aprobacion.
	bdItemArchivo(t, root, "abierta", "Abierta", "")
	bdEscribir(t, root, ".hoom/specs/abierta.md", bdSpecTexto("- CA-1: abierta. [verifica: true]", true))
	bdAprobar(t, root, "abierta")
	bdCommitear(t, root, "cuatro tareas archivadas y una abierta sin worktrees")

	now := bdT0.Add(24 * time.Hour)
	archivo.Olvidar()

	// Primer Build: parsea exactamente K archivos de tarea.
	antes := archivo.Parseados(root)
	b1, err := Build(root, "main", "high", now)
	if err != nil {
		t.Fatalf("CA-882: primer Build: %v", err)
	}
	if got := archivo.Parseados(root) - antes; got != k {
		t.Fatalf("CA-882: el primer Build del proceso debe subir Parseados(root) en %d, subio %d", k, got)
	}
	js1, err := JSONBytes(b1)
	if err != nil {
		t.Fatal(err)
	}

	// Segundo Build con distintas escrituras de la misma raiz: sube 0 y da los
	// mismos bytes.
	sep := string(filepath.Separator)
	conPunto := root + sep + "."
	conSubPadre := root + sep + ".hoom" + sep + ".."
	for _, caso := range []struct {
		nombre string
		ruta   string
	}{
		{"misma ruta", root},
		{"root + /.", conPunto},
		{"ruta con sub/..", conSubPadre},
	} {
		if archivo.Parseados(caso.ruta) != archivo.Parseados(root) {
			t.Fatalf("CA-882 (%s): Parseados compara por ruta absoluta limpia: %d vs %d",
				caso.nombre, archivo.Parseados(caso.ruta), archivo.Parseados(root))
		}
		antes = archivo.Parseados(root)
		b2, err := Build(caso.ruta, "main", "high", now)
		if err != nil {
			t.Fatalf("CA-882 (%s): Build: %v", caso.nombre, err)
		}
		if got := archivo.Parseados(root) - antes; got != 0 {
			t.Fatalf("CA-882 (%s): segundo Build debe subir Parseados en 0, subio %d", caso.nombre, got)
		}
		js2, err := JSONBytes(b2)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(js1, js2) {
			t.Fatalf("CA-882 (%s): segundo Build dio otra salida JSON", caso.nombre)
		}
	}

	// Ruta relativa temporal (chdir al padre de root).
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Dir(root)); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	relRoot := "." + sep + filepath.Base(root)
	if archivo.Parseados(relRoot) != archivo.Parseados(root) {
		t.Fatalf("CA-882 (ruta relativa): Parseados(%q)=%d != Parseados(%q)=%d",
			relRoot, archivo.Parseados(relRoot), root, archivo.Parseados(root))
	}
	antes = archivo.Parseados(root)
	bRel, err := Build(relRoot, "main", "high", now)
	if err != nil {
		t.Fatalf("CA-882 (ruta relativa): Build(%q): %v", relRoot, err)
	}
	if got := archivo.Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-882 (ruta relativa): Build(%q) debe subir Parseados en 0, subio %d", relRoot, got)
	}
	if jsRel, err := JSONBytes(bRel); err != nil || !bytes.Equal(js1, jsRel) {
		t.Fatalf("CA-882 (ruta relativa): Build(%q) difiere en JSON: err=%v", relRoot, err)
	}
	if err := os.Chdir(wd); err != nil {
		t.Fatal(err)
	}

	// Segunda llamada a Leer, Recorrer, Buscar y SoloArchivados tras Build: 0.
	quiere := func(string) bool { return true }
	antes = archivo.Parseados(root)
	_ = archivo.Leer(root)
	_, _ = archivo.Recorrer(root, "findings", quiere, 1<<20, func(archivo.Entrada) {})
	_, _ = archivo.Buscar(root, unaRutaArchivada, 1<<20)
	_ = archivo.SoloArchivados(root, "findings", 1<<20)
	if got := archivo.Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-882: Leer/Recorrer/Buscar/SoloArchivados tras Build deben subir Parseados en 0, subio %d", got)
	}

	// Cada lector por separado tras Olvidar: primera llamada sube K, segunda sube 0.
	lectores := []struct {
		nombre string
		llamar func(dir string)
	}{
		{"Leer", func(dir string) { _ = archivo.Leer(dir) }},
		{"Recorrer", func(dir string) {
			_, _ = archivo.Recorrer(dir, "findings", quiere, 1<<20, func(archivo.Entrada) {})
		}},
		{"Buscar", func(dir string) { _, _ = archivo.Buscar(dir, unaRutaArchivada, 1<<20) }},
		{"SoloArchivados", func(dir string) { _ = archivo.SoloArchivados(dir, "findings", 1<<20) }},
	}
	for _, lec := range lectores {
		archivo.Olvidar()
		a0 := archivo.Parseados(root)
		lec.llamar(root)
		if got := archivo.Parseados(root) - a0; got != k {
			t.Fatalf("CA-882 (%s 1a tras Olvidar): esperaba %d parseados, fue %d", lec.nombre, k, got)
		}
		a1 := archivo.Parseados(root)
		lec.llamar(conPunto)
		if got := archivo.Parseados(root) - a1; got != 0 {
			t.Fatalf("CA-882 (%s 2a con root+/.): esperaba 0 parseados, fue %d", lec.nombre, got)
		}
	}

	// Caso limite: agregar una linea a 1 de los K archivos hace que el proximo
	// Build solo parsee ese archivo (+1) y el siguiente 0.
	p0 := filepath.Join(root, filepath.FromSlash(archivos[0]))
	prev, err := os.ReadFile(p0)
	if err != nil {
		t.Fatal(err)
	}
	extraLine, err := archivo.EscribirLinea(".hoom/reviews/20261205T100000_eeeeee.json",
		[]byte(`{"id":"20261205T100000_eeeeee","task":"t1","verdict":"green"}`+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p0, append(prev, extraLine...), 0o644); err != nil {
		t.Fatal(err)
	}
	antes = archivo.Parseados(root)
	if _, err := Build(root, "main", "high", now); err != nil {
		t.Fatalf("CA-882 (tras cambiar 1 archivo): Build: %v", err)
	}
	if got := archivo.Parseados(root) - antes; got != 1 {
		t.Fatalf("CA-882: al cambiar 1 de %d archivos, Build debe parsear solo 1, parseo %d", k, got)
	}
	antes = archivo.Parseados(root)
	if _, err := Build(root, "main", "high", now); err != nil {
		t.Fatalf("CA-882 (sin cambios tras actualizar): Build: %v", err)
	}
	if got := archivo.Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-882: el Build siguiente debe parsear 0, parseo %d", got)
	}
}

// luvRepoHistoriaSellada arma un repo con la misma historia previa de
// `precios` (lamHistoria + 10 hallazgos extra en un solo commit = 19 sueltos)
// y luego hace UN commit de sellado moviendo exactamente nSellar sueltos a
// nSellar archivos de tarea distintos bajo .hoom/archivo/2026/.
func luvRepoHistoriaSellada(t *testing.T, d0 time.Time, nSellar int) (root string, antes Timeline) {
	t.Helper()
	root, rels, h := lcaRaiz(t, d0)
	// Agregar 10 hallazgos extra en un unico commit para que ambos repos
	// (2 vs 15 sellados) tengan exactamente el mismo numero de commits y
	// registros previos.
	for i := 0; i < 10; i++ {
		id := hiHallazgo(t, root, "low", bdSlug)
		rels = append(rels, ".hoom/findings/"+id+".json")
	}
	hiCommit(t, root, "hallazgos extra de precios", h(7.5), "")
	if len(rels) < nSellar {
		t.Fatalf("fixture: hay %d sueltos, necesito al menos %d", len(rels), nSellar)
	}

	antes = hiTimeline(t, "TimelineFor antes de sellar", root)
	lamKindsCompletos(t, fmt.Sprintf("sellado de %d", nSellar), antes)

	for i := 0; i < nSellar; i++ {
		arch := fmt.Sprintf(".hoom/archivo/2026/s%02d.jsonl", i+1)
		lamArchivar(t, root, arch, true, rels[i])
	}
	hiCommit(t, root, fmt.Sprintf("sella %d registros en %d archivos de tarea", nSellar, nSellar), h(8), hiAgente)
	return root, antes
}

// Contrato "La historia de una tarjeta sellada": TimelineFor no agrega
// entradas de borrado ante un commit de sellado con varios archivos de tarea y
// varios sueltos borrados, y lee los blobs en lote con `git cat-file --batch`
// (mismo numero de invocaciones a `git` con `cat-file` para 2 archivos/
// registros que para 15 archivos/registros).
func TestTimelineFor_SelladoUsaCatFileBatchYNoCreceLinealmente(t *testing.T) {
	d0 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	repoPeq, antesPeq := luvRepoHistoriaSellada(t, d0, 2)
	repoGra, antesGra := luvRepoHistoriaSellada(t, d0, 15)

	if runtime.GOOS == "windows" {
		// En Windows igual verificamos equivalencia funcional de TimelineFor.
		despPeq, err := TimelineFor(repoPeq, "main", "high", bdSlug, hiAhora)
		if err != nil {
			t.Fatalf("TimelineFor (2): %v", err)
		}
		luvMismaHistoria(t, "TimelineFor sellado (2)", antesPeq, despPeq)
		despGra, err := TimelineFor(repoGra, "main", "high", bdSlug, hiAhora)
		if err != nil {
			t.Fatalf("TimelineFor (15): %v", err)
		}
		luvMismaHistoria(t, "TimelineFor sellado (15)", antesGra, despGra)
		t.Skip("el conteo con git espia usa un script de sh")
	}

	gitDir, log := luvGitEspia(t)
	t.Setenv("PATH", gitDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	correr := func(caso, dir string, antes Timeline) []string {
		t.Helper()
		archivo.Olvidar()
		if err := os.WriteFile(log, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		despues, err := TimelineFor(dir, "main", "high", bdSlug, hiAhora)
		if err != nil {
			t.Fatalf("TimelineFor (%s): %v", caso, err)
		}
		luvMismaHistoria(t, "TimelineFor ("+caso+")", antes, despues)
		return luvLeerLogGit(t, log)
	}

	llPeq := correr("2 archivos y 2 sueltos borrados", repoPeq, antesPeq)
	llGra := correr("15 archivos y 15 sueltos borrados", repoGra, antesGra)

	catPeq := luvCatFileDe(llPeq)
	catGra := luvCatFileDe(llGra)
	if len(catPeq) == 0 {
		t.Fatalf("TimelineFor: esperaba al menos una llamada a git cat-file --batch (llamadas=%q)", llPeq)
	}
	for _, l := range append(append([]string{}, catPeq...), catGra...) {
		if !strings.Contains(l, "--batch") {
			t.Fatalf("TimelineFor: toda llamada a git cat-file en sellado debe usar --batch, vi %q\n2 archivos: %q\n15 archivos: %q",
				l, catPeq, catGra)
		}
	}
	if len(catGra) != len(catPeq) {
		t.Fatalf("TimelineFor: las llamadas a git cat-file no deben crecer con la cantidad de archivos ni de registros borrados (2->%d vs 15->%d)\n2:  %q\n15: %q",
			len(catPeq), len(catGra), catPeq, catGra)
	}
	t.Logf("TimelineFor: llamadas git cat-file --batch: 2->%d, 15->%d (total git: 2->%d, 15->%d)",
		len(catPeq), len(catGra), len(llPeq), len(llGra))
}

// Contrato "La historia de una tarjeta sellada": TimelineFor solo considera
// archivos regulares (100644/100755) en el arbol del commit bajo
// .hoom/archivo/. Un symlink (modo 120000 via git update-index --add
// --cacheinfo) cuyo contenido parece una linea de registro NO cuenta como
// respaldo del suelto borrado (el borrado sigue entrando en la historia). Un
// archivo regular ejecutable (modo 100755) SI cuenta.
func TestTimelineFor_SymlinkEnArchivoDeTareaNoCuentaComoRegular(t *testing.T) {
	t.Run("modo_120000_symlink_no_respalda", func(t *testing.T) {
		root, rels, h := lcaRaiz(t, time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC))
		aprob := rels[0]
		if !strings.HasPrefix(aprob, ".hoom/approvals/") {
			t.Fatalf("fixture: el primer registro es la aprobacion: %s", aprob)
		}
		antes := hiTimeline(t, "TimelineFor symlink", root)
		for _, e := range hiDeKind(antes, KindAprobacion) {
			if e.Plain == lcaBorroAprobacion {
				t.Fatalf("fixture: antes del borrado no hay entrada %q", lcaBorroAprobacion)
			}
		}

		rawAprob, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(aprob)))
		if err != nil {
			t.Fatal(err)
		}
		linea := lamLinea(t, aprob, rawAprob)
		oid := luvGitHashObject(t, root, linea)

		const relEnlace = ".hoom/archivo/2026/enlace.jsonl"
		bdGit(t, root, "update-index", "--add", "--cacheinfo", "120000,"+oid+","+relEnlace)
		bdGit(t, root, "rm", "-q", aprob)
		hiGitEnv(t, root, hiFechas(h(8)), "commit", "-q", "-m", "borra aprobacion con enlace 120000 en archivo")

		modo := strings.Fields(bdGit(t, root, "ls-tree", "HEAD", "--", relEnlace))
		if len(modo) == 0 || modo[0] != "120000" {
			t.Fatalf("fixture: %s debe tener modo 120000 en HEAD: %v", relEnlace, modo)
		}

		despues, err := TimelineFor(root, "main", "high", bdSlug, hiAhora)
		if err != nil {
			t.Fatalf("TimelineFor con symlink 120000: %v", err)
		}
		vioBorrado := false
		for _, e := range lcaNuevas(t, antes, despues) {
			if e.Kind == KindAprobacion && e.Plain == lcaBorroAprobacion {
				vioBorrado = true
				break
			}
		}
		if !vioBorrado {
			t.Fatalf("TimelineFor: un enlace simbolico (modo 120000) bajo .hoom/archivo/ no es un archivo de tarea regular: el borrado de la aprobacion debe aparecer como %q:\nantes:\n%s\ndespues:\n%s",
				lcaBorroAprobacion, hiListado(antes), hiListado(despues))
		}
	})

	t.Run("modo_100755_regular_ejecutable_si_respalda", func(t *testing.T) {
		root, rels, h := lcaRaiz(t, time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC))
		aprob := rels[0]
		antes := hiTimeline(t, "TimelineFor 100755", root)

		rawAprob, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(aprob)))
		if err != nil {
			t.Fatal(err)
		}
		linea := lamLinea(t, aprob, rawAprob)
		oid := luvGitHashObject(t, root, linea)

		const relEjec = ".hoom/archivo/2026/ejecutable.jsonl"
		p := filepath.Join(root, filepath.FromSlash(relEjec))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, linea, 0o755); err != nil {
			t.Fatal(err)
		}
		bdGit(t, root, "update-index", "--add", "--cacheinfo", "100755,"+oid+","+relEjec)
		bdGit(t, root, "rm", "-q", aprob)
		hiGitEnv(t, root, hiFechas(h(8)), "commit", "-q", "-m", "sella aprobacion en archivo regular 100755")

		modo := strings.Fields(bdGit(t, root, "ls-tree", "HEAD", "--", relEjec))
		if len(modo) == 0 || modo[0] != "100755" {
			t.Fatalf("fixture: %s debe tener modo 100755 en HEAD: %v", relEjec, modo)
		}

		despues, err := TimelineFor(root, "main", "high", bdSlug, hiAhora)
		if err != nil {
			t.Fatalf("TimelineFor con archivo regular 100755: %v", err)
		}
		luvMismaHistoria(t, "TimelineFor con archivo regular 100755", antes, despues)
	})
}
