package item

import (
	"testing"
)

func TestReviewerConfigYPrototipo(t *testing.T) {
	dir := t.TempDir()
	it, err := Add(dir, Draft{
		Titulo:           "Experimento UI",
		Tipo:             "prototipo",
		Riesgo:           "normal",
		ReviewerProvider: "codex",
		ReviewerModel:    "fuerte",
	})
	if err != nil {
		t.Fatalf("Add prototipo con reviewer fallo: %v", err)
	}
	if it.Tipo != "prototipo" {
		t.Fatalf("esperaba tipo prototipo, got %q", it.Tipo)
	}
	if it.ReviewerProvider != "codex" || it.ReviewerModel != "fuerte" {
		t.Fatalf("reviewer inesperado: %q / %q", it.ReviewerProvider, it.ReviewerModel)
	}

	prov, mod, err := ReviewerDe(dir, it.Slug)
	if err != nil {
		t.Fatalf("ReviewerDe fallo: %v", err)
	}
	if prov != "codex" || mod != "fuerte" {
		t.Fatalf("ReviewerDe got (%q, %q)", prov, mod)
	}

	// Cambiar limpia reviewer cuando se pasa "".
	vacio := ""
	nuevoMod := "medio"
	_, updated, _, err := Cambiar(dir, it.Slug, Cambios{
		ReviewerProvider: &vacio,
		ReviewerModel:    &nuevoMod,
	})
	if err != nil {
		t.Fatalf("Cambiar fallo: %v", err)
	}
	if updated.ReviewerProvider != "" || updated.ReviewerModel != "medio" {
		t.Fatalf("Cambiar inesperado: %q / %q", updated.ReviewerProvider, updated.ReviewerModel)
	}
}
