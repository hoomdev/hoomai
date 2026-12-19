package entorno

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewLocal_LeerYValidar(t *testing.T) {
	dir := t.TempDir()
	hoomDir := filepath.Join(dir, ".hoom")
	if err := os.MkdirAll(hoomDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hoomDir, ".gitignore"), []byte("local.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	content := "review:\n  provider: codex\n  model: fuerte\n  same_provider: true\n"
	if err := os.WriteFile(filepath.Join(hoomDir, "local.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := Leer(dir, []string{"test"})
	if err != nil {
		t.Fatalf("Leer fallo: %v", err)
	}
	if a.Review == nil || a.Review.Provider != "codex" || a.Review.Model != "fuerte" {
		t.Fatalf("Review inesperado: %+v", a.Review)
	}
	if a.Review.SameProvider == nil || !*a.Review.SameProvider {
		t.Fatalf("esperaba same_provider=true, got %+v", a.Review.SameProvider)
	}

	rev, err := LeerReview(dir)
	if err != nil {
		t.Fatalf("LeerReview fallo: %v", err)
	}
	if rev == nil || rev.Provider != "codex" || rev.Model != "fuerte" || rev.SameProvider == nil || !*rev.SameProvider {
		t.Fatalf("LeerReview inesperado: %+v", rev)
	}
}

func TestReviewLocal_ClaveDesconocidaYNoIgnorado(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	hoomDir := filepath.Join(dir, ".hoom")
	if err := os.MkdirAll(hoomDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Sin .gitignore debe fallar con ErrNoIgnorado.
	if err := os.WriteFile(filepath.Join(hoomDir, "local.yaml"), []byte("review:\n  provider: claude\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Leer(dir, []string{"test"}); err == nil || !strings.Contains(err.Error(), "no lo ignora") {
		t.Fatalf("esperaba error por no ignorado, got: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hoomDir, ".gitignore"), []byte("local.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Clave desconocida dentro de review:.
	if err := os.WriteFile(filepath.Join(hoomDir, "local.yaml"), []byte("review:\n  inventada: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Leer(dir, []string{"test"}); err == nil || !strings.Contains(err.Error(), "inventada") {
		t.Fatalf("esperaba error por clave desconocida en review, got: %v", err)
	}
}
