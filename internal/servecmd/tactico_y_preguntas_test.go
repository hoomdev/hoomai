package servecmd

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/preguntas"
)

func TestEndpointsTacticosYPreguntas(t *testing.T) {
	dir := tbProyecto(t)
	s := newServer(t, dir)
	tok := s.Token()

	// 1. POST /api/items sin token -> 401
	rec := doPOST(t, s, "/api/items", "", []byte(`{"titulo":"Algo"}`), "application/json")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("sin token esperaba 401, dio %d", rec.Code)
	}

	// 2. POST /api/items con campo desconocido -> 400 (decodeStrict)
	rec = doPOST(t, s, "/api/items", tok, []byte(`{"titulo":"Algo","extra":1}`), "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("campo desconocido esperaba 400, dio %d: %s", rec.Code, rec.Body.String())
	}

	// 3. POST /api/items valido con depende_de y padre
	rec = doPOST(t, s, "/api/items", tok, []byte(`{"slug":"api-18","titulo":"API base","tipo":"feature","prioridad":"alta"}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("crear api-18 fallo %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPOST(t, s, "/api/items", tok, []byte(`{"slug":"app-15","titulo":"Comentarios","tipo":"feature","prioridad":"media","depende_de":["api-18"],"padre":"epica-1"}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("crear app-15 fallo %d: %s", rec.Code, rec.Body.String())
	}
	it, err := item.Load(dir, "app-15")
	if err != nil {
		t.Fatalf("Load app-15: %v", err)
	}
	if it.Padre != "epica-1" || len(it.DependeDe) != 1 || it.DependeDe[0] != "api-18" {
		t.Fatalf("esperaba padre=epica-1 depende_de=[api-18], dio %+v", it)
	}

	// 4. POST /api/board/{slug}/set actualiza riesgo y depende_de
	rec = doPOST(t, s, "/api/board/app-15/set", tok, []byte(`{"riesgo":"alto","depende_de":[]}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("set app-15 fallo %d: %s", rec.Code, rec.Body.String())
	}
	it, err = item.Load(dir, "app-15")
	if err != nil {
		t.Fatal(err)
	}
	if it.Riesgo != "alto" || len(it.DependeDe) != 0 {
		t.Fatalf("esperaba riesgo=alto y depende_de=[], dio riesgo=%q dep=%v", it.Riesgo, it.DependeDe)
	}

	// 5. POST /api/board/{slug}/findings/{id}/raise promueve hallazgo medium a high
	f, err := finding.Add(dir, "main", "medium", "reliability", "app.go", "con 404 queda en cargando", "reviewer@codex")
	if err != nil {
		t.Fatal(err)
	}
	rec = doPOST(t, s, "/api/board/app-15/findings/"+f.ID+"/raise", tok, []byte(`{"reason":"deja colgada la pantalla en 404"}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("raise finding fallo %d: %s", rec.Code, rec.Body.String())
	}
	// Subir sin reason -> 400
	rec = doPOST(t, s, "/api/board/app-15/findings/"+f.ID+"/raise", tok, []byte(`{"reason":""}`), "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("raise sin reason esperaba 400, dio %d", rec.Code)
	}

	// 6. POST /api/board/{slug}/responder guarda respuestas y actualiza preguntas
	tbEscribir(t, dir, ".hoom/specs/app-15.preguntas.yaml", "ronda: 1\nresumen: UX\npreguntas:\n  - id: P-1\n    texto: Donde?\n    opciones:\n      - Abajo\n      - Modal\n    recomendada: Abajo\n")
	rec = doPOST(t, s, "/api/board/app-15/responder", tok, []byte(`{"respuestas":{"P-1":"Abajo"},"nota":"sin animacion"}`), "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("responder fallo %d: %s", rec.Code, rec.Body.String())
	}
	doc, ok, err := preguntas.Load(dir, "app-15")
	if err != nil || !ok {
		t.Fatalf("Load preguntas: ok=%v err=%v", ok, err)
	}
	if !doc.Respondida() || doc.Preguntas[0].Respuesta != "Abajo" || doc.Nota != "sin animacion" {
		t.Fatalf("respuestas no guardadas bien: %+v", doc)
	}

	// 7. POST /api/board/{slug}/launch con lens invalida -> 400
	rec = doPOST(t, s, "/api/board/app-15/launch", tok, []byte(`{"action":"pedir-reviewer","lens":"inexistente"}`), "application/json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("lens invalida esperaba 400, dio %d: %s", rec.Code, rec.Body.String())
	}
	var errResp map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if !strings.Contains(errResp["error"], "lente") {
		t.Fatalf("mensaje esperado mencionando lente, dio %q", errResp["error"])
	}
}
