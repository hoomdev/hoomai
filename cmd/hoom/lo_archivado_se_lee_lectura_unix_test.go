//go:build !windows

// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md (CA-843)
// sobre enlaces simbolicos y FIFOs bajo .hoom/archivo/: un archivo de tarea
// que es un enlace simbolico a otro proyecto, o una FIFO, no se lee y hace
// fallar cerrado findings_open; nada se cuelga leyendo una FIFO. Las
// carpetas enlazadas no se siguen. Escritos desde el spec, sin leer la
// implementacion. Usa los ayudantes de lo_archivado_se_lee_lectura_test.go.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/verdict"
)

// lalTope es cuanto puede tardar un comando de hoom ante una FIFO.
const lalTope = 90 * time.Second

// lalCorrerConTope es qcCorrer con un tope de tiempo: si hoom se cuelga
// (por ejemplo, abriendo una FIFO para leer) el test falla en vez de colgar
// la suite.
func lalCorrerConTope(t *testing.T, ca, bin, dir string, args ...string) qcSalida {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), lalTope)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HOOM_ROLE=") || strings.HasPrefix(kv, "HOOM_RUN=") ||
			strings.HasPrefix(kv, "HOOM_PROVIDER=") || strings.HasPrefix(kv, "HOOM_TASK=") {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("%s: hoom %v se colgo (mas de %s): no se lee una FIFO bajo .hoom/archivo/", ca, args, lalTope)
	}
	if cmd.ProcessState == nil {
		t.Fatalf("no pude ejecutar hoom %v: %v", args, err)
	}
	return qcSalida{exit: cmd.ProcessState.ExitCode(), stdout: out.String(), stderr: errb.String()}
}

// lalFOConTope es lalFO con tope de tiempo.
func lalFOConTope(t *testing.T, ca, caso, bin, dir string) (qcSalida, verdict.GateResult) {
	t.Helper()
	s := lalCorrerConTope(t, ca, bin, dir, "verify", "--json")
	var v verdict.Verdict
	if err := json.Unmarshal([]byte(s.stdout), &v); err != nil {
		t.Fatalf("%s (%s): hoom verify --json da el veredicto: %v\n%s", ca, caso, err, s.todo())
	}
	g := lalGate(v, "findings_open")
	if g == nil {
		t.Fatalf("%s (%s): el veredicto trae findings_open: %+v", ca, caso, v.Gates)
	}
	return s, *g
}

// lalAjeno arma, en otro proyecto, un archivo de tarea valido con el
// registro de un high abierto registrado en dir (que deja de estar suelto en
// dir); devuelve el id y la ruta absoluta del archivo ajeno.
func lalAjeno(t *testing.T, bin, dir string) (string, string) {
	t.Helper()
	alto := lalHallazgo(t, bin, dir, "high", "")
	texto := lalLeer(t, dir, lalFindingRel(alto))
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(lalFindingRel(alto)))); err != nil {
		t.Fatal(err)
	}
	otro := t.TempDir()
	lalAgregarEn(t, otro, lalArchivoRel("ajeno"), lalLinea(t, lalFindingRel(alto), texto))
	return alto, filepath.Join(otro, filepath.FromSlash(lalArchivoRel("ajeno")))
}

// CA-843: un archivo de tarea que es un enlace simbolico a un archivo de
// tarea de otro proyecto no se lee (su high no sale en la lista) y hace
// fallar cerrado findings_open nombrandolo.
func TestCA843_ArchivoDeTareaEnlazadoAOtroProyectoFallaCerrado(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lalHallazgo(t, bin, dir, "low", "")
	alto, ajeno := lalAjeno(t, bin, dir)
	enlace := filepath.Join(dir, filepath.FromSlash(lalArchivoRel("enlace")))
	if err := os.MkdirAll(filepath.Dir(enlace), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ajeno, enlace); err != nil {
		t.Fatal(err)
	}
	s, g := lalFOConTope(t, "CA-843", "enlace", bin, dir)
	if g.Status != verdict.StatusError || s.exit == 0 {
		t.Fatalf("CA-843: un archivo de tarea enlazado hace fallar cerrado findings_open (ERROR): %s %q %q exit %d", g.Status, g.Notes, g.OutputTail, s.exit)
	}
	if !strings.Contains(g.Notes+g.OutputTail, "enlace.jsonl") {
		t.Fatalf("CA-843: findings_open nombra el archivo enlazado: %q %q", g.Notes, g.OutputTail)
	}
	_, _, fs := lalLista(t, "CA-843", bin, dir)
	if _, ok := fs[alto]; ok {
		t.Fatalf("CA-843: el enlace no se sigue: el high del otro proyecto no se lee: %v", fs[alto])
	}
}

// CA-843: un enlace simbolico a un archivo de tarea con una resolucion que
// cerraria el high suelto no lo cierra (no se sigue) y findings_open sigue
// fallando cerrado: nunca pasa por algo que no se leyo.
func TestCA843_EnlaceConUnaResolucionNoCierra(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	alto := lalHallazgo(t, bin, dir, "high", "")
	lalResolver(t, bin, dir, alto, "TestLal lo tumba")
	res := lalLeer(t, dir, lalResRel(alto))
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(lalResRel(alto)))); err != nil {
		t.Fatal(err)
	}
	otro := t.TempDir()
	lalAgregarEn(t, otro, "cierre.jsonl", lalLinea(t, lalResRel(alto), res))
	enlace := filepath.Join(dir, filepath.FromSlash(lalArchivoRel("cierre")))
	if err := os.MkdirAll(filepath.Dir(enlace), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(otro, "cierre.jsonl"), enlace); err != nil {
		t.Fatal(err)
	}
	_, g := lalFOConTope(t, "CA-843", "enlace con resolucion", bin, dir)
	if g.Status != verdict.StatusError {
		t.Fatalf("CA-843: con un archivo de tarea enlazado findings_open falla cerrado, no pasa: %s %q %q", g.Status, g.Notes, g.OutputTail)
	}
	_, _, fs := lalLista(t, "CA-843", bin, dir)
	if !lalAbierto(fs[alto]) {
		t.Fatalf("CA-843: la resolucion del enlace no se lee: el high sigue abierto: %v", fs[alto])
	}
}

// CA-843: un archivo de tarea que es una FIFO no se lee (nada se cuelga) y
// hace fallar cerrado findings_open nombrandolo. La lista tampoco se cuelga.
func TestCA843_ArchivoDeTareaFIFOFallaCerrado(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lalHallazgo(t, bin, dir, "low", "")
	fifo := filepath.Join(dir, filepath.FromSlash(lalArchivoRel("fifo")))
	if err := os.MkdirAll(filepath.Dir(fifo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("sin mkfifo en este sistema: %v", err)
	}
	s, g := lalFOConTope(t, "CA-843", "fifo", bin, dir)
	if g.Status != verdict.StatusError || s.exit == 0 {
		t.Fatalf("CA-843: un archivo de tarea FIFO hace fallar cerrado findings_open (ERROR): %s %q %q exit %d", g.Status, g.Notes, g.OutputTail, s.exit)
	}
	if !strings.Contains(g.Notes+g.OutputTail, "fifo.jsonl") {
		t.Fatalf("CA-843: findings_open nombra la FIFO: %q %q", g.Notes, g.OutputTail)
	}
	for _, args := range [][]string{{"finding", "list", "--json"}, {"status", "--json"}, {"check"}} {
		lalCorrerConTope(t, "CA-843", bin, dir, args...)
	}
}

// CA-843 (hostil): las carpetas enlazadas no se siguen: con
// .hoom/archivo/<AAAA> o .hoom/archivo enteros como enlace simbolico a otro
// proyecto, el high de alla no se lee (ni sale en la lista ni lo nombra
// findings_open).
func TestCA843_CarpetasEnlazadasNoSeSiguen(t *testing.T) {
	bin := qcHoom(t)
	for _, caso := range []string{"anio", "archivo"} {
		dir := vdtRepo(t, lalBlockOn)
		lalHallazgo(t, bin, dir, "low", "")
		alto, ajeno := lalAjeno(t, bin, dir)
		// ajeno es <otro>/.hoom/archivo/2026/ajeno.jsonl
		anioAjeno := filepath.Dir(ajeno)
		archivoAjeno := filepath.Dir(anioAjeno)
		if err := os.MkdirAll(filepath.Join(dir, ".hoom"), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if caso == "anio" {
			if err = os.MkdirAll(filepath.Join(dir, ".hoom", "archivo"), 0o755); err == nil {
				err = os.Symlink(anioAjeno, filepath.Join(dir, ".hoom", "archivo", lalAnio))
			}
		} else {
			err = os.Symlink(archivoAjeno, filepath.Join(dir, ".hoom", "archivo"))
		}
		if err != nil {
			t.Fatal(err)
		}
		_, g := lalFOConTope(t, "CA-843", "carpeta "+caso+" enlazada", bin, dir)
		if g.Status == verdict.StatusFail || strings.Contains(g.Notes, alto) {
			t.Fatalf("CA-843 (carpeta %s enlazada): el enlace no se sigue: el high de otro proyecto no bloquea: %s %q", caso, g.Status, g.Notes)
		}
		_, _, fs := lalLista(t, "CA-843", bin, dir)
		if _, ok := fs[alto]; ok {
			t.Fatalf("CA-843 (carpeta %s enlazada): el high de otro proyecto no sale en la lista: %v", caso, fs[alto])
		}
	}
}
