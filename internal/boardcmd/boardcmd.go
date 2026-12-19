// Package boardcmd computes the cabin's board: the column of every item as a
// FUNCTION of the evidence on disk and in Git. Nobody writes a column. Gather
// collects the evidence of one card (read-only), Derive turns it into a Card
// (pure: no disk, no clock, no git), and Build does it for every item of the
// tree. The same evidence gives the same column on any machine, and nothing
// is stored — there is nothing to corrupt or to rebuild.
//
// A column is the station where the PENDING work is: a card in "Tu
// aprobacion" is waiting for a person to sign, and it sits there until the
// evidence of that signature exists.
package boardcmd

import (
	"encoding/json"
	"flag"
	"time"

	"github.com/hoomdev/hoomai/internal/cliargs"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/valores"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// Column ids, fixed in the binary: the order is the method.
const (
	ColBacklog      = "backlog"
	ColArquitecto   = "arquitecto"
	ColTuAprobacion = "tu-aprobacion"
	ColTestWriter   = "test-writer"
	ColWriter       = "writer"
	ColReview       = "review"
	ColTuAceptacion = "tu-aceptacion"
	ColHecho        = "hecho"
)

// Column is one of the eight, as the board prints it.
type Column struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Human bool   `json:"human"` // the two purple columns: a person acts
}

// Columns is the fixed order 1..8.
var Columns = []Column{
	{ID: ColBacklog, Name: "Backlog"},
	{ID: ColArquitecto, Name: "Arquitecto"},
	{ID: ColTuAprobacion, Name: "Tu aprobacion", Human: true},
	{ID: ColTestWriter, Name: "Test-writer"},
	{ID: ColWriter, Name: "Writer"},
	{ID: ColReview, Name: "Review"},
	{ID: ColTuAceptacion, Name: "Tu aceptacion", Human: true},
	{ID: ColHecho, Name: "Hecho"},
}

// Evidence sources: where the card's evidence was read.
const (
	SourceWorktree = "worktree" // .hoom/worktrees/<slug>
	SourceArbol    = "arbol"    // the current tree
)

// Red sources.
const (
	RedVerdict  = "veredicto"
	RedEnvelope = "sobre"
)

// EnvelopeState is one envelope record of the card plus the only thing
// Derive cannot know by itself: whether its owner is alive. Gather resolves it
// (run sidecar running with a live PID, or a fresh heartbeat).
type EnvelopeState struct {
	Record envelope.Record
	Alive  bool
	// tablero-en-la-terminal: what an open envelope's run says, which Gather
	// reads only for an alive one with a run id: the run's own timeout (its
	// sidecar's timeout_s; 0 = unknown) and the time of the last event of
	// its narration (nil = none yet).
	TimeoutS    int
	LastEventAt *time.Time
}

// RunState is one run sidecar of the card plus whether its owner process is
// alive (PID probe, resolved by Gather).
type RunState struct {
	Meta  runcmd.Meta
	Alive bool
	// LastEventAt is the time of the last event of the run's narration,
	// which Gather reads only for an alive running one (nil = none yet).
	LastEventAt *time.Time
}

// Evidence is everything Derive needs about one card, already read. Paths are
// relative to the project root.
type Evidence struct {
	Item item.Item
	Now  time.Time

	Source string // SourceWorktree | SourceArbol
	Dir    string // the evidence tree E, relative to root ("." = the current tree)
	// Archivados maps the path in E of each record that only exists
	// archived (".hoom/verdicts/<id>.json") to how hoom shows it,
	// `<archivo>:<linea> (<ruta>)`, both relative to E (lo-archivado-se-lee)
	Archivados map[string]string

	SpecPath   string // ".hoom/specs/<slug>.md"
	SpecExists bool   // the file exists in E
	// LintIssues are spec.Lint issues (read error included); empty =
	// passes. proporcion-por-riesgo: for a spec WITHOUT a current approval
	// that passes its tope (approval.CalibreDe with the project's
	// hoom.yaml, LoadRoles), Gather adds after them the lines of spec_lint
	// (spec.LineasDelTope): the card goes to arquitecto with them in
	// Missing, like any lint issue, and not to tu-aprobacion. An approved
	// spec is not measured, and its column is today's.
	LintIssues []string
	Criteria   []string // CA-n ids of the spec
	Untraced   []string // criteria without test token nor verifica command
	ByCommand  []string // criteria covered by a verifica marker

	Approval string // approval.StatusApproved | StatusNotApproved | StatusInvalidated

	Verdict       *verdict.Verdict // the card's newest complete verdict (spec == SpecPath); nil = none
	GreenVerdicts []string         // ids of every complete GREEN verdict of the card
	Fingerprint   string           // current change fingerprint of E

	Reviews []reviewcmd.Record // review records of E with task == slug
	// ReviewTails: what happened in E after the hasta of the records gather
	// reads (colasDe): the encadenable ones, newest first, up to the first
	// that covers the card. Any other record, or one git cannot place, has
	// no entry, and Derive treats a missing entry as "does not cover".
	ReviewTails map[string]ReviewTail
	Findings    []finding.Item // OPEN findings of E with task == slug
	// Subidas are the valid raises of E's .hoom/findings/, by finding id
	// (finding.Subida): with BlockOn, the item's riesgo and the completa
	// records of Reviews, the Contexto Derive judges Findings with
	// (finding.Bloquea). nil = none.
	Subidas map[string]finding.Subida
	// RiesgoIlegible is why the riesgo of the card's item cannot be read
	// ("" when it can): its mediums block (finding.Contexto.Ilegibles).
	RiesgoIlegible string `json:"-"`
	// Clasificador is the PROJECT's classifier (profiles.Clasificador of
	// the main checkout's hoom.yaml: its rutas and the test-writer's
	// territory), which Gather reads once (riesgo-efectivo-y-tamano). Derive
	// measures with it a verdict older than that spec (the rules over its
	// changed_files: finding.RiesgoDeTarjeta) and judges the card's findings
	// with its rutas (finding.Contexto.Rutas). nil = the classifier of a
	// project without hoom.yaml (profiles.Clasificador(nil)).
	Clasificador *riesgo.Clasificador
	// UnreadableFindings: finding files of E that could not be read. Their
	// task and severity are unknown, so they block every card of E, as they
	// fail the findings_open gate.
	UnreadableFindings []string
	BlockOn            string // effective threshold: the project's block_on, or "high"
	// TopeDeRondas is the effective cap on the card's rounds of findings
	// (ciclo-lo-decide-hoom): manifest.Manifest.FindingsMaxRondas of the
	// same hoom.yaml BlockOn comes from (the project's), which Gather reads.
	// 0 = not read: Derive takes manifest.DefaultMaxRondas.
	TopeDeRondas int

	// WorktreeInusable: why the card's task folder is there but cannot be
	// used as its worktree: git could not say (gitx.ErrSinComprobar) or it
	// is not on its branch (runcmd.ErrOtraRama), in the words of
	// runcmd.TaskDir. The card is then read from the root, and this blocks
	// it with that reason: its work may be elsewhere, and starting the task
	// again would fail (findings 6aeb17, 966474, 7adf64).
	WorktreeInusable string
	ReadyErr         string   // taskcmd.Ready error message; "" = task done would close it
	ReadyKind        string   // taskcmd.ReadyError kind of ReadyErr ("" when unknown)
	Worktree         bool     // the task worktree exists
	Uncommitted      []string // uncommitted evidence paths (see the spec)

	Envelopes []EnvelopeState // envelope records with task == slug, newest first
	Runs      []RunState      // run sidecars with task == slug, newest first
	// VeredictoDelSobre is the verdict the card's newest closed envelope
	// emitted (its Record.VerdictID; newest in the pilot's order: by
	// StartedAt, then by ID), read from E's verdicts and then the root's,
	// partial ones included; nil when that envelope emitted none, Gather
	// cannot read it, or the card has no closed envelope (CA-703).
	VeredictoDelSobre *verdict.Verdict

	// C3: what the card's actions need that Derive cannot find out alone.
	Providers []providers.Info // the providers of this machine (providers.Detect, once per Build)
	Signer    string           // git identity of the evidence tree: who an approval would name

	// verbos-de-la-tarjeta: what the PROJECT's hoom.yaml declares for each
	// role (manifest.RoleDefaults, keyed by role slug), never the card
	// branch's. A missing role declares nothing. proporcion-por-riesgo:
	// each one carries its agents.<rol>.<r> in PorRiesgo, and the role
	// actions take the one of Item.Riesgo.
	Defaults map[string]manifest.RoleDefaults

	// C4: what the doctor needs. Fingerprint (C1) stays empty without a
	// verdict; TreeFingerprint is the current fingerprint of E whenever the
	// card has a task worktree or a verdict.
	TreeFingerprint string
	TreeChanges     []string // changed files of E's candidate (only with a task worktree)
	Certified       bool     // some complete verdict of E has TreeFingerprint
	// ArchivosDelCambio are the files of E's change now, deletions included
	// (gitx.ArchivosConBorrados over gitx.LineasDelCambio), which a verdict's
	// changed_files leave out (findings 85c48e, d4c535). Gather reads them
	// only when the newest verdict certifies E's current Fingerprint and its
	// changed_files are empty or only documentation: the one case where they
	// can change whether the card requires its review. reviewRequired adds
	// them to the changed_files of a verdict with Fingerprint; nil = none.
	ArchivosDelCambio []string `json:"-"`
	// ArchivosDesconocidos: Gather had to read ArchivosDelCambio and git
	// could not say them (gitx.LineasDelCambio failed: a base that no longer
	// resolves, a diff that fails). The verdict of the current Fingerprint
	// then has files hoom does not know, neither empty nor only
	// documentation (aclaracion 25, finding a4379f).
	ArchivosDesconocidos bool `json:"-"`

	// historia-en-el-tablero: whether the evidence the item's historico
	// names still holds it, and why not when it does not.
	HistoricaSostenida bool
	HistoricaMotivo    string

	// Preguntas is .hoom/specs/<slug>.preguntas.yaml when present and valid.
	Preguntas *preguntas.Documento `json:"-"`

	// ReviewSameProvider is true when project hoom.yaml (review.same_provider)
	// or machine-local .hoom/local.yaml explicitly authorizes isolated
	// same-provider review.
	ReviewSameProvider bool `json:"-"`

	// UmbralProducto is review.umbral_producto from project hoom.yaml
	// (0 = default reviewcmd.UmbralLineas = 400).
	UmbralProducto int `json:"-"`
}

// ReviewTail is what changed in the card's tree after a review reached its
// hasta.
type ReviewTail struct {
	Ancestro bool // hasta is still in HEAD's history
	Codigo   bool // something other than documentation changed from hasta to HEAD in the evidence's paths
}

// Card is one item on the board.
type Card struct {
	Slug         string       `json:"slug"`
	Item         item.Item    `json:"item"`
	Column       string       `json:"column"`
	ColumnName   string       `json:"column_name"`
	Missing      []string     `json:"missing"`
	Next         string       `json:"next"`
	Evidence     CardEvidence `json:"evidence"`
	Running      *Running     `json:"running"`
	Interrupted  *Interrupted `json:"interrupted"`
	WaitingHuman bool         `json:"waiting_human"`
	Red          *Red         `json:"red"`
	Unsynced     []string     `json:"unsynced"`
	Spend        Spend        `json:"spend"`

	// C2: what the Studio paints, derived here so the page only paints.
	Plain         string    `json:"plain"`          // the main reason, in the normal mode's words
	NeedsDecision bool      `json:"needs_decision"` // waiting_human or interrupted
	Meter         []Segment `json:"meter"`          // the evidence meter, segment by segment
	Providers     Providers `json:"providers"`      // who wrote and who reviewed

	// C3: what can be done with the card. The page shows it; every action
	// endpoint derives the card again before acting.
	Actions []Action `json:"actions"` // valid for its column, in order: the primary first
	Drops   []Drop   `json:"drops"`   // one per other column: what dropping there does, or why not
	Ghost   *Ghost   `json:"ghost"`   // the card as it will be, in the next column, while a role works

	// C4: where the evidence of the card does not add up, with the exact
	// action (the board's badges).
	Doctor []Problem `json:"doctor"`

	// Historica: the card is in Hecho because its historico still holds,
	// not because `task done` closed it (historia-en-el-tablero).
	Historica bool `json:"historica,omitempty"`

	// Pendientes are the card's open findings that do not block
	// (ciclo-de-review-acotado), always present, in every column, Hecho
	// included.
	Pendientes Pendientes `json:"pendientes"`

	// Rondas are the card's rounds of findings and its cap
	// (ciclo-lo-decide-hoom), in every column. Never in the JSON: the card
	// shows the cap through Plain, Missing and Next.
	Rondas RondasDeHallazgos `json:"-"`

	// Pelota is who has the card's ball (studio-tu-siguiente-paso): its
	// group, step, phrase, AHORA, SIGUE and path, the rule of `hoom tablero`
	// resolved once (pelota.go).
	Pelota Pelota `json:"pelota"`

	// Dependencias is the deterministic readiness of item.DependeDe (0 tokens):
	// omitted when the item declares no dependencies.
	Dependencias *Dependencias `json:"dependencias,omitempty"`

	// Preguntas carries structured design questions/answers when
	// .hoom/specs/<slug>.preguntas.yaml exists. Omitted otherwise.
	Preguntas *preguntas.Documento `json:"preguntas,omitempty"`

	// PilotActions (autonomia-entre-firmas) are the role actions the pilot
	// may launch from ANY column, built by Derive exactly like the ones in
	// Actions (role, pedido, budget, provider options with their ok and
	// budget, enabled and why): pedir-test-writer, pedir-writer,
	// pedir-reviewer and pedir-refutador, in that order. Never in the JSON:
	// the card does not offer them to a person.
	PilotActions []Action `json:"-"`
}

// PilotAction returns the card's pilot action with that id (one of
// PilotActions), if it has it.
func (c Card) PilotAction(id string) (Action, bool) {
	for _, a := range c.PilotActions {
		if a.ID == id {
			return a, true
		}
	}
	return Action{}, false
}

// Pendientes are the open findings of the card's task that do not block
// under finding.Bloquea: what is left to a person, in sight when accepting.
// A high is never one (it always reaches the threshold), nor is a finding of
// unknown severity (it blocks).
type Pendientes struct {
	Medium int `json:"medium"`
	Low    int `json:"low"`
	// IDs are the ids of those findings, in the order of the card's
	// findings (oldest first). Never null in JSON: [] when there are none.
	IDs []string `json:"ids"`
	// Texto is the line `pendientes: 3 medium, 5 low (no bloquean)`, naming
	// only the severities with a count above 0, medium before low (e.g.
	// `pendientes: 2 low (no bloquean)`); "" when there are none.
	// RenderCard, the card's detail in `hoom tablero` and the Studio's show
	// it only when it is not empty, as text.
	Texto string `json:"texto"`
}

// MarshalJSON emits p with ids [] instead of null when it has none.
func (p Pendientes) MarshalJSON() ([]byte, error) {
	type plano Pendientes // sin el metodo: evita la recursion
	if p.IDs == nil {
		p.IDs = []string{}
	}
	return json.Marshal(plano(p))
}

// RondasDeHallazgos is how many rounds of findings the card had and where
// its cap is (ciclo-lo-decide-hoom, «El tope: findings.max_rondas»).
//
// AT THE CAP (AlTope), in any column but Hecho, the column does not change:
// the card does not offer pedir-writer nor pedir-refutador, nor reanudar or
// relanzar of a job of those two roles (pedir-reviewer stays: it is how a
// card leaves the cap after fixing by hand), its Missing starts with Razon,
// its Plain is Razon as it is and its Next is AccionAlTope. `hoom siguiente`
// launches nothing and prints `te toca: hoom finding list --open` and, on
// the next line, Razon (with a role working or an interrupted job it says
// what it says today); `hoom pedir writer` and `hoom pedir refutador` exit 1
// with Razon without launching, also when the card fell to Writer; and the
// pilot stops with Razon (Piloto, case 7). PilotActions are built as always:
// what stops the pilot is Piloto, not its actions. A card whose workspace
// cannot be used is never at the cap: nothing else of it can be read.
//
// With Hechas >= Tope and no blocking finding the card is not at the cap:
// its column and actions are today's (Tu aceptacion when nothing else is
// missing). A person leaves the cap refuting or fixing by hand, or raising
// findings.max_rondas.
type RondasDeHallazgos struct {
	// Hechas is reviewcmd.Rondas(Evidence.Reviews, slug).
	Hechas int
	// Tope is Evidence.TopeDeRondas, or manifest.DefaultMaxRondas when it
	// is 0.
	Tope int
	// AlTope: Hechas >= Tope and the card has at least one blocking finding
	// (CardEvidence.BlockingFindings).
	AlTope bool
	// Razon is RazonTopeDeRondas(Hechas, len(BlockingFindings)) when AlTope;
	// "" otherwise.
	Razon string
}

// AccionAlTope is the card's Next at the cap of rounds of findings
// (RondasDeHallazgos.AlTope): what a person looks at to refute or fix by
// hand.
const AccionAlTope = "hoom finding list --open"

// Action ids.
const (
	ActPedirArquitecto = "pedir-arquitecto"
	ActPedirTestWriter = "pedir-test-writer"
	ActPedirWriter     = "pedir-writer"
	ActPedirReviewer   = "pedir-reviewer"
	ActAprobar         = "aprobar"
	ActIntegrar        = "integrar"
	ActReanudar        = "reanudar"
	ActRelanzar        = "relanzar"
	ActDescartar       = "descartar"
	ActGuardar         = "guardar"
	ActSesion          = "sesion"
	ActTerminal        = "terminal"
	// ActPedirRefutador launches the refutador (autonomia-entre-firmas): the
	// pilot inside a round of findings, from Card.PilotActions in any column.
	//
	// Since ciclo-lo-decide-hoom the Review column offers it too, under the
	// cap (RondasDeHallazgos.AlTope false), when some blocking finding
	// reached no refutador (BloqueantesSinRefutar of
	// CardEvidence.BlockingFindings and the card's CLOSED envelopes). Review
	// offers pedir-reviewer when the review is missing, then pedir-refutador,
	// then pedir-writer, which stays: skipping the refutador is decided by
	// whoever launches. Without blocking findings neither of the last two is
	// there. Its Pedido is PedidoRondaRefutador(Rondas.Hechas+1, slug, ids)
	// and its Hallazgos are ids, the blocking findings without refuting in
	// the order of `hoom finding list`: what `hoom pedir refutador <slug>`
	// launches and what its envelope records in `hallazgos`, as in the
	// pilot. The refutador builds its own pedido and it is not edited, by
	// any path: `hoom pedir refutador -m` is the usage error
	// `el refutador arma su propio pedido: no lleva -m`, `hoom pedir` opens
	// no editor for it, and lanzar.Lanzar refuses another pedido with
	// `el refutador arma su propio pedido: no se edita`. With no blocking
	// finding without refuting, `hoom pedir refutador` exits 1 with
	// `no hay hallazgos que bloquean sin pasar por el refutador: nada que pedirle`
	// without launching. Outside Review it behaves like any role the column
	// does not offer, with today's message.
	ActPedirRefutador = "pedir-refutador"
	// ActResponder opens the design questions left by a spec-writing role.
	ActResponder = "responder"
)

// Action is one thing a person can do with the card now.
type Action struct {
	ID        string           `json:"id"`
	Role      string           `json:"role"` // the role it launches ("" when it launches none)
	Label     string           `json:"label"`
	Expert    bool             `json:"expert"` // shown only in expert mode
	Enabled   bool             `json:"enabled"`
	Why       string           `json:"why"`        // why not, in the normal mode's words ("" when enabled)
	Pedido    string           `json:"pedido"`     // proposed request, editable
	BudgetUSD *float64         `json:"budget_usd"` // proposed budget; nil = no cap
	Providers []ProviderOption `json:"providers"`
	Paths     []string         `json:"paths"`     // guardar: unsynced; descartar: what goes back
	ResumeID  string           `json:"resume_id"` // reanudar: the provider session to resume
	Signer    string           `json:"signer"`    // aprobar: the identity that signs
	// Hallazgos (ciclo-lo-decide-hoom), only for pedir-refutador: the ids of
	// the blocking findings without refuting (BloqueantesSinRefutar), in the
	// order of `hoom finding list`, that its Pedido lists and its envelope
	// records in `hallazgos` (envelope.Record.Hallazgos). nil for any other
	// action, and then not in the JSON.
	Hallazgos []string `json:"hallazgos,omitempty"`
	// verbos-de-la-tarjeta: the model, effort and timeout the value rule
	// gives the action's role ("" = the provider's; timeout_s is never 0:
	// 1800 without anything declared), and where each proposed value came
	// from (valores.Origen*): the verbs print it, and the Studio says "(el
	// de hoom)" only when nothing declared the timeout.
	//
	// proporcion-por-riesgo: the rule is valores.ResolverConRiesgo with the
	// DECLARED riesgo of the card (Item.Riesgo: alto when its item cannot
	// be read), so a value of agents.<rol>.<r> has origin
	// `hoom.yaml, riesgo <r>`; Model is already translated for the
	// provider marked Default (never a level), and Nivel is the level it
	// came from.
	Model    string           `json:"model"`
	Effort   string           `json:"effort"`
	TimeoutS int              `json:"timeout_s"`
	Origen   valores.Origenes `json:"origen"`
	// Nivel (proporcion-por-riesgo) is the level (modelos.Fuerte, Medio,
	// Barato) Model was translated from, "" (and not in the JSON) when the
	// model is a name or there is none: a launch on another provider
	// translates the level again (lanzar.Valores), and the line valores:
	// says `nivel <n>`.
	Nivel string `json:"nivel,omitempty"`
}

// ProviderOption is one installed provider as a role action sees it.
type ProviderOption struct {
	Name         string  `json:"name"`
	OK           bool    `json:"ok"`
	Why          string  `json:"why"`
	Budget       bool    `json:"budget"` // takes a USD cap
	MinBudgetUSD float64 `json:"min_budget_usd"`
	Default      bool    `json:"default"`
	// Model (proporcion-por-riesgo) is the action's level on this provider
	// (modelos.Traducir), only when the action's model came from a level
	// (Action.Nivel): the Studio's dialog shows it when the person picks
	// this provider. "" otherwise, and for a provider that receives no
	// model.
	Model string `json:"model,omitempty"`
	// SameProvider is true on a reviewer option when the provider also wrote
	// code and isolated same-provider review was explicitly authorized.
	SameProvider bool   `json:"same_provider,omitempty"`
	Note         string `json:"note,omitempty"`
}

// Drop is what dropping the card on one column does: the action it opens,
// or why it opens nothing.
type Drop struct {
	Column string `json:"column"`
	Action string `json:"action"`
	Why    string `json:"why"`
}

// Ghost is the card in the column its running role would win.
type Ghost struct {
	Column     string `json:"column"`
	Role       string `json:"role"`
	Provider   string `json:"provider"`
	EnvelopeID string `json:"envelope_id"`
	RunID      string `json:"run_id"`
	Stage      string `json:"stage"`
	Step       int    `json:"step"`
	Steps      int    `json:"steps"`
}

// Segment states: a segment fills only with a fact that exists and holds.
const (
	SegHecho    = "hecho"
	SegFalta    = "falta"
	SegNoAplica = "no-aplica"
)

// Segment is one cell of the evidence meter.
type Segment struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	State  string `json:"state"`
	Detail string `json:"detail"`
}

// Providers names the CLI that wrote the card's code and the one that
// reviewed it ("" when nothing says so).
type Providers struct {
	Writer   string `json:"writer"`
	Reviewer string `json:"reviewer"`
	Cross    string `json:"cross"`
	// ReviewerModel and ReviewerEffort come from the same review record as
	// Reviewer; "" = not recorded.
	ReviewerModel  string `json:"reviewer_model"`
	ReviewerEffort string `json:"reviewer_effort"`
	// Declared: the providers of the item's interactive sessions, distinct,
	// in order of appearance.
	Declared []string `json:"declared"`
	// Independencia is the honest independence level recorded by the latest
	// review (cruzada | cruzada-declarada | mismo-provider-otro-modelo |
	// mismo-provider-mismo-modelo | desconocida).
	Independencia string `json:"independencia,omitempty"`
	// SesionAislada reports whether isolated session was verified on the
	// latest review record.
	SesionAislada *bool `json:"sesion_aislada,omitempty"`
}

// CardEvidence is the evidence meter: every segment is something that can be
// opened and checked.
type CardEvidence struct {
	Source           string   `json:"source"`
	Dir              string   `json:"dir"`
	Spec             string   `json:"spec"`
	SpecExists       bool     `json:"spec_exists"`
	LintIssues       []string `json:"lint_issues"`
	Criteria         int      `json:"criteria"`
	Traced           int      `json:"traced"`
	Untraced         []string `json:"untraced"`
	Approval         string   `json:"approval"`
	VerdictID        string   `json:"verdict_id"`
	Verdict          string   `json:"verdict"`
	FingerprintMatch bool     `json:"fingerprint_match"`
	ReviewRequired   bool     `json:"review_required"`
	ReviewID         string   `json:"review_id"`
	// ReviewRuta is how the text shows the record of ReviewID when it only
	// exists archived, `<archivo>:<linea> (<ruta>)`; "" = by its path
	// (lo-archivado-se-lee). Not in the JSON: review_id already names it.
	ReviewRuta       string   `json:"-"`
	BlockingFindings []string `json:"blocking_findings"`
	// ReadyKind is taskcmd.Ready's machine-readable failure kind when the
	// task is not yet ready to close (e.g. "sin-cierre"); "" when ready.
	ReadyKind string `json:"ready_kind,omitempty"`
	// Riesgo is the card's riesgo (riesgo-efectivo-y-tamano, «El riesgo de
	// una tarjeta»): finding.RiesgoDeTarjeta of its newest verdict and its
	// item now, the higher of the verdict's riesgo.efectivo and the declared
	// riesgo; without a verdict, the declared one. It decides the lenses its
	// chain must have and whether it requires a review. RiesgoMotivo is its
	// motivo: the verdict's, or `declarado <d>` when the declared one wins
	// (riesgo.MotivoDeclarado). `hoom board`, `hoom item show` and the detail
	// of `hoom tablero` show ` · riesgo <Riesgo>` when it is not normal.
	Riesgo       string `json:"riesgo"`
	RiesgoMotivo string `json:"riesgo_motivo,omitempty"`
	// Tamano is the size of the card's newest verdict (verdict.Verdict
	// Tamano), nil without a verdict or with one older than
	// riesgo-efectivo-y-tamano. The detail of `hoom tablero` prints its
	// line (riesgo.Tamano.Linea). Never in the JSON.
	Tamano *riesgo.Tamano `json:"-"`
}

// Running: an envelope or run of the card whose owner is alive.
type Running struct {
	EnvelopeID string    `json:"envelope_id,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	Role       string    `json:"role,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	Stage      string    `json:"stage"`
	Step       int       `json:"step"`
	Steps      int       `json:"steps"`
	StartedAt  time.Time `json:"started_at"`
	// tablero-en-la-terminal: the run's own timeout, from its sidecar (0 =
	// unknown: before the run starts, or a sidecar of an older hoom), and
	// the time of the last event of its narration (null = none yet).
	TimeoutS    int        `json:"timeout_s"`
	LastEventAt *time.Time `json:"last_event_at"`
}

// Interrupted: an open envelope whose owner is not alive. hoom labels it; it
// never closes what it did not see close.
type Interrupted struct {
	EnvelopeID string    `json:"envelope_id"`
	RunID      string    `json:"run_id,omitempty"`
	Role       string    `json:"role,omitempty"`
	Provider   string    `json:"provider,omitempty"`
	Stage      string    `json:"stage"`
	Step       int       `json:"step"`
	Steps      int       `json:"steps"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Red is the reason, in one sentence, of the newest failure of the card.
type Red struct {
	Source string `json:"source"` // RedVerdict | RedEnvelope
	ID     string `json:"id"`
	Reason string `json:"reason"`
	Plain  string `json:"plain"` // the same failure in the normal mode's words, without the note
	// Esperado says the red is the test-writer's expected red (tablero-tu-
	// siguiente-paso, CA-703): the card's newest closed envelope (in the
	// pilot's order: by StartedAt, then by ID) is the one the pilot's
	// rojoEsperado accepts with the verdict that envelope emitted
	// (Evidence.VeredictoDelSobre): the test-writer's, closed in verify or
	// check with a red verdict whose spec gates all pass. false for any
	// other red.
	Esperado bool `json:"esperado"`
}

// Spend is what the card's runs cost on THIS machine (local telemetry).
// CostUSD is nil when no run reported a cost: "no data" is not 0.
type Spend struct {
	CostUSD         *float64 `json:"cost_usd"`
	Runs            int      `json:"runs"`
	RunsWithoutCost int      `json:"runs_without_cost"`
	InputTokens     int      `json:"input_tokens"`
	OutputTokens    int      `json:"output_tokens"`
	BudgetUSD       *float64 `json:"budget_usd"`
	// RemainingUSD is the budget minus the reported cost (may be negative);
	// nil without a budget.
	RemainingUSD *float64 `json:"remaining_usd"`
}

// Dependencias reports which declared dependencies of a card are already in
// Hecho and which are still missing. Purely derived from the board's cards.
type Dependencias struct {
	Todas  []string `json:"todas"`
	Faltan []string `json:"faltan"`
	Lista  bool     `json:"lista"`
}

// BoardColumn is a column with its cards.
type BoardColumn struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Human bool   `json:"human"`
	Cards []Card `json:"cards"`
}

// Board is the whole projection: the eight columns always, in order.
type Board struct {
	Columns  []BoardColumn `json:"columns"`
	Warnings []string      `json:"warnings"`
	// Pelota is the board's ball: the list's order, the box's card and the
	// count of each group (studio-tu-siguiente-paso, pelota.go).
	Pelota PelotaBoard `json:"pelota"`
}

// UsageText is the exact usage block of `hoom board`.
const UsageText = `Uso: hoom board [--json]

  --json   Emite el tablero como JSON en stdout

La columna de cada item sale de su evidencia (spec, aprobacion, tests,
veredicto, review, hallazgos, cierre); nada se guarda y nadie la escribe.
'hoom board doctor [--json]' lista donde la evidencia no es coherente.
'hoom board' no tiene otros argumentos posicionales.`

// Options mirror the board verb's flags.
type Options struct {
	JSON bool
}

// ParseArgs is pure: a request hoom does not understand is a
// *cliargs.UsageError; -h/--help is cliargs.ErrHelp.
func ParseArgs(args []string) (Options, error) {
	fs := flag.NewFlagSet("board", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emitir el tablero como JSON en stdout")
	if err := cliargs.Strict(fs, args, "board", UsageText); err != nil {
		return Options{}, err
	}
	return Options{JSON: *asJSON}, nil
}
