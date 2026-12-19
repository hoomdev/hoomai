package agentcmd

import (
	"testing"

	"github.com/hoomdev/hoomai/internal/agents"
)

func TestWriterAllowPreguntasScope(t *testing.T) {
	role, err := agents.Lookup("writer")
	if err != nil {
		t.Fatal(err)
	}
	pol := PolicyFor(nil, role)

	// Sin AllowPreguntas, cualquier archivo bajo .hoom/specs/ esta denegado.
	if ok, _ := allowedBy(".hoom/specs/demo.preguntas.yaml", pol); ok {
		t.Fatal("sin AllowPreguntas el writer no puede escribir .preguntas.yaml")
	}
	if ok, _ := allowedBy(".hoom/specs/demo.md", pol); ok {
		t.Fatal("el writer nunca puede escribir .md en .hoom/specs/")
	}

	// Con AllowPreguntas acotado a la tarea, SOLO permite ese .preguntas.yaml exacto.
	pol.AllowPreguntas = ".hoom/specs/demo.preguntas.yaml"
	if ok, why := allowedBy(".hoom/specs/demo.preguntas.yaml", pol); !ok {
		t.Fatalf("con AllowPreguntas deberia permitir .hoom/specs/demo.preguntas.yaml, got: %s", why)
	}
	if ok, _ := allowedBy(".hoom/specs/demo.md", pol); ok {
		t.Fatal("con AllowPreguntas el spec .md debe seguir denegado")
	}
	if ok, _ := allowedBy(".hoom/specs/otra.preguntas.yaml", pol); ok {
		t.Fatal("con AllowPreguntas otro .preguntas.yaml debe seguir denegado")
	}
}
