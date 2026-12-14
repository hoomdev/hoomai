package lanzar_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/lanzar"
	"github.com/hoomdev/hoomai/internal/runcmd"
)

func TestSesionPreguntasCaliente(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)

	runID := "20261214T145700Z_run1111"
	if err := os.MkdirAll(filepath.Join(root, ".hoom", "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	metaRaw, err := json.Marshal(runcmd.Meta{
		ID:                runID,
		Provider:          "claude",
		Role:              "arquitecto",
		Task:              "app-15",
		ProviderSessionID: "sess-warm-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".hoom", "runs", runID+".meta.json"), metaRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	rec := envelope.Record{
		ID:        "20261214T145800Z_aaaa1111",
		Role:      "arquitecto",
		Provider:  "claude",
		Task:      "app-15",
		RunID:     runID,
		Status:    envelope.StatusWaitingAnswers,
		Stage:     "preguntas",
		StartedAt: now.Add(-3 * time.Minute),
		UpdatedAt: now.Add(-2 * time.Minute),
		EndedAt:   now.Add(-2 * time.Minute),
	}
	if err := envelope.Cerrar(root, rec); err != nil {
		t.Fatal(err)
	}

	if got := lanzar.SesionPreguntasCaliente(root, "app-15", "claude", now); got != "sess-warm-123" {
		t.Fatalf("dentro de 4m y mismo provider debe reusar sess-warm-123, dio %q", got)
	}
	if got := lanzar.SesionPreguntasCaliente(root, "app-15", "codex", now); got != "" {
		t.Fatalf("otro provider no debe reusar sesion, dio %q", got)
	}
	if got := lanzar.SesionPreguntasCaliente(root, "app-15", "claude", now.Add(5*time.Minute)); got != "" {
		t.Fatalf("pasados los 4m el cache ya no esta caliente, debe devolver vacio, dio %q", got)
	}
}
