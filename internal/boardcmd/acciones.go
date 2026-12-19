package boardcmd

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/agents"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/modelos"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/valores"
)

// C3: what a person can do with the card. Everything here is part of Derive
// and stays pure: the page shows it and every action endpoint derives the
// card again before acting, so the rule lives once, in Go.

// stationRoles are the roles whose work a column is waiting for: running one
// of them on the card paints the ghost in the next column.
var stationRoles = map[string][]string{
	ColBacklog:    {"arquitecto"},
	ColArquitecto: {"arquitecto"},
	ColTestWriter: {"test-writer"},
	ColWriter:     {"writer"},
	ColReview:     {"reviewer", "writer"},
}

// accion is what the binary knows of an action id: its label (no accents;
// the page has its own), the role a "pedir" action launches, and whether only
// the expert mode shows it. Each action is defined here, once (finding
// 4ecf93); what depends on the card is decided in buildAction.
type accion struct {
	label  string
	role   string
	expert bool
}

var acciones = map[string]accion{
	ActPedirArquitecto: {label: "Pedir al arquitecto", role: "arquitecto"},
	ActPedirTestWriter: {label: "Pedir al test-writer", role: "test-writer"},
	ActPedirWriter:     {label: "Pedir al writer", role: "writer"},
	ActPedirReviewer:   {label: "Pedir al reviewer", role: "reviewer"},
	ActPedirRefutador:  {label: "Pedir al refutador", role: "refutador"},
	ActAprobar:         {label: "Aprobar spec"},
	ActIntegrar:        {label: "Integrar"},
	ActReanudar:        {label: "Reanudar"},
	ActRelanzar:        {label: "Volver a lanzar"},
	ActDescartar:       {label: "Descartar cambios", expert: true},
	ActGuardar:         {label: "Guardar"},
	ActSesion:          {label: "Abrir sesion", expert: true},
	ActTerminal:        {label: "Ver terminal", expert: true},
	ActResponder:       {label: "Responder preguntas"},
}

// ReviewLenses is how many passes the budget of a review is split among: the
// worst case, a review that runs every lens hoom review has (finding 285834).
const ReviewLenses = reviewcmd.CantidadDeLentes

// Why sentences of the actions, in the normal mode's words.
const (
	whyNoWorkspace = "la tarjeta no tiene su propio espacio de trabajo: desde el tablero solo se le pide trabajo a una tarjeta que lo tiene"
	whyNoProvider  = "ningun proveedor instalado puede tomar este trabajo"
	whyNoRun       = "el trabajo se corto antes de que el agente empezara: solo se puede volver a lanzar"
	whyNoSession   = "el agente no dejo una sesion que retomar: solo se puede volver a lanzar"
	whyReviewer    = "una revision cortada se vuelve a lanzar entera"
	whyBack        = "la tarjeta no vuelve atras: su columna la da la evidencia"
)

// WhySpecSinGuardar disables the test-writer while the card's spec is not in
// what its workspace saved, or differs from it: the blind tree is built from
// what is saved (verbos-de-la-tarjeta).
const WhySpecSinGuardar = "el spec tiene cambios sin guardar y el test-writer trabaja con lo guardado: guarda primero"

// Action returns the card's action with that id, if it has it.
func (c Card) Action(id string) (Action, bool) {
	for _, a := range c.Actions {
		if a.ID == id {
			return a, true
		}
	}
	return Action{}, false
}

// IsRoleAction reports whether an action launches a role.
func IsRoleAction(id string) bool {
	return acciones[id].role != "" || id == ActReanudar || id == ActRelanzar
}

// columnActions are the actions of the card's column, the primary first,
// without the ones the cap on the rounds of findings takes away
// (alTopeQuita).
func columnActions(ev Evidence, c Card) []string {
	var out []string
	for _, id := range accionesDeColumna(ev, c) {
		if !alTopeQuita(c, id) {
			out = append(out, id)
		}
	}
	return out
}

// accionesDeColumna are the actions of the card's column before the cap.
// In Review: pedir-reviewer when the review is missing, then, with findings
// that block, pedir-refutador when some of them reached no refutador
// (ciclo-lo-decide-hoom) and pedir-writer.
func accionesDeColumna(ev Evidence, c Card) []string {
	if c.Column != ColHecho && ev.Preguntas != nil && ev.Preguntas.Esperando() {
		if rolDePreguntas(ev) == "writer" {
			return []string{ActResponder, ActPedirWriter}
		}
		return []string{ActResponder, ActPedirArquitecto}
	}
	switch c.Column {
	case ColBacklog, ColArquitecto:
		return []string{ActPedirArquitecto}
	case ColTuAprobacion:
		return []string{ActAprobar, ActPedirArquitecto}
	case ColTestWriter:
		return []string{ActPedirTestWriter}
	case ColWriter:
		return []string{ActPedirWriter}
	case ColReview:
		var out []string
		if c.Evidence.ReviewRequired && c.Evidence.ReviewID == "" {
			out = append(out, ActPedirReviewer)
		}
		if len(c.Evidence.BlockingFindings) > 0 {
			if len(sinRefutar(ev)) > 0 {
				if c.Evidence.Riesgo == riesgo.Alto {
					out = append(out, ActPedirRefutador, ActPedirWriter)
				} else {
					out = append(out, ActPedirWriter, ActPedirRefutador)
				}
			} else {
				out = append(out, ActPedirWriter)
			}
		}
		return out
	case ColTuAceptacion:
		return []string{ActIntegrar}
	}
	return nil
}

// pilotActions are the role actions only the pilot launches from any
// column (Card.PilotActions), built like the card's own.
var pilotActions = []string{ActPedirTestWriter, ActPedirWriter, ActPedirReviewer, ActPedirRefutador}

// pilotActionsOf is Card.PilotActions: none when the card's work cannot be
// found, like its own actions.
func pilotActionsOf(ev Evidence, c Card) []Action {
	if ev.WorktreeInusable != "" {
		return nil
	}
	out := make([]Action, 0, len(pilotActions))
	for _, id := range pilotActions {
		out = append(out, buildAction(ev, c, id))
	}
	return out
}

// actionsOf is the card's action list: its column's, then the ones any card
// may have.
func actionsOf(ev Evidence, c Card) []Action {
	// without knowing where the card's work is, no action can act on it:
	// the card says why and offers none (finding e7ab69)
	if ev.WorktreeInusable != "" {
		return []Action{}
	}
	ids := columnActions(ev, c)
	if c.Interrupted != nil {
		for _, id := range []string{ActReanudar, ActRelanzar} {
			if !alTopeQuita(c, id) {
				ids = append(ids, id)
			}
		}
		if hasTask(ev) && len(discardable(ev)) > 0 {
			ids = append(ids, ActDescartar)
		}
	}
	if len(c.Unsynced) > 0 {
		ids = append(ids, ActGuardar)
	}
	if hasTask(ev) {
		ids = append(ids, ActSesion, ActTerminal)
	}
	out := make([]Action, 0, len(ids))
	for _, id := range ids {
		out = append(out, buildAction(ev, c, id))
	}
	return out
}

func buildAction(ev Evidence, c Card, id string) Action {
	def := acciones[id]
	a := Action{ID: id, Label: def.label, Expert: def.expert, Enabled: true, Providers: []ProviderOption{}, Paths: []string{}}
	switch id {
	case ActGuardar:
		a.Paths = porRuta(c.Unsynced)
	case ActDescartar:
		a.Paths = discardable(ev)
	case ActAprobar:
		a.Signer = ev.Signer
	}
	if IsRoleAction(id) {
		roleAction(ev, c, &a)
	}
	if id != ActSesion && id != ActTerminal && c.Running != nil {
		disable(&a, "espera a que termine "+quien(c.Running.Role)+" que esta trabajando")
	}
	if a.Enabled && IsRoleAction(id) {
		roleWhy(ev, c, &a)
	}
	return a
}

func disable(a *Action, why string) {
	if a.Enabled {
		a.Enabled, a.Why = false, why
	}
}

func quien(role string) string {
	if strings.TrimSpace(role) == "" {
		return "el agente"
	}
	return "el " + role
}

// roleAction fills what a role action proposes: role, request, budget and
// the providers that can take it.
func roleAction(ev Evidence, c Card, a *Action) {
	intr := c.Interrupted
	switch a.ID {
	case ActReanudar, ActRelanzar:
		if intr != nil {
			a.Role = intr.Role
		}
	default:
		a.Role = acciones[a.ID].role
	}
	switch a.ID {
	case ActReanudar:
		if intr != nil {
			a.Pedido = fmt.Sprintf("El trabajo anterior se corto en el paso %d de %d (%s). Revisa el arbol como quedo y termina lo que se te pidio.",
				intr.Step, intr.Steps, intr.Stage)
			a.ResumeID = sessionOf(ev, intr.RunID)
		}
	default:
		a.Pedido = defaultPedido(ev, c, a.Role)
	}
	// what the refutador's envelope records in hallazgos
	// (ciclo-lo-decide-hoom): the findings of its pedido, or, resuming, the
	// ones of the job it resumes
	if a.Role == "refutador" {
		if a.ID == ActReanudar && intr != nil {
			a.Hallazgos = copia(envelopeOf(ev, intr.EnvelopeID).Hallazgos)
		} else {
			a.Hallazgos = sinRefutar(ev)
		}
	}
	review := a.Role == "reviewer"
	var queda *float64 // what the card has left for this run (per lens in the review)
	if b := ev.Item.PresupuestoUSD; b != nil && c.Spend.RemainingUSD != nil {
		v := *c.Spend.RemainingUSD
		if review {
			v /= ReviewLenses
		}
		queda = &v
	}
	a.BudgetUSD = queda
	a.Providers = providerOptions(ev, c, a)
	proponerValores(ev, a, queda)
}

// proponerValores applies the order of the values to a role action: the
// project's hoom.yaml for the role, then what the card proposes today (its
// first provider that can, what it has left), then the provider's own. The
// provider marked default is hoom.yaml's when it is an option with ok.
func proponerValores(ev Evidence, a *Action, queda *float64) {
	lugar := valores.Lugar{BudgetUSD: queda}
	ok := map[string]bool{}
	for _, o := range a.Providers {
		ok[o.Name] = o.OK
		if o.Default {
			lugar.Provider = o.Name
		}
	}
	lugar.Puede = func(p string) bool { return ok[p] }
	// the declared riesgo of the card (proporcion-por-riesgo): gatherIn
	// already took the main checkout's, and alto when it cannot be read
	r := ev.Item.Riesgo
	if r == "" {
		r = riesgo.Normal
	}
	e := valores.ResolverConRiesgo(valores.Pedido{}, r, ev.Defaults[a.Role], lugar)
	a.Model, a.Nivel, a.Effort = e.Model, e.Nivel, e.Effort
	if a.Nivel != "" {
		// each option with the level translated for it: no screen shows a
		// level (proporcion-por-riesgo)
		for i := range a.Providers {
			a.Providers[i].Model = modelos.Traducir(a.Providers[i].Name, a.Nivel).Modelo
		}
	}
	a.TimeoutS = int(e.Timeout / time.Second)
	a.BudgetUSD = e.BudgetUSD
	a.Origen = e.Origen
	if e.Provider != "" && e.Provider != lugar.Provider {
		for i := range a.Providers {
			a.Providers[i].Default = a.Providers[i].Name == e.Provider
		}
	}
	// Card-level reviewer preference (main checkout) takes precedence over
	// project hoom.yaml / local.yaml when set on the card.
	if a.Role == "reviewer" {
		if rp := strings.TrimSpace(ev.Item.ReviewerProvider); rp != "" && ok[rp] {
			for i := range a.Providers {
				a.Providers[i].Default = a.Providers[i].Name == rp
			}
			a.Origen.Provider = valores.OrigenTarjeta
		}
		if rm := strings.TrimSpace(ev.Item.ReviewerModel); rm != "" {
			defProv := ""
			for _, o := range a.Providers {
				if o.Default {
					defProv = o.Name
					break
				}
			}
			tr := modelos.Traducir(defProv, rm)
			a.Model, a.Nivel = tr.Modelo, tr.Nivel
			a.Origen.Model = valores.OrigenTarjeta
			if a.Nivel != "" {
				for i := range a.Providers {
					a.Providers[i].Model = modelos.Traducir(a.Providers[i].Name, a.Nivel).Modelo
				}
			} else {
				for i := range a.Providers {
					a.Providers[i].Model = ""
				}
			}
		}
	}
}

// roleWhy disables a role action that cannot run now, in the contract's
// order: no workspace, no budget, no provider, and what resuming needs.
func roleWhy(ev Evidence, c Card, a *Action) {
	switch {
	case !hasTask(ev) && c.Column != ColBacklog:
		disable(a, whyNoWorkspace)
		return
	case a.Role == "test-writer" && (a.ID == ActPedirTestWriter || a.ID == ActRelanzar) && specSinGuardar(ev):
		// the blind tree is built from what is saved: an unsaved spec would
		// fail the envelope at its step 2, so the card says it first
		disable(a, WhySpecSinGuardar)
		return
	case ev.Item.PresupuestoUSD != nil && c.Spend.RemainingUSD != nil && *c.Spend.RemainingUSD <= 0:
		disable(a, fmt.Sprintf("se agoto el presupuesto de la tarjeta: se gastaron %s de %s USD",
			money(spentOf(c.Spend)), money(*ev.Item.PresupuestoUSD)))
		return
	case a.Role == "reviewer" && strings.TrimSpace(ev.Item.ReviewerProvider) != "":
		pinned := strings.TrimSpace(ev.Item.ReviewerProvider)
		found := false
		for _, p := range a.Providers {
			if p.Name == pinned {
				found = true
				break
			}
		}
		if !found {
			disable(a, fmt.Sprintf("el reviewer fijado en la tarjeta (%q) no esta instalado en esta maquina", pinned))
			return
		}
	}
	ok := false
	for _, p := range a.Providers {
		ok = ok || p.OK
	}
	if !ok {
		disable(a, whyNoProvider)
		return
	}
	if a.ID != ActReanudar || c.Interrupted == nil {
		return
	}
	intr := c.Interrupted
	switch {
	case intr.RunID == "":
		disable(a, whyNoRun)
	case sessionOf(ev, intr.RunID) == "":
		disable(a, whyNoSession)
	case envelopeOf(ev, intr.EnvelopeID).Isolated:
		disable(a, fmt.Sprintf("el %s trabaja a ciegas y su espacio ciego ya no existe: solo se puede volver a lanzar", intr.Role))
	case intr.Role == "reviewer":
		disable(a, whyReviewer)
	case !infoOf(ev, intr.Provider).Capabilities.Resume:
		disable(a, intr.Provider+" no puede retomar una sesion: solo se puede volver a lanzar")
	}
}

// specSinGuardar says whether the card's spec is among what its tree has
// not saved: missing from it, or different from it.
func specSinGuardar(ev Evidence) bool {
	spec := ev.SpecPath
	if ev.Source == SourceWorktree && ev.Dir != "" && ev.Dir != "." {
		spec = ev.Dir + "/" + ev.SpecPath
	}
	return containsStr(ev.Uncommitted, spec)
}

// providerOptions lists the installed providers as this action sees them.
func providerOptions(ev Evidence, c Card, a *Action) []ProviderOption {
	out := []ProviderOption{}
	only := ""
	if a.ID == ActReanudar && c.Interrupted != nil {
		only = c.Interrupted.Provider // la sesion es suya
	}
	review := a.Role == "reviewer"
	writers := append([]string{}, c.Providers.Declared...)
	if c.Providers.Writer != "" {
		writers = append(writers, c.Providers.Writer)
	}
	for _, info := range ev.Providers {
		if !info.Installed || (only != "" && info.Name != only) {
			continue
		}
		o := ProviderOption{Name: info.Name, OK: true, Budget: info.Capabilities.Budget, MinBudgetUSD: info.MinBudgetUSD}
		perRun := 0.0
		if a.BudgetUSD != nil {
			perRun = *a.BudgetUSD
		}
		switch {
		case !info.Capabilities.SystemPrompt:
			o.OK, o.Why = false, info.Name+" no puede recibir el contrato del rol"
		case ev.Item.PresupuestoUSD != nil && info.MinBudgetUSD > 0 && perRun < info.MinBudgetUSD:
			o.OK, o.Why = false, fmt.Sprintf("quedan %s USD y %s necesita al menos %s USD por run",
				money(perRun), info.Name, money(info.MinBudgetUSD))
		case review && containsStr(writers, info.Name):
			autorizado := ev.ReviewSameProvider || strings.EqualFold(strings.TrimSpace(ev.Item.ReviewerProvider), info.Name)
			if autorizado {
				o.SameProvider = true
				o.Note = "mismo proveedor en sesion nueva y aislada (sin historial ni memoria del writer)"
			} else {
				o.OK, o.Why = false, info.Name+" escribio el codigo: la revision tiene que ser de otro proveedor"
			}
		}
		out = append(out, o)
	}
	def := -1
	if a.ID == ActRelanzar && c.Interrupted != nil {
		for i, o := range out {
			if o.OK && o.Name == c.Interrupted.Provider {
				def = i
			}
		}
	}
	// For reviewer, prefer a cross-provider OK option over a same-provider one
	// unless the card explicitly pinned a provider (proponerValores handles that).
	if def < 0 && review {
		for i, o := range out {
			if o.OK && !o.SameProvider {
				def = i
				break
			}
		}
	}
	for i, o := range out {
		if def < 0 && o.OK {
			def = i
		}
	}
	if def >= 0 {
		out[def].Default = true
	}
	return out
}

// defaultPedido is the request the dialog proposes for a role.
func defaultPedido(ev Evidence, c Card, role string) string {
	spec := specOf(ev)
	switch role {
	case "arquitecto":
		p := fmt.Sprintf("Escribi el spec %s de la tarjeta %q.", spec, ev.Item.Titulo)
		if pedido := strings.TrimSpace(ev.Item.Pedido); pedido != "" {
			p += "\nPedido: " + pedido
		}
		if ev.Preguntas != nil && ev.Preguntas.Respondida() {
			if ev.Preguntas.PermitirOtraRonda && ev.Preguntas.Ronda < preguntas.MaxRondaAmpliada {
				p += "\n\n" + ev.Preguntas.BloqueRespuestas() + "\nYa tenes las respuestas: escribi el spec completo en " + spec + " (solo si aun queda una ambiguedad critica podes abrir una ronda 2 con permitir_otra_ronda: true)."
			} else {
				p += "\n\n" + ev.Preguntas.BloqueRespuestas() + "\nYa tenes las respuestas: escribi el spec completo en " + spec + " sin abrir otra ronda de preguntas."
			}
		}
		return p
	case "test-writer":
		p := "Escribi los tests que citan los criterios de " + spec + " que todavia no tienen prueba"
		if len(ev.Untraced) > 0 {
			p += ": " + strings.Join(ev.Untraced, ", ")
		}
		return p + "."
	case "writer":
		if c.Column == ColReview && len(c.Evidence.BlockingFindings) > 0 {
			return PedidoCorreccion(c.Evidence.BlockingFindings)
		}
		p := "Implementa " + spec + " hasta que hoom verify --spec " + spec + " de verde."
		if ev.Preguntas != nil && ev.Preguntas.Respondida() && rolDePreguntas(ev) == "writer" {
			p += "\n\n" + ev.Preguntas.BloqueRespuestas() + "\nYa tenes las respuestas de bloqueo: continua la implementacion sin abrir otra pausa de preguntas."
		}
		return p
	case "refutador":
		// the refutador builds its own pedido: the next round's, with the
		// blocking findings no refutador received
		if ids := sinRefutar(ev); len(ids) > 0 {
			return PedidoRondaRefutador(c.Rondas.Hechas+1, ev.Item.Slug, ids)
		}
	}
	return ""
}

// rolDePreguntas returns the role that left the card's current questions:
// the explicit Rol field of .preguntas.yaml if present, else the role of the
// newest StatusWaitingAnswers envelope.
func rolDePreguntas(ev Evidence) string {
	if ev.Preguntas != nil && strings.TrimSpace(ev.Preguntas.Rol) != "" {
		return strings.TrimSpace(ev.Preguntas.Rol)
	}
	var best *envelope.Record
	for i := range ev.Envelopes {
		rec := ev.Envelopes[i].Record
		if rec.Status != envelope.StatusWaitingAnswers || rec.Role == "" {
			continue
		}
		if best == nil || rec.EndedAt.After(best.EndedAt) || rec.StartedAt.After(best.StartedAt) {
			r := rec
			best = &r
		}
	}
	if best != nil {
		return best.Role
	}
	return ""
}

// discardable are the card's unsynced paths inside its workspace and outside
// its .hoom/: evidence is append-only and never goes back.
func discardable(ev Evidence) []string {
	out := []string{}
	if !hasTask(ev) || ev.Dir == "." || ev.Dir == "" {
		return out
	}
	pre, hoom := ev.Dir+"/", ev.Dir+"/.hoom/"
	for _, p := range sortedCopy(ev.Uncommitted) {
		if strings.HasPrefix(p, pre) && !strings.HasPrefix(p, hoom) {
			out = append(out, p)
		}
	}
	return out
}

// dropsOf says, for every other column, what dropping the card there does.
func dropsOf(ev Evidence, c Card) []Drop {
	out := []Drop{}
	at := columnIndex(c.Column)
	primary := ""
	if ids := columnActions(ev, c); len(ids) > 0 {
		primary = ids[0]
	}
	for i, col := range Columns {
		switch {
		case i == at:
			continue
		case i < at:
			out = append(out, Drop{Column: col.ID, Why: whyBack})
		case i == at+1 && primary != "":
			out = append(out, Drop{Column: col.ID, Action: primary})
		case i == at+1:
			out = append(out, Drop{Column: col.ID, Why: c.Plain})
		default:
			out = append(out, Drop{Column: col.ID, Why: "primero tiene que llegar a " + Columns[at+1].Name + ": " + c.Plain})
		}
	}
	return out
}

// ghostOf is the card in the next column while a role of its station works.
func ghostOf(c Card) *Ghost {
	r := c.Running
	if r == nil || !containsStr(stationRoles[c.Column], r.Role) {
		return nil
	}
	at := columnIndex(c.Column)
	if at < 0 || at+1 >= len(Columns) {
		return nil
	}
	return &Ghost{Column: Columns[at+1].ID, Role: r.Role, Provider: r.Provider, EnvelopeID: r.EnvelopeID,
		RunID: r.RunID, Stage: r.Stage, Step: r.Step, Steps: r.Steps}
}

// declaredOf are the providers of the item's interactive sessions, distinct,
// in order of appearance.
func declaredOf(ev Evidence) []string {
	out := []string{}
	for _, s := range ev.Item.Sesiones {
		if !containsStr(out, s.Provider) {
			out = append(out, s.Provider)
		}
	}
	return out
}

func columnIndex(id string) int {
	for i, col := range Columns {
		if col.ID == id {
			return i
		}
	}
	return -1
}

func sessionOf(ev Evidence, runID string) string {
	if runID == "" {
		return ""
	}
	for _, r := range ev.Runs {
		if r.Meta.ID == runID {
			return r.Meta.ProviderSessionID
		}
	}
	return ""
}

func envelopeOf(ev Evidence, id string) envelope.Record {
	for _, e := range ev.Envelopes {
		if e.Record.ID == id {
			return e.Record
		}
	}
	return envelope.Record{}
}

func infoOf(ev Evidence, name string) providers.Info {
	for _, info := range ev.Providers {
		if info.Name == name {
			return info
		}
	}
	return providers.Info{}
}

// WritesSpecs reports whether a role writes specs (and so takes no --spec).
func WritesSpecs(role string) bool {
	r, err := agents.Lookup(role)
	return err == nil && r.Scope == agents.ScopeSpecs
}

func spentOf(s Spend) float64 {
	if s.CostUSD == nil {
		return 0
	}
	return *s.CostUSD
}

// money prints an amount the way providers.Usage does: no scientific
// notation, no tail of zeros.
func money(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
