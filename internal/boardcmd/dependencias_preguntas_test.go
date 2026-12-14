package boardcmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/gittest"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/preguntas"
)

func TestDependenciasResueltasEnBuild(t *testing.T) {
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
	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "items"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hoom", ".gitignore"), []byte(hoomfs.GitignoreBody()), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := item.Add(dir, item.Draft{Slug: "api-18", Titulo: "API reacciones", Tipo: "feature", Prioridad: "alta"}); err != nil {
		t.Fatal(err)
	}
	if _, err := item.Add(dir, item.Draft{
		Slug: "app-15", Titulo: "App comentarios", Tipo: "feature", Prioridad: "media",
		DependeDe: []string{"api-18"}, Padre: "epica-social",
	}); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "init")

	now := time.Now().UTC()
	b, err := Build(dir, "main", "high", now)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	var c *Card
	for i := range b.Columns {
		for j := range b.Columns[i].Cards {
			if b.Columns[i].Cards[j].Slug == "app-15" {
				c = &b.Columns[i].Cards[j]
			}
		}
	}
	if c == nil || c.Dependencias == nil {
		t.Fatalf("app-15 debe traer Dependencias: %#v", c)
	}
	if c.Dependencias.Lista || len(c.Dependencias.Faltan) != 1 || c.Dependencias.Faltan[0] != "api-18" {
		t.Fatalf("api-18 aun no esta Hecho, esperaba faltan=[api-18] lista=false: %+v", c.Dependencias)
	}
	if c.Item.Padre != "epica-social" {
		t.Fatalf("padre esperado epica-social, dio %q", c.Item.Padre)
	}

	// Marcar api-18 como hecho y volver a construir.
	if _, err := item.MarkDone(dir, "api-18", "1111111111111111111111111111111111111111", now); err != nil {
		t.Fatal(err)
	}
	b2, err := Build(dir, "main", "high", now)
	if err != nil {
		t.Fatalf("Build 2: %v", err)
	}
	var c2 *Card
	for i := range b2.Columns {
		for j := range b2.Columns[i].Cards {
			if b2.Columns[i].Cards[j].Slug == "app-15" {
				c2 = &b2.Columns[i].Cards[j]
			}
		}
	}
	if c2 == nil || c2.Dependencias == nil || !c2.Dependencias.Lista || len(c2.Dependencias.Faltan) != 0 {
		t.Fatalf("con api-18 hecho, app-15 debe quedar lista=true faltan=[]: %+v", c2.Dependencias)
	}
}

func TestPreguntasPendientesYRespondidasEnDerive(t *testing.T) {
	ev := bdArbol(bdEv())
	ev.SpecExists = false
	ev.Criteria = nil
	ev.Approval = ""
	ev.Verdict = nil
	ev.GreenVerdicts = nil
	ev.Preguntas = &preguntas.Documento{
		Ronda:   1,
		Resumen: "Definir UX",
		Preguntas: []preguntas.Pregunta{
			{ID: "P-1", Texto: "Donde va el corazon?", Opciones: []string{"Arriba", "Abajo"}, Recomendada: "Abajo"},
		},
	}

	c := Derive(ev)
	if c.Column != ColBacklog {
		t.Fatalf("sin spec sigue en Backlog, dio %s", c.Column)
	}
	if !c.WaitingHuman || !c.NeedsDecision {
		t.Fatalf("con preguntas abiertas debe marcar WaitingHuman y NeedsDecision")
	}
	if c.Pelota.Grupo != GrupoTeToca {
		t.Fatalf("con preguntas abiertas debe subir a TE TOCA, dio %q", c.Pelota.Grupo)
	}
	if c.Pelota.Paso.Accion != ActResponder {
		t.Fatalf("paso esperado %q, dio %q", ActResponder, c.Pelota.Paso.Accion)
	}
	if _, ok := c.Action(ActResponder); !ok {
		t.Fatalf("debe ofrecer accion %q", ActResponder)
	}

	// Ahora respondidas: vuelve a ofrecer pedir-arquitecto con bloque de respuestas en Pedido.
	ev.Preguntas.Preguntas[0].Respuesta = "Abajo"
	ev.Preguntas.RespondidaPor = "hoom test <test@hoom.dev>"
	t0 := bdT0
	ev.Preguntas.RespondidaEn = &t0
	c2 := Derive(ev)
	if c2.Pelota.Grupo != GrupoEnCola {
		t.Fatalf("con preguntas respondidas en Backlog vuelve a EN COLA, dio %q", c2.Pelota.Grupo)
	}
	act, ok := c2.Action(ActPedirArquitecto)
	if !ok {
		t.Fatalf("debe ofrecer pedir-arquitecto")
	}
	if !strings.Contains(act.Pedido, "P-1") || !strings.Contains(act.Pedido, "Abajo") {
		t.Fatalf("el pedido al arquitecto debe incluir las respuestas guardadas: %q", act.Pedido)
	}
}
