package lanzar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/runcmd"
)

func escribirMetaTest(t *testing.T, root string, meta runcmd.Meta) {
	t.Helper()
	dir := filepath.Join(root, ".hoom", "runs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, meta.ID+".meta.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSesionWriterCaliente(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()
	slug := "pago-rapido"

	escribirMetaTest(t, root, runcmd.Meta{
		ID:                "run-1",
		Provider:          "claude",
		Task:              slug,
		Role:              "writer",
		ProviderSessionID: "sess-warm-1",
		EndedAt:           now.Add(-1 * time.Minute),
	})
	if err := envelope.Write(root, envelope.Record{
		ID:        "env-1",
		Role:      "writer",
		Provider:  "claude",
		Task:      slug,
		RunID:     "run-1",
		Stage:     "verify",
		Status:    envelope.StatusNotDeliverable,
		StartedAt: now.Add(-2 * time.Minute),
		EndedAt:   now.Add(-1 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	// Dentro de CacheCaliente (4m) + mismo proveedor resumible -> retorna sess-warm-1.
	if got := SesionWriterCaliente(root, slug, "claude", now); got != "sess-warm-1" {
		t.Fatalf("esperaba sess-warm-1, got %q", got)
	}
	// Otro proveedor -> vacio.
	if got := SesionWriterCaliente(root, slug, "codex", now); got != "" {
		t.Fatalf("otro proveedor no debe retomar sesion, got %q", got)
	}
	// Fuera de la ventana de 4 minutos -> vacio.
	if got := SesionWriterCaliente(root, slug, "claude", now.Add(preguntas.CacheCaliente+time.Minute)); got != "" {
		t.Fatalf("sesion fria no debe retomarse, got %q", got)
	}

	// Si el ultimo sobre del writer fue corte de scope -> nunca retoma.
	if err := envelope.Write(root, envelope.Record{
		ID:        "env-2",
		Role:      "writer",
		Provider:  "claude",
		Task:      slug,
		RunID:     "run-1",
		Stage:     "scope",
		Status:    envelope.StatusNotDeliverable,
		StartedAt: now.Add(-30 * time.Second),
		EndedAt:   now.Add(-10 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	if got := SesionWriterCaliente(root, slug, "claude", now); got != "" {
		t.Fatalf("sobre cortado en scope no debe retomarse, got %q", got)
	}
}

func TestRolEsperandoRespuestas(t *testing.T) {
	root := t.TempDir()
	if got := RolEsperandoRespuestas(root, "inexistente"); got != "" {
		t.Fatalf("sin sobres esperaba vacio, got %q", got)
	}
	now := time.Now().UTC()
	if err := envelope.Write(root, envelope.Record{
		ID:        "env-wait-1",
		Role:      "writer",
		Provider:  "claude",
		Task:      "t1",
		Status:    envelope.StatusWaitingAnswers,
		StartedAt: now.Add(-time.Minute),
		EndedAt:   now,
	}); err != nil {
		t.Fatal(err)
	}
	if got := RolEsperandoRespuestas(root, "t1"); got != "writer" {
		t.Fatalf("esperaba writer, got %q", got)
	}
}
