package preguntas

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func escribirDocTest(t *testing.T, dir, slug string, doc Documento) {
	t.Helper()
	raw, err := encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	p := Path(dir, slug)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRonda2OptIn(t *testing.T) {
	dir := t.TempDir()
	doc1 := Documento{
		Rol:     "arquitecto",
		Ronda:   1,
		Resumen: "primera ronda",
		Preguntas: []Pregunta{
			{ID: "P1", Texto: "Estilo?", Opciones: []string{"A", "B"}, Recomendada: "A"},
		},
	}
	escribirDocTest(t, dir, "demo", doc1)

	// Responder sin permitir_otra_ronda: ronda 2 sigue prohibida.
	if _, err := Responder(dir, "demo", map[string]string{"P1": "A"}, "", ""); err != nil {
		t.Fatalf("Responder: %v", err)
	}
	doc2 := doc1
	doc2.Ronda = 2
	raw2, _ := yaml.Marshal(doc2)
	if _, err := Parse(raw2); err == nil {
		t.Fatal("ronda 2 sin permitir_otra_ronda debe fallar")
	}

	// ResponderConOpciones(..., true) habilita ronda 2 (y nunca ronda 3).
	escribirDocTest(t, dir, "demo", doc1)
	resp, err := ResponderConOpciones(dir, "demo", map[string]string{"P1": "B"}, "ok", "", true)
	if err != nil {
		t.Fatalf("ResponderConOpciones: %v", err)
	}
	if !resp.PermitirOtraRonda || resp.Rol != "arquitecto" {
		t.Fatalf("campos inesperados: %+v", resp)
	}
	doc2.PermitirOtraRonda = true
	raw2b, _ := yaml.Marshal(doc2)
	if _, err := Parse(raw2b); err != nil {
		t.Fatalf("ronda 2 con permitir_otra_ronda debe pasar: %v", err)
	}
	doc3 := doc2
	doc3.Ronda = 3
	raw3, _ := yaml.Marshal(doc3)
	if _, err := Parse(raw3); err == nil {
		t.Fatal("ronda 3 siempre debe fallar")
	}
}
