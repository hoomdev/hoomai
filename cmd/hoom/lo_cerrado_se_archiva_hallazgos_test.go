// Tests de los hallazgos de la review 20261204T170313_d582fe sobre el spec
// .hoom/specs/lo-cerrado-se-archiva.md, contra el binario real: el spec
// absoluto de un veredicto (455d38), el guardado de un suelto que quedo
// archivado en otro archivo de tarea (42cf1c), una tarjeta en Hecho con
// espacio de trabajo sin slugs (576b14) y la linea nueva de otra tarea con
// la ruta de un suelto de la tarjeta (4f3f50). Y los de la ronda 2: un
// enlace simbolico de HEAD no respalda un suelto (7437e8) y un archivo de
// tarea de HEAD de mas de 256 MiB no bloquea guardar (848003, 6ba62c). Usa
// los ayudantes de lo_cerrado_se_archiva_test.go; todo identificador lleva
// el prefijo lcsh.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lcshConTarea es el registro raw con su task cambiada a task.
func lcshConTarea(t *testing.T, raw []byte, task string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["task"]; !ok {
		t.Fatalf("fixture: el registro guarda su tarea en task: %s", raw)
	}
	m["task"] = task
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(out, '\n')
}

// Hallazgo 455d38: un veredicto de hoom verify --spec con la ruta absoluta
// del espacio de trabajo que ya no esta, o de otro clon, es de la tarea de
// su spec y se sella con ella.
func TestHallazgo455d38_SpecAbsolutoDeOtroArbol(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "precios", "Precios", true)
	lcsCommit(t, dir, "tarjeta")
	enEspacio := filepath.Join(dir, ".hoom", "worktrees", "precios", ".hoom", "specs", "precios.md")
	otroClon := filepath.Join(t.TempDir(), "clon", ".hoom", "specs", "precios.md")
	ajeno := filepath.Join(t.TempDir(), "specs", "precios.md")
	v1, _ := lcsVeredicto(t, dir, enEspacio, "", lcsT0)
	v2, _ := lcsVeredicto(t, dir, otroClon, "", lcsT0.Add(time.Minute))
	v3, _ := lcsVeredicto(t, dir, ajeno, "", lcsT0.Add(2*time.Minute))
	lcsCommit(t, dir, "veredictos con spec absoluto")
	r := lcsArchivar(t, bin, dir, "precios", "--si")
	if r.exit != 0 {
		t.Fatalf("455d38: archivar precios --si sale 0: %d\n%s", r.exit, r.todo())
	}
	lcsSellado(t, "455d38", dir, lcsArchivo("precios"), []string{v1, v2})
	lcsSiguenSueltos(t, "455d38", dir, []string{v3})
}

// Hallazgo 42cf1c: un suelto de la tarjeta que ya estaba archivado con los
// mismos bytes en otro archivo de tarea solo se borra al sellar; guardar la
// tarjeta commitea ese borrado y git status queda vacio.
func TestHallazgo42cf1c_GuardarElBorradoDeUnoArchivadoEnOtroArchivo(t *testing.T) {
	bin := qcHoom(t)
	for _, verbo := range [][]string{{"guardar", "precios"}, {"item", "save", "precios"}} {
		dir := vdtRepo(t, lalBlockOn)
		lcsItem(t, dir, "precios", "Precios", true)
		rv := lcsReview(t, dir, "20261121T101500_b00001", "precios", ".hoom/specs/precios.md", "", lcsT0)
		lalAgregarEn(t, dir, lcsArchivoEn(lcsAnioAnterior(), "otra"), lalLinea(t, rv, lalLeer(t, dir, rv)))
		lcsCommit(t, dir, "la review suelta y archivada en otro archivo")
		if r := lcsArchivar(t, bin, dir, "precios", "--si"); r.exit != 0 {
			t.Fatalf("fixture: archivar precios --si sale 0: %d\n%s", r.exit, r.todo())
		}
		if lalExiste(dir, rv) {
			t.Fatalf("fixture: el sellado borra el suelto ya archivado %s", rv)
		}
		head := lcsGitS(t, dir, "rev-parse", "HEAD")
		r := qcCorrer(t, bin, dir, qcSinCorrida, verbo...)
		if r.exit != 0 {
			t.Fatalf("42cf1c: hoom %v sale 0: %d\n%s", verbo, r.exit, r.todo())
		}
		if got := lcsGitS(t, dir, "rev-parse", "HEAD~1"); got != head {
			t.Fatalf("42cf1c: hoom %v hace un commit (HEAD~1 es %s, no %s)\n%s", verbo, got, head, r.todo())
		}
		if st := lcsStatus(t, dir); st != "" {
			t.Fatalf("42cf1c: despues de hoom %v git status queda vacio: %q", verbo, st)
		}
	}
}

// Hallazgo 42cf1c (hostil): el borrado de un suelto de OTRA tarea, archivado
// en otro archivo, no se commitea con la tarjeta.
func TestHallazgo42cf1c_NoGuardaElBorradoDeOtraTarea(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "precios", "Precios", true)
	lcsItem(t, dir, "otra", "Otra", true)
	rv := lcsReview(t, dir, "20261121T101500_b00002", "precios", ".hoom/specs/precios.md", "", lcsT0)
	rvOtra := lcsReview(t, dir, "20261121T102500_b00003", "otra", ".hoom/specs/otra.md", "", lcsT0.Add(time.Minute))
	lalAgregarEn(t, dir, lcsArchivoEn(lcsAnioAnterior(), "viejo"),
		lalLinea(t, rv, lalLeer(t, dir, rv)), lalLinea(t, rvOtra, lalLeer(t, dir, rvOtra)))
	lcsCommit(t, dir, "dos reviews sueltas y archivadas")
	if r := lcsArchivar(t, bin, dir, "--si"); r.exit != 0 {
		t.Fatalf("fixture: archivar --si sale 0: %d\n%s", r.exit, r.todo())
	}
	if r := qcCorrer(t, bin, dir, qcSinCorrida, "guardar", "precios"); r.exit != 0 {
		t.Fatalf("42cf1c: guardar precios sale 0: %d\n%s", r.exit, r.todo())
	}
	if st := lcsStatus(t, dir); strings.TrimSpace(st) != "D "+rvOtra {
		t.Fatalf("42cf1c: guardar precios no commitea el borrado de la review de otra (%s): %q", rvOtra, st)
	}
}

// Hallazgo 576b14: sin slugs, una tarjeta en Hecho con espacio de trabajo
// no se sella: sigue viva, como cuando se la nombra.
func TestHallazgo576b14_SinSlugsNoSellaUnaTareaConEspacio(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "precios", "Precios", true)
	lcsItem(t, dir, "alfa", "Alfa", true)
	rv := lcsReview(t, dir, "20261121T101500_b00004", "precios", ".hoom/specs/precios.md", "", lcsT0)
	al := lcsReview(t, dir, "20261121T102500_b00005", "alfa", ".hoom/specs/alfa.md", "", lcsT0.Add(time.Minute))
	lcsCommit(t, dir, "reviews")
	qcGit(t, dir, "worktree", "add", "-q", "-b", "hoom/precios", filepath.Join(dir, ".hoom", "worktrees", "precios"))
	if r := lcsArchivar(t, bin, dir, "precios", "--si"); r.exit == 0 {
		t.Fatalf("fixture: nombrada, precios con espacio de trabajo se niega:\n%s", r.todo())
	}
	seco := lcsArchivar(t, bin, dir)
	if strings.Contains(seco.stdout, "precios:") {
		t.Fatalf("576b14: en seco no lista precios, que tiene espacio de trabajo:\n%s", seco.todo())
	}
	r := lcsArchivar(t, bin, dir, "--si")
	if r.exit != 0 {
		t.Fatalf("576b14: archivar --si sale 0: %d\n%s", r.exit, r.todo())
	}
	if !strings.Contains(r.stderr, "precios tiene espacio de trabajo") {
		t.Fatalf("576b14: dice por que no sella precios:\n%s", r.todo())
	}
	lcsNoArchivo(t, "576b14", dir, "precios")
	lcsSiguenSueltos(t, "576b14", dir, []string{rv})
	lcsSellado(t, "576b14", dir, lcsArchivo("alfa"), []string{al})
}

// Hallazgo 4f3f50: una linea nueva del archivo de tarea de foo con la ruta
// de un suelto de foo pero el texto de bar es de bar: guardar foo se niega,
// la nombra y no commitea nada, aunque en la union gane el suelto.
func TestHallazgo4f3f50_LineaNuevaConElTextoDeOtraTarea(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "foo", "Foo", true)
	r := lcsReview(t, dir, "20261121T101500_b00006", "foo", ".hoom/specs/foo.md", "", lcsT0)
	lcsCommit(t, dir, "review de foo")
	deBar := lcshConTarea(t, lalLeer(t, dir, r), "bar")
	lalAgregarEn(t, dir, lcsArchivo("foo"), lalLinea(t, r, deBar))
	head := lcsGitS(t, dir, "rev-parse", "HEAD")
	st := lcsStatus(t, dir)
	for _, verbo := range [][]string{{"guardar", "foo"}, {"item", "save", "foo"}} {
		s := qcCorrer(t, bin, dir, qcSinCorrida, verbo...)
		if s.exit == 0 {
			t.Fatalf("4f3f50: hoom %v se niega con una linea de bar: %d\n%s", verbo, s.exit, s.todo())
		}
		if !lcsNombra(s.todo(), r) || !strings.Contains(s.todo(), "de bar") {
			t.Fatalf("4f3f50: la negativa nombra la linea (%s) y su tarea (bar):\n%s", r, s.todo())
		}
		if got := lcsGitS(t, dir, "rev-parse", "HEAD"); got != head {
			t.Fatalf("4f3f50: no commitea nada: HEAD paso de %s a %s", head, got)
		}
		if lcsStatus(t, dir) != st {
			t.Fatalf("4f3f50: el arbol queda como estaba")
		}
	}
}

// lcshEnHead dice si HEAD de dir tiene rel.
func lcshEnHead(t *testing.T, dir, rel string) bool {
	t.Helper()
	return strings.TrimSpace(lcsGitS(t, dir, "ls-tree", "--name-only", "HEAD", "--", rel)) == rel
}

// Hallazgo 7437e8: un enlace simbolico de HEAD (modo 120000) con nombre de
// archivo de tarea cuyo contenido es la linea de un suelto de la tarjeta no
// es un respaldo: archivo.Leer no lo lee. Guardar la tarjeta no commitea el
// borrado de ese suelto, que sigue siendo la unica copia legible.
func TestHallazgo7437e8_UnEnlaceDeHeadNoRespaldaUnSuelto(t *testing.T) {
	bin := qcHoom(t)
	for _, verbo := range [][]string{{"guardar", "precios"}, {"item", "save", "precios"}} {
		dir := vdtRepo(t, lalBlockOn)
		lcsItem(t, dir, "precios", "Precios", true)
		rv := lcsReview(t, dir, "20261121T101500_b00007", "precios", ".hoom/specs/precios.md", "", lcsT0)
		rel := lcsArchivoEn(lcsAnioAnterior(), "otra")
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("destino-ajeno.jsonl", p); err != nil {
			t.Fatal(err)
		}
		lcsCommit(t, dir, "la review suelta y un enlace con nombre de archivo de tarea")
		// en HEAD el enlace apunta a la linea de la review: un destino de
		// enlace es texto libre (git lo guarda como blob con modo 120000)
		h := exec.Command("git", "hash-object", "-w", "--stdin")
		h.Dir = dir
		h.Stdin = strings.NewReader(lalLinea(t, rv, lalLeer(t, dir, rv)))
		oid, err := h.Output()
		if err != nil {
			t.Fatalf("fixture: git hash-object: %v", err)
		}
		qcGit(t, dir, "update-index", "--cacheinfo", "120000,"+strings.TrimSpace(string(oid))+","+rel)
		qcGit(t, dir, "commit", "-q", "-m", "el enlace apunta a la linea de la review")
		if modo := strings.Fields(lcsGitS(t, dir, "ls-tree", "HEAD", "--", rel)); len(modo) == 0 || modo[0] != "120000" {
			t.Fatalf("fixture: %s es un enlace en HEAD: %v", rel, modo)
		}
		lcsBorrar(t, dir, rv)
		r := qcCorrer(t, bin, dir, qcSinCorrida, verbo...)
		if !lcshEnHead(t, dir, rv) {
			t.Fatalf("7437e8: hoom %v no commitea el borrado de %s, respaldado solo por un enlace de HEAD\n%s", verbo, rv, r.todo())
		}
	}
}

// lcshArchivoGrande escribe en rel un archivo de tarea valido de mas de 256
// MiB (el tope de un registro) y menos de 1 GiB (el de un archivo de
// tarea): la linea repetida, con espacios entre las llaves del objeto JSON,
// que siguen siendo una linea sana. Es deterministico y queda en el
// t.TempDir del repo.
func lcshArchivoGrande(t *testing.T, dir, rel, linea string) {
	t.Helper()
	const relleno = 1 << 20
	cuerpo := strings.TrimPrefix(linea, "{")
	if cuerpo == linea {
		t.Fatalf("fixture: la linea es un objeto JSON: %q", linea)
	}
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	espacios := bytes.Repeat([]byte(" "), relleno)
	var n int64
	for n <= 256<<20 {
		w.WriteString("{")
		w.Write(espacios)
		w.WriteString(cuerpo)
		n += int64(1 + relleno + len(cuerpo))
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if n >= 1<<30 {
		t.Fatalf("fixture: %s pasa el tope de un archivo de tarea: %d", rel, n)
	}
}

// Hallazgos 848003 y 6ba62c: un archivo de tarea valido de HEAD de mas de
// 256 MiB (y menos de 1 GiB, el tope de un archivo de tarea) no bloquea
// guardar: se lee entero y respalda el suelto de la tarjeta que tiene, cuyo
// borrado guardar commitea.
func TestHallazgo848003_ArchivoDeHeadDeMasDe256MiB(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "precios", "Precios", true)
	rv := lcsReview(t, dir, "20261121T101500_b00008", "precios", ".hoom/specs/precios.md", "", lcsT0)
	lcshArchivoGrande(t, dir, lcsArchivoEn(lcsAnioAnterior(), "otra"), lalLinea(t, rv, lalLeer(t, dir, rv)))
	lcsCommit(t, dir, "la review suelta y archivada en un archivo grande")
	lcsBorrar(t, dir, rv)
	head := lcsGitS(t, dir, "rev-parse", "HEAD")
	r := qcCorrer(t, bin, dir, qcSinCorrida, "guardar", "precios")
	if r.exit != 0 {
		t.Fatalf("848003: guardar precios sale 0 con un archivo de tarea de mas de 256 MiB en HEAD: %d\n%s", r.exit, r.todo())
	}
	if got := lcsGitS(t, dir, "rev-parse", "HEAD~1"); got != head {
		t.Fatalf("848003: guardar precios hace un commit (HEAD~1 es %s, no %s)\n%s", got, head, r.todo())
	}
	if lcshEnHead(t, dir, rv) {
		t.Fatalf("848003: guardar precios commitea el borrado de %s, respaldado por el archivo grande\n%s", rv, r.todo())
	}
	if st := lcsStatus(t, dir); st != "" {
		t.Fatalf("848003: despues de guardar git status queda vacio: %q", st)
	}
}
