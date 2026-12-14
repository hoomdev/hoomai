package preguntas

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndResponder(t *testing.T) {
	dir := t.TempDir()
	raw := `ronda: 1
resumen: "La API ya tiene corazones y comentarios para APP-15."
preguntas:
  - id: P-1
    texto: "¿Dónde van el corazón y los comentarios?"
    opciones:
      - "Al final del recuerdo"
      - "En pestaña aparte"
    recomendada: "Al final del recuerdo"
  - id: P-2
    texto: "¿Cuándo cambia el corazón en pantalla?"
    opciones:
      - "Al instante"
      - "Al confirmarse"
    recomendada: "Al instante"
subtareas_propuestas:
  - slug: app-15-corazones
    titulo: "Corazones en recuerdo"
    riesgo: normal
`
	if err := os.MkdirAll(filepath.Join(dir, ".hoom", "specs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(dir, "app-15"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, ok, err := Load(dir, "app-15")
	if err != nil || !ok {
		t.Fatalf("Load: ok=%v err=%v", ok, err)
	}
	if !doc.Esperando() || doc.Pendientes() != 2 {
		t.Fatalf("expected 2 pending questions, got esperando=%v pendientes=%d", doc.Esperando(), doc.Pendientes())
	}

	if _, err := Responder(dir, "app-15", map[string]string{"P-1": "Al final del recuerdo"}, "", "arquitecto"); err == nil {
		t.Fatal("expected refusal when rol != \"\"")
	}
	if _, err := Responder(dir, "app-15", map[string]string{"P-1": "Al final del recuerdo"}, "", ""); err == nil {
		t.Fatal("expected error when P-2 is missing")
	}

	ans, err := Responder(dir, "app-15", map[string]string{
		"P-1": "Al final del recuerdo",
		"P-2": "Al instante",
	}, "Mantener el estilo actual", "")
	if err != nil {
		t.Fatalf("Responder: %v", err)
	}
	if !ans.Respondida() || ans.Esperando() || ans.Pendientes() != 0 {
		t.Fatalf("expected answered state, got respondida=%v esperando=%v pendientes=%d", ans.Respondida(), ans.Esperando(), ans.Pendientes())
	}
	bloque := ans.BloqueRespuestas()
	if !strings.Contains(bloque, "P-1") || !strings.Contains(bloque, "Al instante") || !strings.Contains(bloque, "Mantener el estilo actual") {
		t.Fatalf("unexpected BloqueRespuestas:\n%s", bloque)
	}
}

func TestParseCaps(t *testing.T) {
	if _, err := Parse([]byte("ronda: 2\npreguntas:\n  - id: P-1\n    texto: algo\n")); err == nil {
		t.Fatal("expected error for ronda > 1")
	}
	if _, err := Parse([]byte("ronda: 1\npreguntas: []\n")); err == nil {
		t.Fatal("expected error for empty preguntas")
	}
}
