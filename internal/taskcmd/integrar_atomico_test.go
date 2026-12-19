package taskcmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/verdict"
)

func gitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func setupReadyTask(t *testing.T, slug, tipo string, mutationNoAplica bool) (string, string) {
	t.Helper()
	root := t.TempDir()
	gitCmd(t, root, "init", "-b", "main")
	gitCmd(t, root, "config", "user.name", "Test")
	gitCmd(t, root, "config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(root, "hoom.yaml"), []byte("schema: hoom/v1\nproject: demo\nprofile: go\npolicy: strict\nbase_branch: main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".hoom"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hoom", ".gitignore"), []byte("worktrees/\ncache/\nruns/\nenvelopes/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := item.Add(root, item.Draft{Titulo: "Tarea " + slug, Slug: slug, Tipo: tipo}); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, root, "add", ".")
	gitCmd(t, root, "commit", "-m", "init")

	if err := Start(root, slug, "main"); err != nil {
		t.Fatal(err)
	}
	wt := worktreeDir(root, slug)
	if err := os.WriteFile(filepath.Join(wt, "feature.txt"), []byte("hola "+slug+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, wt, "add", "feature.txt")
	gitCmd(t, wt, "commit", "-m", "feat: "+slug)

	snap := gitx.Snapshot(wt, "main")
	gatesRes := []verdict.GateResult{
		{Name: "test", Required: true, Status: verdict.StatusPass},
	}
	if mutationNoAplica {
		gatesRes = append(gatesRes, verdict.GateResult{Name: "mutation", Required: true, Status: verdict.StatusNoAplica})
	}
	v := &verdict.Verdict{
		Project: "demo", Profile: "go", Policy: "strict",
		Git:   snap,
		Gates: gatesRes,
		Spec:  ".hoom/specs/" + slug + ".md",
	}
	v.Finalize()
	if _, err := verdict.Write(wt, v); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, wt, "add", ".hoom/verdicts")
	gitCmd(t, wt, "commit", "-m", "verdict")
	return root, wt
}

func TestReady_PrototipoPermiteMutationNoAplica(t *testing.T) {
	root, _ := setupReadyTask(t, "proto-ok", "prototipo", true)
	if err := Ready(root, "proto-ok", "main"); err != nil {
		t.Fatalf("prototipo con mutation=no_aplica debio pasar Ready, got: %v", err)
	}

	// En feature normal, mutation=no_aplica sigue bloqueando con ReadySinCierre.
	rootNorm, _ := setupReadyTask(t, "feat-no", "feature", true)
	if err := Ready(rootNorm, "feat-no", "main"); err == nil || !strings.Contains(err.Error(), "verify --cierre") {
		t.Fatalf("feature normal con mutation=no_aplica debio pedir cierre, got: %v", err)
	}
}

func TestIntegrarAtomico_MergeArchivaYBorraRama(t *testing.T) {
	root, wt := setupReadyTask(t, "pago-uno", "feature", false)

	res, err := IntegrarAtomico(root, "pago-uno", "main", IntegrarOpciones{Merge: true, BorrarRama: true})
	if err != nil {
		t.Fatalf("IntegrarAtomico --merge fallo: %v", err)
	}
	if !res.Merged || !res.BranchDeleted || !res.Archived || res.SealedCount == 0 {
		t.Fatalf("resultado inesperado: %+v", res)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatalf("el worktree debio borrarse: %v", err)
	}
	if st := gitCmd(t, root, "status", "--porcelain"); st != "" {
		t.Fatalf("el checkout principal debio quedar limpio, got:\n%s", st)
	}
	if _, err := os.Stat(filepath.Join(root, "feature.txt")); err != nil {
		t.Fatalf("feature.txt debio integrarse en main: %v", err)
	}
	it, err := item.Load(root, "pago-uno")
	if err != nil || it.HechoEn == nil || it.CommitFinal == "" {
		t.Fatalf("item debio marcarse hecho: %+v err=%v", it, err)
	}
}

func TestIntegrarAtomico_RechazaDirtyYAbortaConflicto(t *testing.T) {
	root, wt := setupReadyTask(t, "conflicto-uno", "feature", false)

	// 1) Checkout principal sucio -> rechaza antes de mutar nada.
	if err := os.WriteFile(filepath.Join(root, "sucio.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := IntegrarAtomico(root, "conflicto-uno", "main", IntegrarOpciones{Merge: true}); err == nil || !strings.Contains(err.Error(), "sin commitear") {
		t.Fatalf("esperaba error por arbol sucio, got: %v", err)
	}
	_ = os.Remove(filepath.Join(root, "sucio.txt"))

	// 2) Conflicto real en feature.txt -> aborta merge limpio y deja worktree e item intactos.
	if err := os.WriteFile(filepath.Join(root, "feature.txt"), []byte("contenido conflictivo en main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, root, "add", "feature.txt")
	gitCmd(t, root, "commit", "-m", "main diverge")

	if _, err := IntegrarAtomico(root, "conflicto-uno", "main", IntegrarOpciones{Merge: true}); err == nil || !strings.Contains(err.Error(), "conflicto") {
		t.Fatalf("esperaba error de conflicto, got: %v", err)
	}
	if st := gitCmd(t, root, "status", "--porcelain"); st != "" {
		t.Fatalf("tras abortar conflicto el checkout principal debio quedar limpio, got:\n%s", st)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("el worktree debio quedar intacto tras conflicto: %v", err)
	}
	if it, _ := item.Load(root, "conflicto-uno"); it.HechoEn != nil {
		t.Fatal("el item no debio marcarse hecho tras conflicto")
	}
}
