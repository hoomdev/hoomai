package preguntascmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/gittest"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/profiles"
)

func setupRepo(t *testing.T) (*manifest.Manifest, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		if len(args) > 0 && args[0] == "init" {
			gittest.ApagarMantenimiento(t, dir)
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("config", "user.email", "test@hoom.dev")
	runGit("config", "user.name", "hoom test")
	if err := os.WriteFile(filepath.Join(dir, "hoom.yaml"), []byte("schema: hoom/v1\nproject: demo\nbase_branch: main\ngates:\n  test:\n    required: true\n    cmd: \"true\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "specs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hoom", ".gitignore"), []byte(hoomfs.GitignoreBody()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := item.Add(dir, item.Draft{Slug: "app-15", Titulo: "Comentarios", Tipo: "feature", Prioridad: "media"}); err != nil {
		t.Fatal(err)
	}
	raw := "ronda: 1\nresumen: UX\npreguntas:\n  - id: P-1\n    texto: Donde va el corazon?\n    opciones:\n      - Abajo\n      - Arriba\n    recomendada: Abajo\n  - id: P-2\n    texto: Como cargan los comentarios?\n    opciones:\n      - 20 y Ver mas\n      - Todos\n    recomendada: 20 y Ver mas\n"
	if err := os.WriteFile(filepath.Join(dir, ".hoom", "specs", "app-15.preguntas.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "init")
	m, err := manifest.Load(dir, profiles.Resolve)
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func TestPreguntasShowYResponderCLI(t *testing.T) {
	m, dir := setupRepo(t)

	// show texto
	var out bytes.Buffer
	if err := RunPreguntas(m, []string{"show", "app-15"}, strings.NewReader(""), &out, false); err != nil {
		t.Fatalf("show: %v", err)
	}
	if !strings.Contains(out.String(), "P-1:") || !strings.Contains(out.String(), "(Recomendada)") {
		t.Fatalf("show inesperado:\n%s", out.String())
	}

	// show --json
	out.Reset()
	if err := RunPreguntas(m, []string{"show", "--json", "app-15"}, strings.NewReader(""), &out, false); err != nil {
		t.Fatalf("show --json: %v", err)
	}
	var doc preguntas.Documento
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("show --json invalido: %v\n%s", err, out.String())
	}
	if len(doc.Preguntas) != 2 {
		t.Fatalf("esperaba 2 preguntas, dio %d", len(doc.Preguntas))
	}

	// responder mezclando --resp y --recomendadas + --nota
	out.Reset()
	err := RunPreguntas(m, []string{"responder", "--resp", "P-1=Arriba", "--recomendadas", "--nota", "simple", "app-15"}, strings.NewReader(""), &out, false)
	if err != nil {
		t.Fatalf("responder: %v", err)
	}
	saved, ok, err := preguntas.Load(dir, "app-15")
	if err != nil || !ok {
		t.Fatalf("Load: ok=%v err=%v", ok, err)
	}
	if saved.Preguntas[0].Respuesta != "Arriba" || saved.Preguntas[1].Respuesta != "20 y Ver mas" || saved.Nota != "simple" {
		t.Fatalf("respuestas guardadas inesperadas: %+v", saved)
	}
}
