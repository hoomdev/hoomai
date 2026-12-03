package gccmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/runcmd"
)

// gcRun deja en dir un run terminado en fin, con su narracion.
func gcRun(t *testing.T, dir, id string, fin time.Time) string {
	t.Helper()
	runs := filepath.Join(dir, ".hoom", "runs")
	if err := os.MkdirAll(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	m := runcmd.Meta{ID: id, Provider: "claude", Role: "writer", Dir: dir, CreatedAt: fin.Add(-time.Minute), Status: runcmd.StatusDone, EndedAt: fin}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runs, id+".meta.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(runs, id+".jsonl")
	if err := os.WriteFile(p, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// Hallazgos 0584f8, 6c1cd4 y 2e501a: un --dias que no cabe en un
// time.Duration no puede dar la vuelta y poner el corte en el futuro.
func TestHallazgo_0584f8_DiasEnormeNoBorraLoReciente(t *testing.T) {
	now := time.Now()
	for _, dias := range []int{maxDiasDuracion, maxDiasDuracion + 1, 106752, 1 << 40, int(^uint(0) >> 1)} {
		if c := corteDe(now, dias); c.After(now) {
			t.Fatalf("--dias %d: corte %v despues de ahora %v", dias, c, now)
		}
	}
	dir := t.TempDir()
	reciente := gcRun(t, dir, "20261203T100000_aaaaaa", now.Add(-time.Hour))
	futuro := gcRun(t, dir, "20261203T100001_bbbbbb", now.Add(24*time.Hour))
	var out, errw bytes.Buffer
	exit, err := Run(Options{Borrar: true, Dias: 106752, Dir: dir}, now, &out, &errw)
	if err != nil || exit != 0 {
		t.Fatalf("exit %d, err %v, stderr %q", exit, err, errw.String())
	}
	for _, p := range []string{reciente, futuro} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s borrada con --dias 106752: %v\n%s", p, err, out.String())
		}
	}
	if !strings.Contains(out.String(), "total: 0 para borrar") {
		t.Fatalf("salida %q", out.String())
	}
}

// Hallazgo a82bdd: un directorio ajeno que no se puede listar no pasa por
// medido entero en silencio.
func TestHallazgo_a82bdd_AjenoQueNoSeMideSeAvisa(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 000 no quita la lectura aqui")
	}
	dir := t.TempDir()
	priv := filepath.Join(dir, ".hoom", "cache", "privado")
	if err := os.MkdirAll(priv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(priv, "archivo"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(priv, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(priv, 0o755) })
	var out, errw bytes.Buffer
	exit, err := Run(Options{Dias: 30, Dir: dir}, time.Now(), &out, &errw)
	if err != nil || exit != 0 {
		t.Fatalf("exit %d, err %v", exit, err)
	}
	if !strings.HasPrefix(errw.String(), "no se pudo medir .hoom/cache/privado: ") {
		t.Fatalf("stderr %q, quiero el aviso de .hoom/cache/privado", errw.String())
	}
	if !strings.Contains(out.String(), "ajeno     .hoom/cache/privado  ") {
		t.Fatalf("lo ajeno sigue listado: %q", out.String())
	}
}
