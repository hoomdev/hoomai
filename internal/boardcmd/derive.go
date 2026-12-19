package boardcmd

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/agents"
	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/taskcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// pedidoHint is the placeholder the commands print where the request goes:
// the same one the envelope refuses on purpose, so copying it verbatim can
// never burn a run.
const pedidoHint = `"<pedido>"`

// Derive computes the card from its evidence. Pure: no disk, no clock of its
// own (ev.Now), no git — the same Evidence always gives the same Card.
func Derive(ev Evidence) Card {
	c := Card{
		Slug:      ev.Item.Slug,
		Item:      ev.Item,
		Evidence:  meter(ev),
		Unsynced:  porRuta(ev.Uncommitted),
		Spend:     spend(ev),
		Red:       red(ev),
		Preguntas: ev.Preguntas,
	}
	if c.Red != nil {
		c.Red.Esperado = rojoEsperadoDe(ev)
	}
	c.Running, c.Interrupted = liveness(ev)
	c.Column, c.Missing, c.Next, c.Plain = column(ev)
	if c.Missing == nil {
		c.Missing = []string{}
	}
	// the cap on the rounds of findings (ciclo-lo-decide-hoom): the column
	// stays, and its reason goes first
	c.Rondas = rondasDe(ev, c.Column, c.Evidence.BlockingFindings)
	if c.Rondas.AlTope {
		c.Missing = append([]string{c.Rondas.Razon}, c.Missing...)
		c.Plain, c.Next = c.Rondas.Razon, AccionAlTope
	}
	for _, col := range Columns {
		if col.ID == c.Column {
			c.ColumnName = col.Name
			c.WaitingHuman = col.Human
		}
	}
	if c.Column != ColHecho && ev.Preguntas != nil && ev.Preguntas.Esperando() {
		c.WaitingHuman = true
		n := ev.Preguntas.Pendientes()
		switch {
		case n == 1:
			c.Plain = "espera tu respuesta a 1 pregunta de diseno"
		case n > 1:
			c.Plain = fmt.Sprintf("espera tus respuestas a %d preguntas de diseno", n)
		default:
			c.Plain = "espera tu decision sobre subtareas propuestas"
		}
		c.Next = "hoom preguntas responder " + ev.Item.Slug
		c.Missing = append([]string{"preguntas de diseno pendientes: " + preguntas.RelPath(ev.Item.Slug)}, c.Missing...)
	}
	c.NeedsDecision = c.WaitingHuman || c.Interrupted != nil
	c.Meter = meterOf(ev, c.Column, c.Evidence)
	c.Providers = crewOf(ev, c.Evidence.ReviewID)
	c.Providers.Declared = declaredOf(ev)
	c.Actions = actionsOf(ev, c)
	c.PilotActions = pilotActionsOf(ev, c)
	c.Drops = dropsOf(ev, c)
	c.Ghost = ghostOf(c)
	c.Doctor = DoctorOf(ev, c)
	c.Historica = ev.Item.HechoEn == nil && ev.Item.Historico != "" && ev.HistoricaSostenida
	c.Pendientes = pendientesDe(ev)
	c.Pelota = PelotaDe(&c, Piel{})
	return c
}

// column walks the requirements in order and stops at the FIRST one the
// evidence does not meet: that is the station where the work is pending. The
// last value is the same main reason in the normal mode's words.
func column(ev Evidence) (string, []string, string, string) {
	s := ev.Item.Slug
	spec := specOf(ev)
	withTask := hasTask(ev)
	task := ""
	if withTask {
		task = " --task " + s
	}

	if ev.Item.HechoEn != nil {
		return ColHecho, []string{}, "", "terminada: su cierre quedo registrado"
	}
	// a card from before the cabin is done while the evidence its historico
	// names still holds it; when it stops holding, the card derives like any
	// other and the doctor says why (historia-en-el-tablero)
	if ev.Item.Historico != "" && ev.HistoricaSostenida {
		return ColHecho, []string{}, "", "terminada antes de la cabina: la sostiene " + ev.Item.Historico
	}
	// with a workspace it cannot use, nothing else about the card can be
	// read: it stops here and says why, never as a card with no workspace
	// (findings 6aeb17, 966474). The why names the branch, which git lets
	// carry control and direction characters: it goes escaped (finding
	// 49af1d)
	if ev.WorktreeInusable != "" {
		return ColBacklog, []string{"el espacio de trabajo de la tarjeta no se puede usar: " + textoSeguro(ev.WorktreeInusable)}, "hoom task list",
			"el espacio de trabajo de la tarjeta no se puede usar"
	}
	arquitecto := "hoom agent --role arquitecto" + task + " " + pedidoHint
	if !ev.SpecExists {
		next := "hoom task start " + s
		if withTask {
			next = arquitecto
		}
		return ColBacklog, []string{"no hay spec: " + spec}, next, "falta el spec de la tarjeta"
	}
	if len(ev.LintIssues) > 0 {
		return ColArquitecto, append([]string{}, ev.LintIssues...), arquitecto,
			"el spec no esta completo (" + count(len(ev.LintIssues), "problema", "problemas") + " de formato)"
	}
	if ev.Approval != approval.StatusApproved {
		motivo, plain := "el spec no tiene aprobacion humana", "el spec espera tu aprobacion"
		if ev.Approval == approval.StatusInvalidated {
			motivo = "el spec cambio despues de tu aprobacion"
			plain = "el spec cambio despues de tu aprobacion: hay que aprobarlo de nuevo"
		}
		return ColTuAprobacion, []string{motivo}, "hoom spec approve " + spec, plain
	}
	if len(ev.Untraced) > 0 {
		return ColTestWriter, []string{"criterios sin test: " + strings.Join(ev.Untraced, ", ")},
			"hoom agent --role test-writer" + task + " --spec " + spec + " " + pedidoHint,
			fmt.Sprintf("faltan pruebas para %d de %d criterios", len(ev.Untraced), len(ev.Criteria))
	}
	writer := "hoom agent --role writer" + task + " --spec " + spec + " " + pedidoHint
	v := ev.Verdict
	switch {
	case v == nil:
		return ColWriter, []string{"no hay veredicto de la tarjeta: hoom verify --spec " + spec}, writer,
			"falta verificar el trabajo contra el spec"
	case v.Verdict != "green":
		return ColWriter, []string{redReason(v)}, writer, plainVerdict(v)
	case ev.Fingerprint == "" || v.Git.ChangeFingerprint != ev.Fingerprint:
		return ColWriter, []string{"el codigo cambio despues del ultimo verde"}, writer,
			"el codigo cambio despues del ultimo verde"
	}

	// Green with the current fingerprint: the acceptance conditions, all of
	// them, in the order the spec fixes. Every one that fails is listed.
	var missing, plains []string
	next := ""
	fail := func(motivo, plain, cmd string) {
		missing = append(missing, motivo)
		plains = append(plains, plain)
		if next == "" {
			next = cmd
		}
	}
	if lines, required := reviewRequired(ev, v, efectivoEv(ev)); required {
		switch id, atrasada := reviewState(ev); {
		case id != "":
		case atrasada != nil:
			fail(fmt.Sprintf("la review %s cubre hasta %s y el codigo cambio despues", atrasada.ID, short12(atrasada.Hasta)),
				"falta revisar lo nuevo desde la ultima review",
				"hoom review"+task+" --spec "+spec+" --delta")
		default:
			motivo, plain := faltaReview(efectivoEv(ev), lines, umbralProductoEv(ev))
			fail(motivo, plain, "hoom review"+task+" --spec "+spec)
		}
	}
	if ids := blocking(ev); len(ids) > 0 {
		plain := fmt.Sprintf("hay %d hallazgos que bloquean", len(ids))
		if len(ids) == 1 {
			plain = "hay 1 hallazgo que bloquea"
		}
		var nombrados []string
		for _, f := range juzgadas(ev) {
			if f.Bloquea {
				nombrados = append(nombrados, conMotivo(f))
			}
		}
		fail("hallazgos abiertos que bloquean: "+strings.Join(nombrados, ", "), plain,
			"hoom finding resolve "+ids[0]+` --as corregido|refutado --evidence "..."`)
	}
	if len(ev.UnreadableFindings) > 0 {
		fail("hallazgos que no se pueden leer (su tarea y severidad son desconocidas): "+strings.Join(ev.UnreadableFindings, "; "),
			"hay hallazgos que no se pueden leer", "hoom finding list")
	}
	if gateStatus(v, "spec_approved") != verdict.StatusPass {
		fail("el veredicto no trae spec_approved en pass",
			"hay que verificar de nuevo: el ultimo verde no incluye la aprobacion del spec",
			"hoom verify --spec "+spec)
	}
	switch gateStatus(v, finding.GateName) {
	case verdict.StatusPass:
	case "":
		fail(`falta el gate findings_open: agrega "findings: { block_on: high }" a hoom.yaml y vuelve a verificar`,
			"el proyecto no declara que hallazgos bloquean",
			`agrega "findings: { block_on: high }" a hoom.yaml y corre hoom verify --spec `+spec)
	default:
		fail("el veredicto no trae findings_open en pass",
			"hay que verificar de nuevo: el control de hallazgos no paso",
			"hoom verify --spec "+spec)
	}
	switch {
	case !withTask:
		fail("cerrar exige la tarea: hoom task start "+s, "falta el espacio de trabajo de la tarjeta", "hoom task start "+s)
	case ev.ReadyErr != "":
		accion := readyAction(ev.ReadyErr, s)
		if ev.ReadyKind == taskcmd.ReadyTopePendientes {
			accion = "hoom finding list --open"
		}
		fail(ev.ReadyErr, plainReady(ev.ReadyKind), accion)
	}
	if len(missing) > 0 {
		plain := plains[0]
		if rest := len(plains) - 1; rest > 0 {
			plain += " (y " + count(rest, "pendiente", "pendientes") + " mas)"
		}
		return ColReview, missing, next, plain
	}
	return ColTuAceptacion, []string{"falta tu aceptacion: hoom task done " + s}, "hoom task done " + s,
		"espera tu aceptacion para integrar"
}

func specOf(ev Evidence) string {
	if ev.SpecPath != "" {
		return ev.SpecPath
	}
	return ".hoom/specs/" + ev.Item.Slug + ".md"
}

func hasTask(ev Evidence) bool { return ev.Worktree || ev.Source == SourceWorktree }

// reviewOf returns the newest review record that covers the card's code.
func reviewOf(ev Evidence) string {
	id, _ := reviewState(ev)
	return id
}

// reviewState returns the newest review record that covers the card's code:
// its task, a verdict_id that is a complete green verdict of the card (a
// review of a tree that never went green reviewed nothing), a chain of 4-lens
// records back to a completa, and nothing but documentation changed in the
// card's tree after its hasta. When none covers it, atrasada is the record
// --delta would continue (the newest encadenable one still in HEAD's
// history) when it meets all of that but the last: only then is a --delta
// the way out. A record without hasta (older than review-por-diferencia) or
// parcial never covers anything.
func reviewState(ev Evidence) (id string, atrasada *reviewcmd.Record) {
	green := map[string]bool{}
	for _, gid := range ev.GreenVerdicts {
		green[gid] = true
	}
	byID := map[string]reviewcmd.Record{}
	for _, r := range ev.Reviews {
		byID[r.ID] = r
	}
	var bestAt, deltaAt int64
	delta := -1 // the record --delta would continue
	for i, r := range ev.Reviews {
		tail, ok := ev.ReviewTails[r.ID]
		if r.Task != ev.Item.Slug || !ok || !tail.Ancestro {
			continue
		}
		at := r.CreatedAt.UnixNano()
		if reviewcmd.Encadenable(r) && (delta < 0 || at >= deltaAt) {
			delta, deltaAt = i, at
		}
		if tail.Codigo || !green[r.VerdictID] || !cadenaValida(ev, r, byID, ev.Item.Slug, efectivoEv(ev)) {
			continue
		}
		if id == "" || at >= bestAt {
			id, bestAt = r.ID, at
		}
	}
	if id != "" || delta < 0 {
		return id, nil
	}
	p := ev.Reviews[delta]
	if green[p.VerdictID] && cadenaValida(ev, p, byID, ev.Item.Slug, efectivoEv(ev)) {
		return "", &ev.Reviews[delta]
	}
	return "", nil
}

// cadenaValida follows desde_review back to a completa: every record on the
// way is of the card's task, has the lenses the rule asks for the card (its
// effective riesgo, lentesPedidasPara) or more, and a hasta, and each delta
// starts exactly where the record it continues ended. A missing link breaks
// it. A record older than ciclo-de-review-acotado (no riesgo) counts with
// its lenses like any other.
func cadenaValida(ev Evidence, r reviewcmd.Record, byID map[string]reviewcmd.Record, slug, efectivo string) bool {
	for pasos := 0; pasos <= len(byID); pasos++ {
		if r.Task != slug || r.Hasta == "" {
			return false
		}
		switch r.Cobertura {
		case reviewcmd.CoberturaCompleta:
			return containsAll(r.Lenses, lentesPedidasPara(ev, r, nil, efectivo))
		case reviewcmd.CoberturaDelta:
			prev, ok := byID[r.DesdeReview]
			if !ok || prev.Hasta != r.Desde {
				return false
			}
			if !containsAll(r.Lenses, lentesPedidasPara(ev, r, &prev, efectivo)) {
				return false
			}
			r = prev
		default:
			return false
		}
	}
	return false
}

// short12 is a sha as the board prints it.
func short12(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// blocking lists the open findings of the card that block, with the ONE
// definition of blocking (finding.Bloquea).
func blocking(ev Evidence) []string {
	out := []string{}
	for _, f := range juzgadas(ev) {
		if f.Bloquea {
			out = append(out, f.ID)
		}
	}
	return out
}

func gateStatus(v *verdict.Verdict, name string) string {
	for _, g := range v.Gates {
		if g.Name == name {
			return g.Status
		}
	}
	return ""
}

// failedGates are the required gates of v that failed, in its order.
func failedGates(v *verdict.Verdict) []string {
	var failed []string
	for _, g := range v.Gates {
		if g.Required && (g.Status == verdict.StatusFail || g.Status == verdict.StatusError) {
			failed = append(failed, g.Name)
		}
	}
	return failed
}

// redReason names the required gates that failed, in the verdict's order.
func redReason(v *verdict.Verdict) string {
	failed := failedGates(v)
	switch len(failed) {
	case 0:
		return "veredicto rojo"
	case 1:
		return "veredicto rojo: fallo el gate " + failed[0]
	default:
		return "veredicto rojo: fallaron los gates " + strings.Join(failed, ", ")
	}
}

// readyAction takes the action a taskcmd.Ready message already carries.
func readyAction(msg, slug string) string {
	if i := strings.Index(msg, "Accion: "); i >= 0 {
		return strings.TrimSpace(msg[i+len("Accion: "):])
	}
	return "hoom task done " + slug
}

// meter is the evidence the card shows, segment by segment.
func meter(ev Evidence) CardEvidence {
	m := CardEvidence{
		Source: ev.Source, Dir: ev.Dir, Spec: specOf(ev), SpecExists: ev.SpecExists,
		LintIssues: nonNil(ev.LintIssues), Criteria: len(ev.Criteria),
		Untraced: nonNil(ev.Untraced), Approval: ev.Approval,
		BlockingFindings: blocking(ev), ReadyKind: ev.ReadyKind,
	}
	if ev.SpecExists && len(ev.LintIssues) == 0 {
		m.Traced = len(ev.Criteria) - len(ev.Untraced)
	}
	if v := ev.Verdict; v != nil {
		m.VerdictID, m.Verdict = v.ID, v.Verdict
		m.FingerprintMatch = ev.Fingerprint != "" && v.Git.ChangeFingerprint == ev.Fingerprint
		_, m.ReviewRequired = reviewRequired(ev, v, efectivoEv(ev))
	}
	m.ReviewID = reviewOf(ev)
	if m.ReviewID != "" {
		m.ReviewRuta = ev.Archivados[".hoom/"+reviewcmd.RecordsDir+"/"+m.ReviewID+".json"]
	}
	r := riesgoDe(ev, ev.Verdict)
	m.Riesgo, m.RiesgoMotivo = r.Efectivo, r.Motivo
	if v := ev.Verdict; v != nil && v.Tamano != nil {
		t := *v.Tamano
		m.Tamano = &t
	}
	return m
}

// liveness answers "who is working on this card right now" from the
// envelopes and runs whose owner Gather found alive — and labels the open
// envelopes whose owner is gone, without closing them.
func liveness(ev Evidence) (*Running, *Interrupted) {
	var run *Running
	var intr *Interrupted
	for _, e := range ev.Envelopes {
		rec := e.Record
		if rec.Done() {
			continue
		}
		if e.Alive {
			cand := &Running{EnvelopeID: rec.ID, RunID: rec.RunID, Role: rolDeHoom(rec.Role), Provider: rec.Provider,
				Stage: rec.Stage, Step: rec.Step, Steps: rec.Steps, StartedAt: rec.StartedAt,
				TimeoutS: e.TimeoutS, LastEventAt: e.LastEventAt}
			if run == nil || cand.StartedAt.After(run.StartedAt) {
				run = cand
			}
			continue
		}
		if relieved(ev, rec) {
			continue // otro sobre de la tarjeta empezo despues: la persona ya decidio
		}
		if intr == nil || rec.UpdatedAt.After(intr.UpdatedAt) {
			intr = &Interrupted{EnvelopeID: rec.ID, RunID: rec.RunID, Role: rolDeHoom(rec.Role), Provider: rec.Provider,
				Stage: rec.Stage, Step: rec.Step, Steps: rec.Steps, UpdatedAt: rec.UpdatedAt}
		}
	}
	own := map[string]bool{} // runs an alive envelope already describes, with its step
	for _, e := range ev.Envelopes {
		if e.Alive && !e.Record.Done() && e.Record.RunID != "" {
			own[e.Record.RunID] = true
		}
	}
	for _, r := range ev.Runs {
		m := r.Meta
		if m.Status != runcmd.StatusRunning || !r.Alive || own[m.ID] {
			continue
		}
		cand := &Running{RunID: m.ID, Role: rolDeHoom(m.Role), Provider: m.Provider, Stage: "run", StartedAt: m.CreatedAt,
			TimeoutS: m.TimeoutS, LastEventAt: r.LastEventAt}
		if run == nil || cand.StartedAt.After(run.StartedAt) {
			run = cand
		}
	}
	return run, intr
}

// relieved reports whether another envelope of the card started after the
// last record of rec: reanudar, volver a lanzar or a new request took over. The
// record itself stays as it is — hoom never closes what it did not see close.
func relieved(ev Evidence, rec envelope.Record) bool {
	for _, e := range ev.Envelopes {
		if e.Record.ID != rec.ID && e.Record.StartedAt.After(rec.UpdatedAt) {
			return true
		}
	}
	return false
}

// red compares the card's verdict with its last CLOSED envelope and reports
// the newer one if it failed. A later green turns the red off.
func red(ev Evidence) *Red {
	var last *envelope.Record
	for i := range ev.Envelopes {
		rec := ev.Envelopes[i].Record
		if !rec.Done() {
			continue
		}
		if last == nil || endOf(rec).After(endOf(*last)) {
			r := rec
			last = &r
		}
	}
	v := ev.Verdict
	if v != nil && (last == nil || v.CreatedAt.After(endOf(*last))) {
		if v.Verdict != "green" {
			return &Red{Source: RedVerdict, ID: v.ID, Reason: redReason(v), Plain: plainVerdict(v)}
		}
		return nil
	}
	if last == nil {
		return nil
	}
	if last.Status != envelope.StatusNotDeliverable && last.Status != envelope.StatusNoDelivery {
		return nil
	}
	reason := fmt.Sprintf("el sobre de %s corto en %s", last.Role, last.Stage)
	if n := strings.TrimSpace(last.Note); n != "" {
		reason += ": " + n
	}
	return &Red{Source: RedEnvelope, ID: last.ID, Reason: reason, Plain: plainEnvelope(*last)}
}

// ultimoCerrado is the newest closed envelope of es in the pilot's order
// (by StartedAt, then by ID; pilotocmd's sobresCerrados), nil without one.
func ultimoCerrado(es []EnvelopeState) *envelope.Record {
	var last *envelope.Record
	for i := range es {
		r := es[i].Record
		if !r.Done() {
			continue
		}
		if last == nil || r.StartedAt.After(last.StartedAt) || r.StartedAt.Equal(last.StartedAt) && r.ID > last.ID {
			last = &r
		}
	}
	return last
}

// rojoEsperadoDe says whether the card's red is the test-writer's expected
// one: its newest closed envelope is the one the pilot's rojoEsperado
// accepts, with the verdict that envelope emitted (CA-703).
func rojoEsperadoDe(ev Evidence) bool {
	last := ultimoCerrado(ev.Envelopes)
	if last == nil {
		return false
	}
	return rojoEsperado(Sobre{Record: *last, Veredicto: ev.VeredictoDelSobre})
}

func endOf(r envelope.Record) time.Time {
	if !r.EndedAt.IsZero() {
		return r.EndedAt
	}
	return r.UpdatedAt
}

// runUsage is one run of the card with the usage that counts for it.
type runUsage struct {
	envelope int              // index in ev.Envelopes of the envelope whose row carries it; -1: no envelope references the run
	run      int              // index in ev.Runs of its sidecar; -1: it has none, only the envelope knows the run
	usage    *providers.Usage // the sidecar's when there is one, the envelope's otherwise; countedUsage applied
}

// runUsages is the ONE rule of which usage counts for a card, and on which
// row: every run exactly once — on the first envelope that references it,
// with the usage of its sidecar when it has one and the envelope's own
// otherwise, or on a row of its own when no envelope references it. workOf
// shows it and spend adds it up, both from this list, so the rows always add
// up to the card's spend (CA-314). They used to be two walks of the same
// rule, and they drifted: only spend learned that an invalid cost does not
// count (finding 08ae7d).
func runUsages(ev Evidence) []runUsage {
	sidecar := map[string]int{}
	for i, r := range ev.Runs {
		sidecar[r.Meta.ID] = i
	}
	var out []runUsage
	referenced := map[string]bool{}
	for i, e := range ev.Envelopes {
		id := e.Record.RunID
		if id == "" || referenced[id] {
			continue
		}
		referenced[id] = true
		if j, ok := sidecar[id]; ok {
			out = append(out, runUsage{envelope: i, run: j, usage: countedUsage(ev.Runs[j].Meta.Usage)})
		} else {
			out = append(out, runUsage{envelope: i, run: -1, usage: countedUsage(e.Record.Usage)})
		}
	}
	for j, r := range ev.Runs {
		if !referenced[r.Meta.ID] {
			out = append(out, runUsage{envelope: -1, run: j, usage: countedUsage(r.Meta.Usage)})
		}
	}
	// a cost that would take the sum past what a float holds is a sidecar
	// someone edited: it counts as no cost, so the card's spend and its rows
	// still add up and the board's JSON never carries an infinity (findings
	// 0dc2de, 4cab20). The costs add up from the smallest, ties by run id,
	// so the same costs give the same spend and the same rows whatever the
	// order of the runs and envelopes (finding 3229f3); costs are never
	// negative (countedUsage), so once one does not fit no larger one does.
	var conCosto []int
	for i, c := range out {
		if c.usage != nil && c.usage.CostUSD != nil {
			conCosto = append(conCosto, i)
		}
	}
	runID := func(c runUsage) string {
		if c.run >= 0 {
			return ev.Runs[c.run].Meta.ID
		}
		return ev.Envelopes[c.envelope].Record.RunID
	}
	sort.Slice(conCosto, func(a, b int) bool {
		ca, cb := out[conCosto[a]], out[conCosto[b]]
		if *ca.usage.CostUSD != *cb.usage.CostUSD {
			return *ca.usage.CostUSD < *cb.usage.CostUSD
		}
		return runID(ca) < runID(cb)
	})
	var total float64
	for _, i := range conCosto {
		if c := *out[i].usage.CostUSD; !math.IsInf(total+c, 0) {
			total += c
			continue
		}
		sin := *out[i].usage
		sin.CostUSD = nil
		out[i].usage = &sin
	}
	return out
}

// countedUsage is u as it counts and as it shows: a cost no provider reports
// (negative, NaN, infinite) is a sidecar someone edited. It never gives
// budget back, so it is no cost at all; the tokens stay.
func countedUsage(u *providers.Usage) *providers.Usage {
	if u == nil || u.CostUSD == nil {
		return u
	}
	if c := *u.CostUSD; c < 0 || math.IsNaN(c) || math.IsInf(c, 0) {
		sin := *u
		sin.CostUSD = nil
		return &sin
	}
	return u
}

// spend adds up the usage of every run of the card (runUsages: each run
// once, so nothing is counted twice). A cost nobody reported stays nil.
func spend(ev Evidence) Spend {
	s := Spend{BudgetUSD: ev.Item.PresupuestoUSD}
	var costos []float64
	for _, c := range runUsages(ev) {
		s.Runs++
		if c.usage == nil || c.usage.CostUSD == nil {
			s.RunsWithoutCost++
		} else {
			costos = append(costos, *c.usage.CostUSD)
		}
		if c.usage != nil {
			s.InputTokens += c.usage.InputTokens
			s.OutputTokens += c.usage.OutputTokens
		}
	}
	// added up from the smallest, like runUsages decides what fits: float
	// sums depend on their order, and the same costs give the same total
	// whatever the order of the runs (finding 1ab3b0)
	sort.Float64s(costos)
	var total float64
	for _, c := range costos {
		total += c
	}
	reported := len(costos) > 0
	if reported {
		s.CostUSD = &total
	}
	if b := ev.Item.PresupuestoUSD; b != nil {
		left := *b - total
		s.RemainingUSD = &left
	}
	return s
}

func containsAll(have, want []string) bool {
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	for _, w := range want {
		if !set[w] {
			return false
		}
	}
	return true
}

func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return append([]string{}, in...)
}

// porRuta is sortedCopy by the ruta each path shows (ordenarPorRuta).
func porRuta(in []string) []string {
	out := nonNil(in)
	ordenarPorRuta(out)
	return out
}

func sortedCopy(in []string) []string {
	out := nonNil(in)
	sort.Strings(out)
	return out
}

// rolDeHoom is a role from local telemetry as hoom writes it: Lookup's slug,
// which forgives spaces around it, or "" when it is not one of hoom's. The
// card's actions and the doctor's commands only ever see this one, never the
// raw value: a newline in it would split a command, and " reviewer" would
// pass for a role that resumes (finding fffe28).
func rolDeHoom(role string) string {
	r, err := agents.Lookup(role)
	if err != nil {
		return ""
	}
	return r.Slug
}
