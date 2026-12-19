package servecmd

// Las acciones de la tarjeta (spec acciones-desde-la-tarjeta, C3). Cada una
// vuelve a derivar la tarjeta antes de actuar y llama a la MISMA funcion que
// su verbo: hoom agent / hoom review (lanzar), hoom spec approve (aprobar),
// hoom item save (guardar), hoom task discard (descartar) y hoom cockpit
// --task (abrir sesion). Ninguna recibe una columna: la columna la vuelve a
// calcular la evidencia.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/agentcmd"
	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/cockpitcmd"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/itemcmd"
	"github.com/hoomdev/hoomai/internal/lanzar"
	"github.com/hoomdev/hoomai/internal/pilotocmd"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/taskcmd"
)

// launchResp is the 202 of a launch: the envelope can be named at once.
type launchResp struct {
	EnvelopeID  string `json:"envelope_id"`
	Role        string `json:"role"`
	Provider    string `json:"provider"`
	TaskStarted bool   `json:"task_started"`
}

// decodeStrict reads an optional JSON body refusing unknown keys: an action
// body carries exactly what it says, and a "column" key is a 400. present
// reports whether there was a body at all.
func decodeStrict(r *http.Request, v any) (present bool, err error) {
	if r.Body == nil {
		return false, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return false, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return true, fmt.Errorf("cuerpo JSON invalido: %w", err)
	}
	// nothing may follow the object, not even a closing bracket: More only
	// looks inside the current value (finding 78f960)
	if _, err := dec.Token(); err != io.EOF {
		return true, fmt.Errorf("cuerpo JSON invalido: sobra contenido despues del objeto")
	}
	return true, nil
}

// cardOf derives the card of the request's slug: 400 with a slug of the wrong
// shape, 404 without a valid item.
func (s *Server) cardOf(w http.ResponseWriter, slug string) (boardcmd.Card, bool) {
	if !item.ValidSlug(slug) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slug invalido %q: minusculas, numeros y guiones", slug))
		return boardcmd.Card{}, false
	}
	c, err := boardcmd.CardFor(s.m.Dir, s.m.BaseBranch, s.m.FindingsBlockOn(), slug, time.Now().UTC())
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return boardcmd.Card{}, false
	}
	return c, true
}

// actionOf demands the action be on the card, and enabled, right now.
func actionOf(w http.ResponseWriter, c boardcmd.Card, id string) (boardcmd.Action, bool) {
	a, ok := c.Action(id)
	if !ok {
		writeError(w, http.StatusConflict, fmt.Sprintf("la tarjeta ya no esta donde la viste: ahora esta en %s (%s)", c.ColumnName, c.Plain))
		return a, false
	}
	if !a.Enabled {
		writeError(w, http.StatusConflict, a.Why)
		return a, false
	}
	return a, true
}

// evidenceDir is where the card's evidence lives: its task worktree, or the
// project.
func (s *Server) evidenceDir(c boardcmd.Card) string {
	if c.Evidence.Source == boardcmd.SourceWorktree {
		return filepath.Join(s.m.Dir, filepath.FromSlash(c.Evidence.Dir))
	}
	return s.m.Dir
}

// launch is "Pedir al <rol>", "Reanudar" and "Volver a lanzar": the envelope
// (or the review) runs in this process, with the same function as the CLI,
// and the answer is 202 as soon as its first record is on disk.
func (s *Server) launch(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !item.ValidSlug(slug) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slug invalido %q: minusculas, numeros y guiones", slug))
		return
	}
	var body struct {
		Action    string   `json:"action"`
		Provider  string   `json:"provider"`
		Model     string   `json:"model"`
		BudgetUSD *float64 `json:"budget_usd"`
		Pedido    string   `json:"pedido"`
		Effort    string   `json:"effort"`
		Lens      string   `json:"lens"`
		// what the dialog showed of the action: a card that changed while
		// it was open is refused, never launched with other values
		Vista *lanzar.Propuesta `json:"vista"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !boardcmd.IsRoleAction(body.Action) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("accion desconocida %q (validas: %s)", body.Action,
			strings.Join([]string{boardcmd.ActPedirArquitecto, boardcmd.ActPedirTestWriter, boardcmd.ActPedirWriter,
				boardcmd.ActPedirRefutador, boardcmd.ActPedirReviewer, boardcmd.ActReanudar, boardcmd.ActRelanzar}, ", ")))
		return
	}
	lens := strings.TrimSpace(body.Lens)
	if lens != "" && !lenteValida(lens) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("lente desconocida %q (validas: %s)", lens, strings.Join(reviewcmd.Lentes, ", ")))
		return
	}
	resp, code, err := s.start(r.Context(), slug, launchReq{Action: body.Action, Provider: body.Provider, Model: body.Model,
		BudgetUSD: body.BudgetUSD, Pedido: body.Pedido, Effort: body.Effort, Lens: lens, Vista: body.Vista})
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(resp)
}

// launchReq is one launch, from a person (the endpoint) or from the belt.
type launchReq struct {
	Action    string
	Provider  string
	Model     string
	BudgetUSD *float64
	Pedido    string
	Pilot     bool              // the belt launched it: its record says so
	Effort    string            // reasoning effort; every role action takes it
	Lens      string            // optional single lens override for reviewer
	Vista     *lanzar.Propuesta // what the dialog showed; nil = the belt
}

// start is the Studio's skin of the ONE launch function (lanzar.Lanzar): the
// endpoint and the belt go through the same checks as the card verbs of the
// terminal. Its own in-memory lock goes first (a launch the belt and a tab
// race for), then the card's file lock, which another process sees too. It
// answers when the envelope's first record is on disk (or with the HTTP code
// of why not), or when whoever asked (ctx) is gone: the job then goes on by
// itself, and the belt runs after it.
func (s *Server) start(ctx context.Context, slug string, req launchReq) (launchResp, int, error) {
	t, err := lanzar.Lanzar(ctx, lanzar.Params{
		Root: s.m.Dir, Manifest: s.m, Runs: s.runs, Grupo: &s.launches, ProviderExplicito: true,
		Candado: s.candado,
		Despues: func(antes boardcmd.Card, envelopeID string, log io.Writer) { s.belt(slug, antes, envelopeID, log) },
	}, slug, lanzar.Request{Action: req.Action, Provider: req.Provider, Model: req.Model, Effort: req.Effort,
		Lens: req.Lens, BudgetUSD: req.BudgetUSD, Pedido: req.Pedido, Pilot: req.Pilot, Vista: req.Vista})
	if err != nil {
		var r *lanzar.Rechazo
		if errors.As(err, &r) {
			return launchResp{}, r.Code, r
		}
		return launchResp{}, http.StatusInternalServerError, err
	}
	return launchResp{EnvelopeID: t.EnvelopeID, Role: t.Role, Provider: t.Provider, TaskStarted: t.TaskStarted}, 0, nil
}

// candado is the Studio's in-memory launch lock of a card.
func (s *Server) candado(slug string) (func(), bool) {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.launching[slug] {
		return nil, false
	}
	s.launching[slug] = true
	return func() {
		s.launchMu.Lock()
		delete(s.launching, slug)
		s.launchMu.Unlock()
	}, true
}

// belt is the autopilot of a card with `auto: hasta-humano`. When a job the
// Studio launched returns, it runs the pilot's turns (pilotocmd.Avanzar,
// over the pure boardcmd.Piloto), which launch through the SAME function
// as the endpoint; what it decided goes to the log of the job that closed.
// A job that never reached its first record, or a card without auto,
// leaves nothing in the log, as before.
func (s *Server) belt(slug string, before boardcmd.Card, envelopeID string, log io.Writer) {
	var closed *envelope.Record
	for _, dir := range []string{s.m.Dir, s.evidenceDir(before)} {
		for _, rec := range envelope.List(dir) {
			if rec.ID == envelopeID {
				r := rec
				closed = &r
			}
		}
		if closed != nil {
			break
		}
	}
	if closed == nil {
		return // no llego a su primer registro: no corrio nada
	}
	after, err := boardcmd.CardFor(s.m.Dir, s.m.BaseBranch, s.m.FindingsBlockOn(), slug, time.Now().UTC())
	if err != nil || after.Item.Auto != item.AutoHastaHumano {
		return
	}
	if _, err := pilotocmd.Avanzar(context.Background(), s.piloto(slug)); err != nil {
		fmt.Fprintf(log, "piloto automatico: se detiene: %s\n", err)
	}
}

// piloto is the Studio's skin of the pilot of a card: its launches go
// through start's same Params, and the job they launch runs the next turn
// when it ends.
func (s *Server) piloto(slug string) pilotocmd.Opciones {
	return pilotocmd.Opciones{Root: s.m.Dir, Manifest: s.m, Slug: slug, Lanzar: lanzar.Params{
		Root: s.m.Dir, Manifest: s.m, Runs: s.runs, Grupo: &s.launches, ProviderExplicito: true,
		Candado: s.candado,
		Despues: func(antes boardcmd.Card, envelopeID string, log io.Writer) { s.belt(slug, antes, envelopeID, log) },
	}}
}

// lineaDeDecision is the line of the pilot's first decision among its
// lines: the launch, the stop, the failed launch or the closing of
// findings — never the rule or the save that come before it.
func lineaDeDecision(lineas []string) string {
	for _, l := range lineas {
		for _, pre := range []string{"piloto automatico: pide al ", "piloto automatico: se detiene: ",
			"piloto automatico: no pudo lanzar al ", "piloto automatico: cierra "} {
			if strings.HasPrefix(l, pre) {
				return l
			}
		}
	}
	return ""
}

// approveCard is "Aprobar spec" from the card: `hoom spec approve` run in
// the card's evidence tree, signed by the git identity of that tree.
//
// autonomia-entre-firmas: with `auto: hasta-humano` on the card, approving
// runs the pilot's turn (pilotocmd.Avanzar), which launches the
// test-writer, and the answer gains `piloto`: the line of that first
// decision. Without auto it launches nothing and the answer is
// `{"approval": ..., "already": ...}` as before.
func (s *Server) approveCard(w http.ResponseWriter, name, slug string) {
	if slug != name {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("la tarjeta %q no es la del spec %q", slug, name))
		return
	}
	c, ok := s.cardOf(w, slug)
	if !ok {
		return
	}
	if _, ok := actionOf(w, c, boardcmd.ActAprobar); !ok {
		return
	}
	dir := s.evidenceDir(c)
	path := filepath.Join(dir, ".hoom", "specs", slug+".md")
	if _, err := os.Stat(path); err != nil {
		writeError(w, http.StatusNotFound, "spec no encontrado: "+slug)
		return
	}
	// measured against its card's tope (proporcion-por-riesgo)
	rec, already, err := approval.Aprobar(s.m, dir, path)
	if err != nil {
		writeError(w, codigoDeAprobar(err), err.Error())
		return
	}
	resp := map[string]any{"approval": rec, "already": already}
	if c.Item.Auto == item.AutoHastaHumano {
		res, err := pilotocmd.Avanzar(context.Background(), s.piloto(slug))
		linea := lineaDeDecision(res.Lineas)
		if err != nil {
			linea = "piloto automatico: se detiene: " + err.Error()
		}
		resp["piloto"] = linea
	}
	writeJSON(w, resp)
}

// codigoDeAprobar is the HTTP code of a failed approval: 409 for the
// refusal of a spec by its measure (approval.Negativa), as the other
// refused approvals (actionOf); 500 for anything else, as before.
func codigoDeAprobar(err error) int {
	var neg *approval.Negativa
	if errors.As(err, &neg) {
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// pathsBody is the body of save and discard: the paths the person saw.
type pathsBody struct {
	Paths *[]string `json:"paths"`
}

func readPaths(w http.ResponseWriter, r *http.Request) ([]string, bool) {
	var body pathsBody
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	if body.Paths == nil {
		writeError(w, http.StatusBadRequest, "faltan las rutas que viste (paths)")
		return nil, false
	}
	return append([]string{}, *body.Paths...), true
}

// save is "Guardar en git": `hoom item save <slug>` with the paths the person
// saw.
func (s *Server) save(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !item.ValidSlug(slug) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slug invalido %q: minusculas, numeros y guiones", slug))
		return
	}
	paths, ok := readPaths(w, r)
	if !ok {
		return
	}
	if _, ok := s.cardOf(w, slug); !ok {
		return
	}
	res, err := itemcmd.Save(s.m.Dir, s.m.BaseBranch, s.m.FindingsBlockOn(), slug, paths)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, res)
}

// discard is "Descartar cambios": `hoom task discard <slug> --yes` with the
// paths the person saw. Evidence is never discarded.
func (s *Server) discard(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !item.ValidSlug(slug) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slug invalido %q: minusculas, numeros y guiones", slug))
		return
	}
	paths, ok := readPaths(w, r)
	if !ok {
		return
	}
	c, ok := s.cardOf(w, slug)
	if !ok {
		return
	}
	if _, ok := actionOf(w, c, boardcmd.ActDescartar); !ok {
		return
	}
	res, err := taskcmd.Discard(s.m.Dir, slug, paths)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, res)
}

// session is "Abrir sesion": the tmux cockpit of the card's task, without
// attaching; creating it declares the writer in the item.
func (s *Server) session(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !item.ValidSlug(slug) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slug invalido %q: minusculas, numeros y guiones", slug))
		return
	}
	var body struct {
		Provider string `json:"provider"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Provider) == "" {
		writeError(w, http.StatusBadRequest, "falta el provider: desde el Studio la sesion no se autodetecta")
		return
	}
	c, ok := s.cardOf(w, slug)
	if !ok {
		return
	}
	if _, ok := actionOf(w, c, boardcmd.ActSesion); !ok {
		return
	}
	sess, err := cockpitcmd.Open(s.m.Dir, s.m.Project, cockpitcmd.Options{Provider: body.Provider, Task: slug, Mux: "tmux"}, s.cockpit)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, sess)
}

// terminal is "Ver terminal": what tmux already painted in the AI pane of
// the card's session. A read: no token, and it writes nothing.
func (s *Server) terminal(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if _, ok := s.cardOf(w, slug); !ok {
		return
	}
	// nosemgrep: trailofbits.go.invalid-usage-of-modified-variable.invalid-usage-of-modified-variable -- con error, Capture igual devuelve la sesion que miro, y la respuesta la conserva
	t, err := cockpitcmd.Capture(s.m.Dir, s.m.Project, slug, s.cockpit)
	if err != nil {
		t.Available, t.Text, t.Note = false, "", err.Error()
	}
	writeJSON(w, t)
}

func lenteValida(l string) bool {
	for _, ok := range reviewcmd.Lentes {
		if l == ok {
			return true
		}
	}
	return false
}

// createItem is `hoom item add`: creates a new card (.hoom/items/<slug>.yaml).
func (s *Server) createItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Titulo         string   `json:"titulo"`
		Tipo           string   `json:"tipo"`
		Prioridad      string   `json:"prioridad"`
		Riesgo         string   `json:"riesgo"`
		Pedido         string   `json:"pedido"`
		Slug           string   `json:"slug"`
		PresupuestoUSD   *float64 `json:"presupuesto_usd"`
		Auto             string   `json:"auto"`
		DependeDe        []string `json:"depende_de"`
		Padre            string   `json:"padre"`
		ReviewerProvider string   `json:"reviewer_provider"`
		ReviewerModel    string   `json:"reviewer_model"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Auto) != "" && body.PresupuestoUSD == nil {
		writeError(w, http.StatusBadRequest, item.ErrAutoSinPresupuesto.Error())
		return
	}
	it, err := item.Add(s.m.Dir, item.Draft{
		Titulo: body.Titulo, Tipo: body.Tipo, Prioridad: body.Prioridad,
		Riesgo: body.Riesgo, Pedido: body.Pedido, Slug: body.Slug,
		PresupuestoUSD: body.PresupuestoUSD, Auto: body.Auto,
		DependeDe: body.DependeDe, Padre: body.Padre,
		ReviewerProvider: body.ReviewerProvider, ReviewerModel: body.ReviewerModel,
	})
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, item.ErrExists) {
			code = http.StatusConflict
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, it)
}

// setCard is `hoom item set`: changes riesgo, auto, presupuesto_usd, topes,
// depende_de or padre of a card (never a column).
func (s *Server) setCard(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if !item.ValidSlug(slug) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("slug invalido %q: minusculas, numeros y guiones", slug))
		return
	}
	var body struct {
		Riesgo         *string   `json:"riesgo"`
		Auto           *string   `json:"auto"`
		PresupuestoUSD *float64  `json:"presupuesto_usd"`
		TopePalabras   *int      `json:"tope_palabras"`
		TopeCriterios  *int      `json:"tope_criterios"`
		Motivo           *string   `json:"motivo"`
		DependeDe        *[]string `json:"depende_de"`
		Padre            *string   `json:"padre"`
		ReviewerProvider *string   `json:"reviewer_provider"`
		ReviewerModel    *string   `json:"reviewer_model"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cambios := item.Cambios{
		Riesgo:           body.Riesgo,
		PresupuestoUSD:   body.PresupuestoUSD,
		TopePalabras:     body.TopePalabras,
		TopeCriterios:    body.TopeCriterios,
		TopeMotivo:       body.Motivo,
		DependeDe:        body.DependeDe,
		Padre:            body.Padre,
		ReviewerProvider: body.ReviewerProvider,
		ReviewerModel:    body.ReviewerModel,
	}
	if body.Auto != nil {
		a := strings.TrimSpace(*body.Auto)
		if a == itemcmd.AutoNo {
			a = ""
		}
		cambios.Auto = &a
	}
	res, err := itemcmd.SetCambios(s.m.Dir, s.m.BaseBranch, s.m.FindingsBlockOn(), slug, cambios, "")
	if err != nil {
		code := http.StatusConflict
		if strings.Contains(err.Error(), "no existe el item") {
			code = http.StatusNotFound
		} else if strings.Contains(err.Error(), "fuera del vocabulario") || strings.Contains(err.Error(), "mayor que 0") || strings.Contains(err.Error(), "falta ") || strings.Contains(err.Error(), "invalido") {
			code = http.StatusBadRequest
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, res)
}

// raiseFinding is `hoom finding raise`: promotes an open medium/low finding of
// the card to blocking with a mandatory human reason.
func (s *Server) raiseFinding(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	id := r.PathValue("id")
	var body struct {
		Reason string `json:"reason"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Reason) == "" {
		writeError(w, http.StatusBadRequest, "falta reason: nadie sube un hallazgo sin decir por que")
		return
	}
	c, ok := s.cardOf(w, slug)
	if !ok {
		return
	}
	sub, nueva, err := finding.Raise(s.evidenceDir(c), id, body.Reason)
	if err != nil {
		code := http.StatusConflict
		if strings.Contains(err.Error(), "no encontrado") {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	writeJSON(w, map[string]any{"subida": sub, "nueva": nueva})
}

// responderPreguntas records a person's answers to .hoom/specs/<slug>.preguntas.yaml
// and optionally relaunches the role that left the questions (arquitecto, writer,
// analista or designer; using warm --resume when applicable).
func (s *Server) responderPreguntas(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	var body struct {
		Respuestas        map[string]string `json:"respuestas"`
		Nota              string            `json:"nota"`
		Continuar         bool              `json:"continuar"`
		PermitirOtraRonda bool              `json:"permitir_otra_ronda"`
		Provider          string            `json:"provider"`
		Model             string            `json:"model"`
		Effort            string            `json:"effort"`
		BudgetUSD         *float64          `json:"budget_usd"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	c, ok := s.cardOf(w, slug)
	if !ok {
		return
	}
	saved, err := preguntas.ResponderConOpciones(s.evidenceDir(c), slug, body.Respuestas, body.Nota, "", body.PermitirOtraRonda)
	if err != nil {
		code := http.StatusBadRequest
		if strings.Contains(err.Error(), "no hay preguntas") {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	resp := map[string]any{"preguntas": saved}
	if body.Continuar {
		rol := lanzar.RolEsperandoRespuestas(s.m.Dir, slug)
		if rol == "" {
			rol = strings.TrimSpace(saved.Rol)
		}
		switch rol {
		case "writer":
			lr, code, lerr := s.start(r.Context(), slug, launchReq{
				Action:    boardcmd.ActPedirWriter,
				Provider:  body.Provider,
				Model:     body.Model,
				Effort:    body.Effort,
				BudgetUSD: body.BudgetUSD,
			})
			if lerr != nil {
				writeError(w, code, lerr.Error())
				return
			}
			resp["launch"] = lr
		case "analista", "designer":
			lr, code, lerr := s.relanzarRolDirecto(slug, rol, saved, body.Provider, body.Model, body.Effort, body.BudgetUSD)
			if lerr != nil {
				writeError(w, code, lerr.Error())
				return
			}
			resp["launch"] = lr
		default:
			lr, code, lerr := s.start(r.Context(), slug, launchReq{
				Action:    boardcmd.ActPedirArquitecto,
				Provider:  body.Provider,
				Model:     body.Model,
				Effort:    body.Effort,
				BudgetUSD: body.BudgetUSD,
			})
			if lerr != nil {
				writeError(w, code, lerr.Error())
				return
			}
			resp["launch"] = lr
		}
	}
	writeJSON(w, resp)
}

// relanzarRolDirecto relaunches a spec-writing role that does not have its own
// card action (analista, designer) after its .preguntas.yaml is answered.
func (s *Server) relanzarRolDirecto(slug, rol string, saved preguntas.Documento, provider, model, effort string, budget *float64) (launchResp, int, error) {
	id := envelope.NewID()
	prompt := fmt.Sprintf("Continua el trabajo de la tarjeta %s con las decisiones respondidas.\n\n%s", slug, saved.BloqueRespuestas())
	o := agentcmd.Options{
		Role:       rol,
		Provider:   strings.TrimSpace(provider),
		Task:       slug,
		Prompt:     prompt,
		Model:      strings.TrimSpace(model),
		Effort:     strings.TrimSpace(effort),
		EnvelopeID: id,
	}
	if budget != nil {
		o.BudgetUSD = *budget
		o.BudgetSet = true
	}
	if o.Provider != "" {
		if sid := lanzar.SesionPreguntasCaliente(s.m.Dir, slug, o.Provider, time.Now().UTC()); sid != "" {
			o.ResumeID = sid
		}
	}
	s.launches.Add(1)
	go func() {
		defer s.launches.Done()
		_, _ = agentcmd.Run(s.m.Dir, s.m.BaseBranch, o, io.Discard)
	}()
	return launchResp{EnvelopeID: id, Role: rol, Provider: o.Provider}, 0, nil
}

// estadoPilotoCola reports whether a multi-card queue pilot is currently
// running and the last finished ColaResultado.
func (s *Server) estadoPilotoCola(w http.ResponseWriter, r *http.Request) {
	s.colaMu.Lock()
	activa := s.colaActiva
	ultimo := s.colaUltimo
	s.colaMu.Unlock()
	writeJSON(w, map[string]any{"activa": activa, "ultimo": ultimo})
}

// iniciarPilotoCola starts pilotocmd.CorrerCola asynchronously from the Studio
// (same code path as `hoom piloto --cola` / `--disenar`).
func (s *Server) iniciarPilotoCola(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Concurrencia int     `json:"concurrencia"`
		Disenar      bool    `json:"disenar"`
		SoloDisenar  bool    `json:"solo_disenar"`
		MaxUSD       float64 `json:"max_usd"`
	}
	if _, err := decodeStrict(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Concurrencia < 0 {
		writeError(w, http.StatusBadRequest, "concurrencia debe ser mayor que 0")
		return
	}
	if body.MaxUSD < 0 {
		writeError(w, http.StatusBadRequest, "max_usd no puede ser negativo")
		return
	}
	s.colaMu.Lock()
	if s.colaActiva {
		s.colaMu.Unlock()
		writeError(w, http.StatusConflict, "ya hay un piloto de cola en curso")
		return
	}
	s.colaActiva = true
	s.colaMu.Unlock()

	conc := body.Concurrencia
	if conc == 0 {
		conc = s.m.AutonomiaOrDefault().Concurrencia
		if conc <= 0 {
			conc = pilotocmd.DefaultConcurrenciaCola
		}
	}
	s.launches.Add(1)
	go func() {
		defer s.launches.Done()
		res, _ := pilotocmd.CorrerCola(context.Background(), pilotocmd.ColaOpciones{
			Root:         s.m.Dir,
			Concurrencia: conc,
			Disenar:      body.Disenar,
			SoloDisenar:  body.SoloDisenar,
			MaxUSD:       body.MaxUSD,
			Lanzar:       lanzar.Params{Root: s.m.Dir, Runs: s.runs},
		})
		s.colaMu.Lock()
		rCopy := res
		s.colaUltimo = &rCopy
		s.colaActiva = false
		s.colaMu.Unlock()
	}()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":           true,
		"concurrencia": conc,
		"disenar":      body.Disenar || body.SoloDisenar,
		"solo_disenar": body.SoloDisenar,
	})
}
