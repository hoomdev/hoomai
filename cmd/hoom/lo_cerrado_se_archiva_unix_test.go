//go:build !windows

// Tests adversariales del spec .hoom/specs/lo-cerrado-se-archiva.md que usan
// procesos y filtros de git de unix: un sellado a la vez por proyecto
// (CA-868), la huella con una aprobacion solo archivada y un filtro `clean`
// que no responde, acotada por gitx.TopeListado y sin dejar procesos vivos
// (CA-872), y un archivo de tarea que es un enlace simbolico (CA-866).
//
// Escritos desde el spec, sin leer la implementacion. Usan los ayudantes de
// lo_cerrado_se_archiva_test.go. Todo identificador lleva el prefijo lcs.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/checkcmd"
	"github.com/hoomdev/hoomai/internal/gitx"
)

// lcsTopeProceso es cuanto puede tardar un hoom de estos tests antes de
// darlo por colgado.
const lcsTopeProceso = 120 * time.Second

func lcsEntorno() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HOOM_ROLE=") || strings.HasPrefix(kv, "HOOM_RUN=") ||
			strings.HasPrefix(kv, "HOOM_PROVIDER=") || strings.HasPrefix(kv, "HOOM_TASK=") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// lcsCorrerConTope es qcCorrer con tope: si hoom se cuelga, el test falla.
func lcsCorrerConTope(t *testing.T, ca, bin, dir string, args ...string) qcSalida {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), lcsTopeProceso)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Env = lcsEntorno()
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("%s: hoom %v no termino en %s: se niega, no espera", ca, args, lcsTopeProceso)
	}
	if cmd.ProcessState == nil {
		t.Fatalf("no pude ejecutar hoom %v: %v", args, err)
	}
	return qcSalida{exit: cmd.ProcessState.ExitCode(), stdout: out.String(), stderr: errb.String()}
}

func lcsExisteAbs(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func lcsTocar(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// CA-868: un sellado a la vez por proyecto. El primer `hoom archivar precios
// --si` queda frenado en medio de su prueba (el filtro clean de las
// aprobaciones lo frena la primera vez que corre con el suelto ya borrado),
// y mientras tanto un segundo sellado se niega sin esperar. Al soltar el
// primero, termina con su sellado entero, y despues archivar vuelve a andar.
func TestCA868_UnSelladoALaVezPorProyecto(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "precios", "Precios", true)
	spec := lalSpec(t, dir, "otra")
	lcsCommit(t, dir, "tarjeta y spec")
	ap := lcsAprobar(t, bin, dir, spec)
	lcsEscribir(t, dir, ".gitattributes", ".hoom/approvals/*.json filter=lcsfrena\n")
	c := lcsCerrado(t, bin, dir, "low", "precios")
	lcsCommit(t, dir, "aprobacion, atributos y un hallazgo cerrado")
	// la aprobacion queda solo archivada: la huella pasa por git hash-object
	// --path, y con el por el filtro
	lalAgregarEn(t, dir, lcsArchivo("otra"), lalLinea(t, ap, lalLeer(t, dir, ap)))
	lcsBorrar(t, dir, ap)
	lcsCommit(t, dir, "la aprobacion queda solo archivada")
	sella := []string{lcsFindingRel(c), lcsResRel(c)}

	ctl := t.TempDir()
	arch := filepath.Join(dir, filepath.FromSlash(lcsArchivo("precios")))
	res := filepath.Join(dir, filepath.FromSlash(lcsResRel(c)))
	script := filepath.Join(ctl, "frena.sh")
	body := "#!/bin/sh\n" +
		"if { [ -f '" + arch + "' ] || [ ! -f '" + res + "' ]; } && mkdir '" + ctl + "/primero' 2>/dev/null; then\n" +
		"  : > '" + ctl + "/bloqueado'\n" +
		"  while [ ! -f '" + ctl + "/suelta' ]; do sleep 0.1; done\n" +
		"fi\n" +
		"exec cat\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	qcGit(t, dir, "config", "filter.lcsfrena.clean", script)
	suelta := filepath.Join(ctl, "suelta")
	t.Cleanup(func() { _ = os.WriteFile(suelta, nil, 0o644) })

	ctx, cancel := context.WithTimeout(context.Background(), lcsTopeProceso)
	defer cancel()
	a := exec.CommandContext(ctx, bin, "archivar", "precios", "--si")
	a.Dir = dir
	a.Env = lcsEntorno()
	var aOut, aErr bytes.Buffer
	a.Stdout, a.Stderr = &aOut, &aErr
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	fin := make(chan error, 1)
	go func() { fin <- a.Wait() }()
	limite := time.Now().Add(lcsTopeProceso)
	for !lcsExisteAbs(filepath.Join(ctl, "bloqueado")) {
		select {
		case <-fin:
			t.Fatalf("CA-868: fixture: el primer sellado vuelve a calcular la huella despues de borrar los sueltos (la prueba de equivalencia), y ahi lo frena el filtro; termino sin pasar por ahi:\n%s%s", aOut.String(), aErr.String())
		default:
		}
		if time.Now().After(limite) {
			t.Fatalf("CA-868: fixture: el primer sellado nunca llego a la prueba")
		}
		time.Sleep(50 * time.Millisecond)
	}

	b := lcsCorrerConTope(t, "CA-868", bin, dir, "archivar", "precios", "--si")
	if b.exit == 0 {
		t.Fatalf("CA-868: con otro sellado del proyecto en curso, el segundo se niega: %d\n%s", b.exit, b.todo())
	}
	if strings.TrimSpace(b.todo()) == "" {
		t.Fatalf("CA-868: la negativa dice su motivo")
	}

	lcsTocar(t, suelta)
	if err := <-fin; err != nil {
		t.Fatalf("CA-868: el primer sellado termina bien al soltarlo: %v\n%s%s", err, aOut.String(), aErr.String())
	}
	lcsSellado(t, "CA-868", dir, lcsArchivo("precios"), sella)

	d := lcsCorrerConTope(t, "CA-868", bin, dir, "archivar")
	if d.exit != 0 || !strings.Contains(d.stdout, "nada que sellar") {
		t.Fatalf("CA-868: terminado el sellado, archivar vuelve a andar: %d\n%s", d.exit, d.todo())
	}
}

// lcsPidVivo dice si el proceso pid existe.
func lcsPidVivo(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// CA-872: con una aprobacion solo archivada y un filtro clean que no
// responde (y deja un hijo), hoom check termina dentro de gitx.TopeListado
// (achicado a 2 s) con `git no respondio`, no da verde y no deja procesos
// vivos: ni el filtro ni su hijo.
func TestCA872_HuellaConUnFiltroQueNoResponde(t *testing.T) {
	bin := qcHoom(t)
	dir, _, _ := lcsAprobacionArchivada(t, bin)
	ctl := t.TempDir()
	pids := filepath.Join(ctl, "pids")
	script := filepath.Join(ctl, "cuelga.sh")
	body := "#!/bin/sh\necho $$ >> '" + pids + "'\nsleep 1000 &\necho $! >> '" + pids + "'\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	qcGit(t, dir, "config", "filter.lcs.clean", script)
	leer := func() []int {
		raw, _ := os.ReadFile(pids)
		var out []int
		for _, l := range strings.Fields(string(raw)) {
			if n, err := strconv.Atoi(l); err == nil {
				out = append(out, n)
			}
		}
		return out
	}
	t.Cleanup(func() {
		for _, p := range leer() {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
	})

	const tope = 2 * time.Second
	viejo := gitx.TopeListado
	gitx.TopeListado = tope
	t.Cleanup(func() { gitx.TopeListado = viejo })

	t0 := time.Now()
	res, err := checkcmd.Run(dir, "main")
	dur := time.Since(t0)
	if dur > tope+4*time.Second {
		t.Fatalf("CA-872: hoom check termina dentro de gitx.TopeListado (%s): tardo %s", tope, dur)
	}
	msg := fmt.Sprintf("%+v", res)
	if err != nil {
		msg = err.Error()
	} else if res.OK {
		t.Fatalf("CA-872: sin huella, check no es verde: %+v", res)
	}
	if !strings.Contains(msg, "git no respondio") {
		t.Fatalf("CA-872: la huella falla con `git no respondio`: %q", msg)
	}

	ps := leer()
	if len(ps) == 0 {
		t.Fatalf("CA-872: fixture: el filtro clean corrio (git hash-object --path de la aprobacion solo archivada)")
	}
	limite := time.Now().Add(5 * time.Second)
	for {
		var vivos []int
		for _, p := range ps {
			if lcsPidVivo(p) {
				vivos = append(vivos, p)
			}
		}
		if len(vivos) == 0 {
			break
		}
		if time.Now().After(limite) {
			t.Fatalf("CA-872: pasado el tope, git muere con sus hijos: siguen vivos %v", vivos)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// CA-866 (hostil): un archivo de tarea de precios que es un enlace simbolico
// no es un archivo regular: archivar se niega con 1, no escribe en el
// destino del enlace ni borra ningun suelto.
func TestCA866_ArchivoDeTareaQueEsUnEnlace(t *testing.T) {
	bin := qcHoom(t)
	p := lcsProyecto(t, bin)
	dir := p.dir
	destino := filepath.Join(t.TempDir(), "ajeno.jsonl")
	if err := os.WriteFile(destino, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	enlace := filepath.Join(dir, filepath.FromSlash(lcsArchivo("precios")))
	if err := os.MkdirAll(filepath.Dir(enlace), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(destino, enlace); err != nil {
		t.Fatal(err)
	}
	lcsCommit(t, dir, "un archivo de tarea que es un enlace")
	r := lcsCorrerConTope(t, "CA-866", bin, dir, "archivar", "precios", "--si")
	if r.exit != 1 {
		t.Fatalf("CA-866: con un archivo de tarea que es un enlace, archivar sale con 1: %d\n%s", r.exit, r.todo())
	}
	if raw, _ := os.ReadFile(destino); len(raw) != 0 {
		t.Fatalf("CA-866: no escribe a traves del enlace: %q", raw)
	}
	if fi, err := os.Lstat(enlace); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("CA-866: el enlace queda como estaba: %v", err)
	}
	lcsSiguenSueltos(t, "CA-866", dir, p.sella["precios"])
}

// Hallazgo 0f4078: el sellado no corre el core.fsmonitor del repositorio
// (git lo arrancaria en git status y un hook que no termina colgaria el
// sellado con el lock tomado): hoom archivar --si termina, sella y el hook
// nunca corrio.
func TestHallazgo0f4078_ElSelladoNoCorreElFsmonitor(t *testing.T) {
	bin := qcHoom(t)
	dir := vdtRepo(t, lalBlockOn)
	lcsItem(t, dir, "demo", "Demo", true)
	rv := lcsReview(t, dir, "20261121T101500_c00001", "demo", ".hoom/specs/demo.md", "", lcsT0)
	lcsCommit(t, dir, "review de demo")
	ctl := t.TempDir()
	marca := filepath.Join(ctl, "corrio")
	pids := filepath.Join(ctl, "pids")
	script := filepath.Join(ctl, "fsmonitor.sh")
	body := "#!/bin/sh\ntouch '" + marca + "'\nsleep 1000 &\necho $! >> '" + pids + "'\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		raw, _ := os.ReadFile(pids)
		for _, l := range strings.Fields(string(raw)) {
			if n, err := strconv.Atoi(l); err == nil {
				_ = syscall.Kill(n, syscall.SIGKILL)
			}
		}
	})
	qcGit(t, dir, "config", "core.fsmonitor", script)
	r := lcsCorrerConTope(t, "0f4078", bin, dir, "archivar", "demo", "--si")
	if r.exit != 0 {
		t.Fatalf("0f4078: archivar demo --si sale 0: %d\n%s", r.exit, r.todo())
	}
	if lcsExisteAbs(marca) {
		t.Fatalf("0f4078: el sellado no corre el core.fsmonitor del repositorio")
	}
	qcGit(t, dir, "config", "--unset", "core.fsmonitor")
	lcsSellado(t, "0f4078", dir, lcsArchivo("demo"), []string{rv})
}
