package servecmd

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/preguntas"
)

func TestRFCVelocidad_ItemsReviewerPrototipoYCola(t *testing.T) {
	atPATH(t, nil)
	dir := tbProyecto(t)
	s := newServer(t, dir)
	t.Cleanup(s.waitLaunches)

	// 1) POST /api/items con tipo prototipo + reviewer_provider + reviewer_model.
	rec := atPedir(t, "RFC-A2-C3", s, http.MethodPost, "/api/items", s.Token(),
		`{"titulo":"Experimento","slug":"exp-1","tipo":"prototipo","reviewer_provider":"codex","reviewer_model":"fuerte"}`)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("POST /api/items fallo (%d): %s", rec.Code, rec.Body.String())
	}
	it, err := item.Load(dir, "exp-1")
	if err != nil {
		t.Fatal(err)
	}
	if it.Tipo != "prototipo" || it.ReviewerProvider != "codex" || it.ReviewerModel != "fuerte" {
		t.Fatalf("item creado inesperado: %+v", it)
	}

	// 2) POST /api/board/{slug}/set limpia reviewer_provider y actualiza modelo.
	rec = atPedir(t, "RFC-A2", s, http.MethodPost, "/api/board/exp-1/set", s.Token(),
		`{"reviewer_provider":"","reviewer_model":"medio"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /set fallo (%d): %s", rec.Code, rec.Body.String())
	}
	it, err = item.Load(dir, "exp-1")
	if err != nil {
		t.Fatal(err)
	}
	if it.ReviewerProvider != "" || it.ReviewerModel != "medio" {
		t.Fatalf("set reviewer inesperado: %+v", it)
	}

	// 3) GET y POST /api/piloto/cola.
	rec = atPedir(t, "RFC-B1", s, http.MethodGet, "/api/piloto/cola", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/piloto/cola fallo (%d): %s", rec.Code, rec.Body.String())
	}
	rec = atPedir(t, "RFC-B1", s, http.MethodPost, "/api/piloto/cola", s.Token(), `{"concurrencia":2,"disenar":false}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/piloto/cola fallo (%d): %s", rec.Code, rec.Body.String())
	}
	s.waitLaunches()
	rec = atPedir(t, "RFC-B1", s, http.MethodGet, "/api/piloto/cola", "", "")
	var est struct {
		Activa bool `json:"activa"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &est); err != nil || est.Activa {
		t.Fatalf("tras waitLaunches cola debio quedar inactiva: %s err=%v", rec.Body.String(), err)
	}

	// 4) POST /api/board/{slug}/responder guarda permitir_otra_ronda: true (sin continuar).
	pPath := preguntas.Path(dir, "exp-1")
	if err := os.MkdirAll(filepath.Dir(pPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pPath, []byte("ronda: 1\nrol: writer\npreguntas:\n  - id: P1\n    texto: Formato?\n    opciones: [JSON, YAML]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = atPedir(t, "RFC-F3", s, http.MethodPost, "/api/board/exp-1/responder", s.Token(),
		`{"respuestas":{"P1":"JSON"},"continuar":false,"permitir_otra_ronda":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /responder fallo (%d): %s", rec.Code, rec.Body.String())
	}
	doc, ok, err := preguntas.Load(dir, "exp-1")
	if err != nil || !ok || !doc.PermitirOtraRonda || doc.Rol != "writer" || doc.RespondidaEn == nil || doc.RespondidaEn.After(time.Now().Add(time.Minute)) {
		t.Fatalf("documento respondido inesperado: %+v ok=%v err=%v", doc, ok, err)
	}
}
