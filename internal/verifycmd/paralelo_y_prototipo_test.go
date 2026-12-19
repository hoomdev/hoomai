package verifycmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/gates"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/verdict"
)

func gitExec(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestParaleloNoExclusivoYSerializacionExclusiva(t *testing.T) {
	root := t.TempDir()
	gitExec(t, root, "init", "-b", "main")
	gitExec(t, root, "config", "user.name", "Test")
	gitExec(t, root, "config", "user.email", "test@example.com")

	// Dos worktrees distintos corriendo un gate rapido no exclusivo: si corren
	// en paralelo, ambos crean su marcador y ven el del otro antes de salir.
	marcaDir := t.TempDir()
	yml := `schema: hoom/v1
project: par
profile: go
policy: strict
base_branch: main
gates:
  build:
    cmd: "true"
  static:
    cmd: "true"
  test:
    cmd: "true"
  mutation:
    cmd: ""
  lint:
    cmd: "touch ` + filepath.Join(marcaDir, "$HOOM_MARCA") + `; i=0; while [ $i -lt 40 ]; do [ -f ` + filepath.Join(marcaDir, "a") + ` ] && [ -f ` + filepath.Join(marcaDir, "b") + ` ] && exit 0; sleep 0.05; i=$((i+1)); done; exit 1"
`
	if err := os.WriteFile(filepath.Join(root, manifest.FileName), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(t, root, "add", ".")
	gitExec(t, root, "commit", "-m", "init")

	wtA := filepath.Join(root, ".hoom", "worktrees", "wt-a")
	wtB := filepath.Join(root, ".hoom", "worktrees", "wt-b")
	gitExec(t, root, "worktree", "add", "-b", "hoom/wt-a", wtA, "main")
	gitExec(t, root, "worktree", "add", "-b", "hoom/wt-b", wtB, "main")

	// Sobrescribimos el comando con el marcador propio en cada manifest en memoria.
	mA, err := manifest.Load(wtA, profiles.Resolve)
	if err != nil {
		t.Fatal(err)
	}
	mB, err := manifest.Load(wtB, profiles.Resolve)
	if err != nil {
		t.Fatal(err)
	}
	strPtr := func(s string) *string { return &s }
	gA := mA.Gates["lint"]
	gA.Cmd = strPtr(strings.ReplaceAll(gA.CmdStr(), "$HOOM_MARCA", "a"))
	mA.Gates["lint"] = gA
	gB := mB.Gates["lint"]
	gB.Cmd = strPtr(strings.ReplaceAll(gB.CmdStr(), "$HOOM_MARCA", "b"))
	mB.Gates["lint"] = gB

	var wg sync.WaitGroup
	var vA, vB *verdict.Verdict
	var eA, eB error
	wg.Add(2)
	go func() {
		defer wg.Done()
		vA, _, eA = Run(mA, Options{})
	}()
	go func() {
		defer wg.Done()
		vB, _, eB = Run(mB, Options{})
	}()
	wg.Wait()
	if eA != nil || eB != nil {
		t.Fatalf("errores inesperados: eA=%v eB=%v", eA, eB)
	}
	if vA.Verdict != "green" || vB.Verdict != "green" {
		t.Fatalf("gates no exclusivos debieron correr en paralelo y quedar green: A=%s B=%s", vA.Verdict, vB.Verdict)
	}

	// Ahora un gate con exclusivo: true (mutation por defecto) SI debe serializarse
	// entre worktrees (si ambos corrieran a la vez, la verificacion de concurrencia fallaria).
	lockProbe := filepath.Join(t.TempDir(), "active")
	excCmd := "if ! mkdir " + lockProbe + "; then exit 1; fi; sleep 0.2; rmdir " + lockProbe
	mA.Gates["mutation"] = manifest.Gate{Cmd: strPtr(excCmd)}
	mB.Gates["mutation"] = manifest.Gate{Cmd: strPtr(excCmd)}
	mA.Gates["lint"] = manifest.Gate{Cmd: strPtr("true")}
	mB.Gates["lint"] = manifest.Gate{Cmd: strPtr("true")}

	start := time.Now()
	wg.Add(2)
	go func() {
		defer wg.Done()
		vA, _, eA = Run(mA, Options{})
	}()
	go func() {
		defer wg.Done()
		vB, _, eB = Run(mB, Options{})
	}()
	wg.Wait()
	elapsed := time.Since(start)
	if eA != nil || eB != nil {
		t.Fatalf("errores en exclusivo: eA=%v eB=%v", eA, eB)
	}
	if vA.Verdict != "green" || vB.Verdict != "green" {
		t.Fatalf("mutation exclusivo debio serializarse sin colisionar: A=%s B=%s", vA.Verdict, vB.Verdict)
	}
	if elapsed < 350*time.Millisecond {
		t.Fatalf("esperaba ejecucion serializada (>=350ms), tomo %v", elapsed)
	}
}

func TestPrototipoOmiteMutationConNotaDeclarada(t *testing.T) {
	root := t.TempDir()
	gitExec(t, root, "init", "-b", "main")
	gitExec(t, root, "config", "user.name", "Test")
	gitExec(t, root, "config", "user.email", "test@example.com")

	yml := `schema: hoom/v1
project: proto
profile: go
policy: strict
base_branch: main
gates:
  build:
    cmd: "true"
  static:
    cmd: "true"
  test:
    cmd: "true"
  mutation:
    cmd: "exit 1"
`
	if err := os.WriteFile(filepath.Join(root, manifest.FileName), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := item.Add(root, item.Draft{Titulo: "Spike UI", Slug: "spike-ui", Tipo: "prototipo"}); err != nil {
		t.Fatal(err)
	}
	gitExec(t, root, "add", ".")
	gitExec(t, root, "commit", "-m", "init")

	wt := filepath.Join(root, ".hoom", "worktrees", "spike-ui")
	gitExec(t, root, "worktree", "add", "-b", "hoom/spike-ui", wt, "main")

	m, err := manifest.Load(wt, profiles.Resolve)
	if err != nil {
		t.Fatal(err)
	}
	v, _, err := Run(m, Options{})
	if err != nil {
		t.Fatalf("Run prototipo fallo: %v", err)
	}
	if v.Verdict != "green" {
		t.Fatalf("prototipo debio omitir mutation y quedar green, got %s: %+v", v.Verdict, v.Gates)
	}
	var mutGate *verdict.GateResult
	for i := range v.Gates {
		if v.Gates[i].Name == "mutation" {
			mutGate = &v.Gates[i]
		}
	}
	if mutGate == nil || mutGate.Status != verdict.StatusNoAplica || mutGate.Notes != gates.MotivoPrototipo {
		t.Fatalf("mutation debio ser no_aplica con MotivoPrototipo, got %+v", mutGate)
	}
	tieneNota := false
	for _, n := range v.Notes {
		if strings.Contains(n, "modo prototipo declarado") {
			tieneNota = true
		}
	}
	if !tieneNota {
		t.Fatalf("esperaba nota declarada de prototipo en v.Notes, got %v", v.Notes)
	}
}
