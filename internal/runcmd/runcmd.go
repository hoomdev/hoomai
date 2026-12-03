// Package runcmd drives headless AI-CLI runs: hoomAI's cockpit engine.
// A run is one chat session bound to one directory (project root or a task
// worktree), executed as a sequence of subprocess invocations of the user's
// own CLI. Narration events land in .hoom/runs/<id>.jsonl — LOCAL telemetry,
// excluded from Git and from the change-candidate fingerprint: what travels
// is evidence (verdicts), never narration. One active run per directory,
// mirroring the harness rule of one writer per task. runcmd is the ONLY
// executor: providers translate requests into commands and parse output;
// this package owns processes, timeouts, cancellation and logs.
package runcmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hoomdev/hoomai/internal/encierro"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/procesos"
	"github.com/hoomdev/hoomai/internal/providers"
)

// Event re-exports the normalized narration event.
type Event = providers.Event

// Run status values.
const (
	StatusRunning  = "running"
	StatusDone     = "done"
	StatusError    = "error"
	StatusCanceled = "canceled"
)

// DefaultTimeout bounds one subprocess invocation, like a gate: a CLI stuck
// waiting for an interactive permission in headless mode must not hang the
// cockpit forever.
const DefaultTimeout = 30 * time.Minute

// Run is one cockpit session's public state.
type Run struct {
	ID        string    `json:"id"`
	Provider  string    `json:"provider"`
	Task      string    `json:"task,omitempty"`
	Status    string    `json:"status"`
	ExitCode  int       `json:"exit_code"`
	CreatedAt time.Time `json:"created_at"`
	NumEvents int       `json:"num_events"`
	// ProviderSessionID is the last session id the provider reported in
	// its stream: the handle Input uses to resume EXACTLY this session.
	ProviderSessionID string `json:"provider_session_id,omitempty"`
	// Usage is what the run spent so far, ACCUMULATED across invocations:
	// every CLI verified reports per invocation (measured on a --resume,
	// which reported its own turn and its own cost, not the session total).
	Usage *providers.Usage `json:"usage,omitempty"`
	// Corte is CorteTiempo once the run died by its timeout, as its sidecar
	// says (Meta.Corte); "" otherwise.
	Corte string `json:"corte,omitempty"`
}

// accumulate sums one invocation's usage into the run's total. A cost that
// nobody reported stays ABSENT: "spent 0" and "does not report cost" are
// different facts and only one of them is Codex.
func accumulate(total, ev *providers.Usage) *providers.Usage {
	if ev == nil {
		return total
	}
	sum := providers.Usage{}
	if total != nil {
		sum = *total
	}
	// el costo solo se suma entre los que SI lo reportaron: nil + 0.11 da
	// 0.11, y nil + nil sigue siendo nil — Codex no reporta y hoom no inventa
	if ev.CostUSD != nil {
		v := *ev.CostUSD
		if sum.CostUSD != nil {
			v += *sum.CostUSD
		}
		sum.CostUSD = &v
	}
	sum.Turns += ev.Turns
	sum.InputTokens += ev.InputTokens
	sum.CachedTokens += ev.CachedTokens
	sum.OutputTokens += ev.OutputTokens
	sum.DurationMS += ev.DurationMS
	sum.ReasoningTokens += ev.ReasoningTokens
	sum.CacheWriteTokens += ev.CacheWriteTokens
	return &sum
}

// StartOptions is everything a run needs to start: provider and prompt,
// where to run, and the request fields the provider may or may not honor
// (see providers.Capabilities). The run remembers them so a later Input
// re-applies them.
type StartOptions struct {
	Provider     string
	Prompt       string
	Task         string // task slug: run inside its worktree; "" = project root
	FindingTask  string // task the run's findings belong to (EnvTask); "" = Task
	Dir          string // working directory, explicit; "" = se resuelve desde Task
	Role         string // role slug this run embodies; "" = `hoom run`, no role
	ResumeID     string // provider session id to resume in this new run
	Model        string
	SystemPrompt string
	AllowTools   []string
	DenyTools    []string
	ReadOnly     bool // the role does not write: every provider imposes it its own way
	Exec         bool // ...but it does run commands
	NoExec       bool // the role writes but runs no commands: the provider withholds the shell
	Unattended   bool // nobody answers prompts: the provider gets the role's tools up front
	MaxTurns     int
	BudgetUSD    float64
	Strict       bool   // unsupported field = refuse to start instead of a warning
	Effort       string // reasoning effort, provider vocabulary; "" = provider default
	Isolated     bool   // run without the user's personal provider config
	PromptStdin  bool   // the prompt travels by stdin at any size
	// Timeout bounds each invocation of THIS run; 0 = the Manager's (30
	// minutes by default). The sidecar records it (timeout_s).
	Timeout time.Duration
	// Encierro (contencion-del-writer) is the plan each invocation of the
	// run starts under (encierro.Envolver and encierro.Arrancar): nil = as
	// today. Its Info goes to the sidecar (Meta.Encierro); a plan with no
	// mechanism (level ninguno) only does that, and the run starts as
	// today. Whoever runs a role that executes, in a project with the
	// section `encierro`, sets it (agentcmd.Run, reviewcmd.Run); `hoom run`
	// never does.
	Encierro *encierro.Plan
	// AllowConcurrent allows read-only review lenses launched by the same
	// Manager to run in parallel on the same directory without tripping
	// ErrBusy against each other (a writer or another process's run still
	// blocks and is blocked).
	AllowConcurrent bool
}

// VentanaNarrando is how recent the provider's last narration must be, when
// the timeout fires, for hoom to say the CLI was still narrating (and not
// waiting for an interactive permission).
const VentanaNarrando = 60 * time.Second

// request builds the provider request for these options.
func (o StartOptions) request(prompt, resumeID string, cont bool) providers.Request {
	return providers.Request{
		Prompt: prompt, ResumeID: resumeID, Continue: cont,
		Model: o.Model, SystemPrompt: o.SystemPrompt,
		AllowTools: o.AllowTools, DenyTools: o.DenyTools,
		ReadOnly: o.ReadOnly, Exec: o.Exec, NoExec: o.NoExec, Unattended: o.Unattended,
		MaxTurns: o.MaxTurns, BudgetUSD: o.BudgetUSD, Strict: o.Strict,
		Effort: o.Effort, Isolated: o.Isolated, PromptStdin: o.PromptStdin,
	}
}

// ResolveSystemPrompt turns the CLI flag value into prompt text: "@<ruta>"
// reads the file (typically a role contract); anything else is literal,
// a lone "@" included.
func ResolveSystemPrompt(arg string) (string, error) {
	if !strings.HasPrefix(arg, "@") || len(arg) == 1 {
		return arg, nil
	}
	path := arg[1:]
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("no se pudo leer el system prompt %q: %w", path, err)
	}
	return string(raw), nil
}

// ErrBusy signals that the target directory already has an active run.
type ErrBusy struct{ RunID string }

func (e ErrBusy) Error() string {
	return fmt.Sprintf("ya hay un run en curso sobre este arbol (%s); espera o cancelalo (un writer por tarea)", e.RunID)
}

// ErrNoContinuation is what Input returns under Strict when the provider can
// neither resume a session by id nor continue the directory's last one. It is
// a DECISION, not an accident: continuing is the whole point of Input, and a
// fresh invocation would silently start from zero.
type ErrNoContinuation struct {
	Provider string
	RunID    string
}

func (e ErrNoContinuation) Error() string {
	return fmt.Sprintf("el provider %q no puede continuar una sesion (ni --resume ni --continue) y con strict una invocacion nueva no es continuar: el modelo empezaria de cero. Accion: reintenta sin strict, o usa un provider con sesion (mira 'hoom providers')", e.Provider)
}

type run struct {
	info     Run
	meta     Meta
	dir      string
	provider providers.Provider
	opts     StartOptions
	events   []Event
	cancel   context.CancelFunc
	canceled bool // pedido de cancelacion; el estado terminal lo fija settle
	log      *os.File
	// logMu orders the narration: an event goes to the .jsonl and then into
	// memory under it, so two producers (stdout and stderr) cannot leave one
	// order in memory and another on disk (finding a4f371). logErr is the
	// first failure writing the log: from then on nothing more is written or
	// published, and the run is cut (finding 186b1a).
	logMu  sync.Mutex
	logErr error
	// normalize is the run's normalizer, made once per run and not per
	// invocation: a delegation left open at the end of one invocation is
	// closed by a line that comes when Input continues the session
	// (finding 3bdc20)
	normalize func(line string) []Event
	// muestras are the window reports the provider's stdout carried, every
	// invocation of the run, oldest first; modelo is the model it said it
	// ran with (spec costo-por-spec). Under the Manager's mu.
	muestras [][]providers.Ventana
	modelo   string
	// corte is the cut of the invocation that is settling (CorteTiempo or
	// ""), which settle writes in the sidecar. Under the Manager's mu.
	corte string
}

// normalizerFor is the normalizer of one run of p: a Correlating provider
// pairs each delegation with its end, so it remembers this run's lines.
func normalizerFor(p providers.Provider) func(line string) []Event {
	if c, ok := p.(providers.Correlating); ok {
		return c.NewNormalizer()
	}
	return p.Normalize
}

// Manager owns every run of one project. In-memory state, file-backed logs.
type Manager struct {
	root    string
	Timeout time.Duration

	mu    sync.Mutex
	runs  map[string]*run
	byDir map[string]string // dir -> id of the ACTIVE run (running only)
}

func runsDir(root string) string { return filepath.Join(root, ".hoom", "runs") }

// VentanaRun is how one plan window moved during a run (spec
// costo-por-spec): the percent used at the run's first and last report.
type VentanaRun struct {
	Nombre string  `json:"nombre"` // "5h", "semana" or "<n>min"
	Inicio float64 `json:"inicio"` // percent used at the first report, 0..100
	Fin    float64 `json:"fin"`    // percent used at the last report
	// ReiniciaEn is the reset time of the last report; zero = not reported.
	ReiniciaEn time.Time `json:"reinicia_en,omitzero"`
	// Reiniciada: the reset time moved more than 60 s between two reports
	// of the run, so the window reset mid-run and Fin-Inicio measures nothing.
	Reiniciada bool   `json:"reiniciada,omitempty"`
	Plan       string `json:"plan,omitempty"`
}

// Meta is the DURABLE identity of a run: the jsonl NARRATES, the meta
// IDENTIFIES. Without it a finished run is anonymous the moment the process
// exits — and "which provider wrote this tree?" is exactly the question the
// cross review has to answer without guessing prose. Local telemetry like the
// narration: outside Git, outside the fingerprint, outside the envelope's
// delta.
type Meta struct {
	ID                string    `json:"id"`
	Provider          string    `json:"provider"`
	Role              string    `json:"role,omitempty"`
	Task              string    `json:"task,omitempty"`
	Dir               string    `json:"dir"`
	CreatedAt         time.Time `json:"created_at"`
	Status            string    `json:"status"` // running | done | error | canceled
	ExitCode          int       `json:"exit_code"`
	ProviderSessionID string    `json:"provider_session_id,omitempty"`
	EndedAt           time.Time `json:"ended_at,omitempty"`
	// Isolated turns the guarantee into a durable fact: these tests were
	// written BLIND, from this commit. A terminal line scrolls away; the
	// sidecar is what someone can check months later.
	Isolated     bool   `json:"isolated,omitempty"`
	IsolatedFrom string `json:"isolated_from,omitempty"`
	// Usage is the accumulated cost of the run. In the sidecar because it is
	// the only place that survives the process: a finished run has to be able
	// to say what it cost long after its manager is gone.
	Usage *providers.Usage `json:"usage,omitempty"`
	// Model and Effort are the ones hoom passed to the provider or, when it
	// passed none, the ones the provider said it used (spec costo-por-spec).
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Ventanas is how each plan window the provider reported moved during
	// the run: one entry per window.
	Ventanas []VentanaRun `json:"ventanas,omitempty"`
	// FindingTask is the task the run's findings belong to (the one in
	// EnvTask) when the run has no Task: a review with --spec and no --task
	// runs at the root, and this is what ties its cost to the task even when
	// it ends without a record (spec costo-por-spec, amendment 2). Omitted
	// when the run has a Task or there is no task.
	FindingTask string `json:"finding_task,omitempty"`
	// PID is the process that owns the run while it runs: the only way another
	// process can tell a live run from one whose owner died.
	PID int `json:"pid,omitempty"`
	// ChildPID is the provider's own process. If the owner dies without
	// killing it (hoom serve killed with SIGKILL), the run is still at work
	// while it lives, and nothing may act on its tree (finding b5e187).
	ChildPID int `json:"child_pid,omitempty"`
	// ChildStartedAt is when the provider started: a ChildPID that another
	// process reused started at another time (finding cea64f).
	ChildStartedAt time.Time `json:"child_started_at,omitempty"`
	// TimeoutS is the run's own timeout in seconds. The rule that decides
	// whether a run another process owns is still alive uses it (plus 5
	// minutes); 0 = an older sidecar, which uses the Manager's.
	TimeoutS int `json:"timeout_s,omitempty"`
	// Corte is CorteTiempo when the run died by its timeout
	// (autonomia-entre-firmas): `"corte": "tiempo"` in the sidecar, written
	// with the close. Omitted for any other end (done, error, canceled).
	Corte string `json:"corte,omitempty"`
	// Encierro is the level of the encierro the run had
	// (contencion-del-writer): `"encierro": {...}` (encierro.Info), the one
	// of StartOptions.Encierro, except on Windows, where it is ninguno when
	// procesos.Adoptar could not create the job (encierro.Comprobar); then,
	// with Plan.Exigir above ninguno, hoom killed its tree on start and the
	// run ends in error with encierro.SinJob's text. Omitted for a run started
	// without a Plan (`hoom run`, a role that does not execute, a project
	// without the section `encierro`).
	Encierro *encierro.Info `json:"encierro,omitempty"`
}

// CorteTiempo is Meta.Corte (and Run.Corte) of a run that died by its
// timeout. Same value as envelope.CorteTiempo.
const CorteTiempo = "tiempo"

// vivo says whether the run of meta still has someone working: its owner, or
// the provider its owner left behind while its PID is still that provider
// (not another process that reused it: finding cea64f).
func vivo(meta Meta) bool {
	return meta.PID == 0 || alive(meta.PID) || provider(meta)
}

// provider says whether the provider of meta is still alive and still the
// same process.
func provider(meta Meta) bool {
	return meta.ChildPID > 0 && alive(meta.ChildPID) && procesos.MismoProceso(meta.ChildPID, meta.ChildStartedAt)
}

// idRe is what an id may look like: one file name, no separators, no dots
// that could climb. A sidecar is addressed by its id, so an id is never
// allowed to carry a path.
var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// slugRe is the shape of roles and task slugs.
var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func validID(id string) bool {
	return idRe.MatchString(id) && id != "." && id != ".." && !strings.Contains(id, "..")
}

func slugOK(s string) bool { return s == "" || slugRe.MatchString(s) }

// validStatus accepts the vocabulary and the empty string (a sidecar that
// never said): anything else is not telemetry hoom wrote and never reaches a
// renderer.
func validStatus(s string) bool {
	switch s {
	case "", StatusRunning, StatusDone, StatusError, StatusCanceled:
		return true
	}
	return false
}

func metaPath(root, id string) string { return filepath.Join(runsDir(root), id+".meta.json") }

// writeMeta records a run's identity and says whether it could. Opening a run
// (Start, Input) and naming its provider (execute) need the record: without
// it another process would not see the run working on its tree, so they fail
// (findings da369a, 1da9c4). Closing records (settle, settleMeta) are
// best-effort: the run is already over, and a close that could not be
// written leaves the sidecar saying "running", the safe side: the tree looks
// busy until markOrphans settles it (finding 989bfd).
func writeMeta(root string, meta Meta) error {
	if !validID(meta.ID) {
		return fmt.Errorf("id de run invalido %q", meta.ID) // the id is the address: content never chooses the path
	}
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return hoomfs.AtomicWrite(metaPath(root, meta.ID), append(raw, '\n'), 0o644)
}

// readMeta loads one sidecar by id and refuses one that lies about its
// identity or its shape: the filename is the address, the content only
// describes it. A sidecar planted under another id, or with a status outside
// the vocabulary, is broken telemetry: ignored, never trusted, never
// rendered. Role and task that are not slugs are blanked, not trusted either.
func readMeta(root, id string) (Meta, bool) {
	if !validID(id) {
		return Meta{}, false
	}
	r, err := abrirRuns(root)
	if err != nil {
		return Meta{}, false
	}
	defer r.Close()
	return readMetaEn(r, id)
}

// abrirRuns opens .hoom/runs of root by descriptors: neither .hoom nor runs
// may be a symlink, which would take the reading to another project
// (findings 305cbc and 31a00d). fs.ErrNotExist when there are no runs yet.
func abrirRuns(root string) (*os.Root, error) {
	return hoomfs.AbrirRuta(root, ".hoom", "runs")
}

// maxMeta caps one sidecar: hoom writes a few hundred bytes.
const maxMeta = 1 << 20

// readMetaEn reads the sidecar of run id from the runs directory r, as a
// regular file that is not a symlink, with readMeta's refusals.
func readMetaEn(r *os.Root, id string) (Meta, bool) {
	if !validID(id) {
		return Meta{}, false
	}
	raw, err := hoomfs.LeerRegularEn(r, id+".meta.json", maxMeta)
	if err != nil {
		return Meta{}, false
	}
	return parseMeta(id, raw)
}

// parseMeta is the sidecar of run id from its bytes, with readMeta's
// refusals: another shape, an id that is not its file's, a status hoom does
// not write.
func parseMeta(id string, raw []byte) (Meta, bool) {
	if !validID(id) {
		return Meta{}, false
	}
	meta, ajeno, err := clasificarMeta(id, raw)
	return meta, err == nil && !ajeno
}

// clasificarMeta reads the sidecar of run id once and says what it is: a meta of
// that id; ajeno, a whole meta that is no write of hoom's (another id, a
// status hoom does not write), which is skipped; or an error, when it is not
// a meta at all (not JSON, truncated, a field of another type, without id),
// which is what a partial write leaves and MetasErr reports (findings
// 64323b, be6933). One parse, one classification (finding 20b290).
func clasificarMeta(id string, raw []byte) (meta Meta, ajeno bool, err error) {
	// the reason never quotes the file: a value planted in a field (up to
	// the 1 MiB a sidecar may weigh) would be copied into every warning and
	// the doctor's error (finding 2a04f7)
	if json.Unmarshal(raw, &meta) != nil {
		return Meta{}, false, errors.New("no es un sidecar: JSON invalido o un campo de otro tipo")
	}
	if strings.TrimSpace(meta.ID) == "" {
		return Meta{}, false, errors.New("no es un sidecar: no tiene id")
	}
	if meta.ID != id || !validStatus(meta.Status) {
		return Meta{}, true, nil
	}
	if !slugOK(meta.Role) {
		meta.Role = ""
	}
	if !slugOK(meta.Task) {
		meta.Task = ""
	}
	if !slugOK(meta.FindingTask) || meta.Task != "" {
		meta.FindingTask = ""
	}
	return meta, false, nil
}

// ReadMeta loads one run's sidecar by id, with the same refusals as Metas:
// what the Studio needs to show a run it does not own, without listing all.
func ReadMeta(root, id string) (Meta, bool) { return readMeta(root, id) }

// Metas lists the project's run metas, newest first. A file that is
// unreadable, of another shape or without an id is skipped: broken telemetry
// never breaks a command.
func Metas(root string) []Meta {
	out, _ := MetasErr(root)
	return out
}

// MetasErr is Metas for whoever must not take "unreadable" for "none": a
// runs directory that exists and cannot be listed (or is a symlink, or not a
// directory) is an error, and so is a sidecar it could not open or read
// (findings d0d331 and a2b180) — the sidecars it could read still come back.
// One that does not exist yet is no runs. A file whose name is not a run id
// is not hoom's and is skipped. A sidecar whose name IS a run id and that is
// not a meta (not JSON, truncated, a field of another type, without id) is
// unreadable, never "none" (clasificarMeta):
// that is what a partial write leaves, and it would hide a run from the
// doctor (findings 095223, 7e32e3 -> 64323b). A whole meta of another id or
// with a status hoom does not write is no write of hoom's: it is skipped, as
// in Metas.
func MetasErr(root string) ([]Meta, error) {
	out, sinLeer, err := MetasConIlegibles(root)
	if err != nil {
		return nil, err
	}
	if len(sinLeer) > 0 {
		return out, fmt.Errorf("no se pudieron leer %d sidecar(s) de .hoom/runs: %s", len(sinLeer), strings.Join(sinLeer, "; "))
	}
	return out, nil
}

// MetasConIlegibles is MetasErr with the unreadable sidecars apart, one
// "<name>: <why>" each, for whoever counts them and goes on (`hoom costo`):
// the error is only a runs directory that cannot be listed.
func MetasConIlegibles(root string) ([]Meta, []string, error) {
	return MetasConIlegiblesDonde(root, nil)
}

// MetasConIlegiblesDonde is MetasConIlegibles over the sidecars whose run id
// passes quiere (nil: all of them): the others are not even opened
// (lo-cerrado-no-cuesta, HoyEn por nombre).
func MetasConIlegiblesDonde(root string, quiere func(id string) bool) ([]Meta, []string, error) {
	var out []Meta
	var sinLeer []string
	err := hoomfs.RecorrerDirectorio(root, []string{".hoom", "runs"},
		func(n string) bool {
			return strings.HasSuffix(n, ".meta.json") && (quiere == nil || quiere(strings.TrimSuffix(n, ".meta.json")))
		}, maxMeta,
		func(e hoomfs.Entrada) {
			if e.Err != nil {
				sinLeer = append(sinLeer, fmt.Sprintf("%s: %v", e.Nombre, e.Err))
				return
			}
			id := strings.TrimSuffix(e.Nombre, ".meta.json")
			if !validID(id) {
				return
			}
			meta, ajeno, err := clasificarMeta(id, e.Contenido)
			switch {
			case err != nil:
				sinLeer = append(sinLeer, fmt.Sprintf("%s: %v", e.Nombre, err))
			case !ajeno:
				out = append(out, meta)
			}
		})
	if err != nil {
		return nil, nil, fmt.Errorf("no se pudo leer .hoom/runs: %v", err)
	}
	// stable: ties keep the name order they were read in (finding 3cb01b)
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, sinLeer, nil
}

// ReadEvents reads a run's narration from disk. The Studio needs it for runs
// that ANOTHER process started: their events are on disk, so they can be
// watched even though this manager never owned them. A malformed line is
// skipped, never fatal.
func ReadEvents(root, id string) ([]Event, error) {
	evs, _, err := ReadEventsFrom(root, id, 0)
	return evs, err
}

// openLog opens the narration of run id in root only when it is a regular
// file of root's own runs: a valid name that is a symlink, or a .hoom or a
// runs that is one, would take the reading to another project (finding
// 058fb1). The file is opened without following a symlink (and without
// blocking on a FIFO), so what is read is what was checked.
func openLog(root, id string) (*os.File, error) {
	if !validID(id) {
		return nil, logNoEncontrado{id: id}
	}
	// down from root by descriptors: a .hoom or a runs swapped for a symlink
	// between a look and an open would still be followed by a path
	// (finding 31a00d)
	r, err := abrirRuns(root)
	if err != nil {
		return nil, logNoEncontrado{id: id, causa: err}
	}
	defer r.Close()
	fi, err := r.Lstat(id + ".jsonl")
	if err != nil {
		return nil, logNoEncontrado{id: id, causa: err}
	}
	f, err := hoomfs.AbrirRegularEn(r, id+".jsonl", fi)
	if err != nil {
		return nil, logNoEncontrado{id: id, causa: err}
	}
	return f, nil
}

// logNoEncontrado is openLog's "run no encontrado". Its text is the same
// whatever happened; it unwraps to what happened, so a reader can tell a
// log that is not on this machine (fs.ErrNotExist) from one it could not
// open.
type logNoEncontrado struct {
	id    string
	causa error
}

func (e logNoEncontrado) Error() string { return "run no encontrado: " + e.id }
func (e logNoEncontrado) Unwrap() error { return e.causa }

// ReadDelegations reads only the delegation events of a run (agent and
// agent_end), line by line: the card's history needs no more, and a log that
// carries long tool results is never loaded whole (finding d3c75f). A
// malformed line is skipped, as in ReadEvents.
func ReadDelegations(root, id string) ([]Event, error) {
	f, err := openLog(root, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Event
	keep := func(line []byte) {
		var ev Event
		if json.Unmarshal(bytes.TrimSpace(line), &ev) == nil && (ev.Kind == "agent" || ev.Kind == "agent_end") {
			out = append(out, ev)
		}
	}
	br := bufio.NewReaderSize(f, 64<<10)
	var larga []byte // reused: long lines allocate once per log, not per line
	for {
		linea, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			// a line longer than the buffer is kept whole up to maxDelegacion
			// (its \n aside), whatever its first piece says: kind decides
			// when it is decoded. A longer one is drained without keeping it,
			// so memory stays bounded (finding 2628ba)
			larga = append(larga[:0], linea...)
			entra := true
			for err == bufio.ErrBufferFull {
				var frag []byte
				frag, err = br.ReadSlice('\n')
				entra = entra && len(larga)+len(bytes.TrimSuffix(frag, []byte{'\n'})) <= maxDelegacion
				if entra {
					larga = append(larga, frag...)
				}
			}
			linea = nil
			if entra {
				linea = larga
			}
		}
		if bytes.Contains(linea, marcaDelegacion) {
			keep(linea)
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// maxDelegacion bounds the line of one delegation (its \n aside) that
// ReadDelegations keeps; a longer one is skipped. It bounds the reading, not
// the writing: today only Claude's normalizer emits agent and agent_end, and
// it clips their texts to 300 bytes, so its delegations are a few hundred
// bytes plus the agent and the tool_id. A delegation longer than this is out
// of the contract (enmienda 5 of historia-doctor-y-cinta).
const maxDelegacion = 1 << 20

// marcaDelegacion is a cheap first look at a line: every agent or agent_end
// event has it however its JSON is spaced ("kind":"agent" or "kind": "agent"),
// and only lines that have it are decoded; decoding decides by kind, so a
// line that merely mentions it is decoded and dropped.
var marcaDelegacion = []byte(`"agent`)

// UltimosEventos reads the events of the last max bytes of run id's
// narration in root (all of it when it is shorter): a line cut by the start
// of that window, and a last line that does not parse (a writer may be
// mid-line), are left out. It opens the log like ReadEventsFrom: an id
// that is not a regular file of root's runs is "run no encontrado".
func UltimosEventos(root, id string, max int64) ([]Event, error) {
	f, err := openLog(root, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	desde := int64(0)
	if max > 0 && fi.Size() > max {
		desde = fi.Size() - max
	}
	raw, err := io.ReadAll(io.NewSectionReader(f, desde, fi.Size()-desde))
	if err != nil {
		return nil, err
	}
	if desde > 0 {
		// the window starts mid-line unless the byte before it is a newline
		var antes [1]byte
		if _, err := f.ReadAt(antes[:], desde-1); err != nil || antes[0] != '\n' {
			nl := bytes.IndexByte(raw, '\n')
			if nl < 0 {
				return nil, nil
			}
			raw = raw[nl+1:]
		}
	}
	var out []Event
	for len(raw) > 0 {
		nl := bytes.IndexByte(raw, '\n')
		line := raw
		if nl >= 0 {
			line = raw[:nl]
		}
		var ev Event
		if len(bytes.TrimSpace(line)) > 0 && json.Unmarshal(line, &ev) == nil {
			out = append(out, ev)
		}
		if nl < 0 {
			break
		}
		raw = raw[nl+1:]
	}
	return out, nil
}

// ReadEventsFrom reads the narration from a byte offset and returns the
// events plus the offset of the next unread byte. The Studio polls the logs
// of runs it does not own every second; re-parsing the whole file each time
// would cost more the longer the run talks. A trailing line that does not
// parse is left for the next read: a writer may be mid-line.
func ReadEventsFrom(root, id string, offset int64) ([]Event, int64, error) {
	// the id is the address, as for a sidecar: a run_id that climbs
	// (../../other/.hoom/runs/x) never reaches a log outside runs, nor does
	// a symlink (findings f47433, 058fb1: the history reads run ids from
	// envelopes)
	f, err := openLog(root, id)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, offset, err
		}
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, offset, err
	}
	var out []Event
	consumed := 0
	for consumed < len(raw) {
		nl := bytes.IndexByte(raw[consumed:], '\n')
		line := raw[consumed:]
		if nl >= 0 {
			line = raw[consumed : consumed+nl]
		}
		var ev Event
		blank := len(bytes.TrimSpace(line)) == 0
		parsed := !blank && json.Unmarshal(line, &ev) == nil
		if nl < 0 && !parsed && !blank {
			break // a line still being written: read it next time, whole
		}
		if parsed {
			out = append(out, ev)
		}
		if nl < 0 {
			consumed = len(raw)
		} else {
			consumed += nl + 1
		}
	}
	return out, offset + int64(consumed), nil
}

// NewManager creates the manager and settles orphan logs: a previous serve
// that died mid-run leaves a log without a terminal event; those get an
// explicit error line instead of looking forever alive.
func NewManager(root string) *Manager {
	m := &Manager{root: root, Timeout: DefaultTimeout, runs: map[string]*run{}, byDir: map[string]string{}}
	m.markOrphans()
	return m
}

func (m *Manager) markOrphans() {
	// by descriptors, like every reading of the telemetry: an orphan of
	// another project, reached through a symlink, is not this one's to close
	r, err := abrirRuns(m.root)
	if err != nil {
		return
	}
	defer r.Close()
	entries, err := hoomfs.ListarEn(r)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		fi, err := r.Lstat(e.Name())
		if err != nil {
			continue
		}
		f, err := hoomfs.AbrirRegularEn(r, e.Name(), fi)
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
		var last Event
		if len(lines) == 0 || json.Unmarshal([]byte(lines[len(lines)-1]), &last) != nil {
			continue
		}
		if last.Kind == "end" || last.Kind == "error" {
			continue
		}
		if m.liveElsewhere(strings.TrimSuffix(e.Name(), ".jsonl"), last.TS) {
			continue // its owner is alive and talking: a neighbor, not an orphan
		}
		orphan := Event{TS: time.Now().UTC(), Kind: "error", Detail: "run huerfano: hoom serve termino mientras corria"}
		if f, err := hoomfs.AnexarRegularEn(r, e.Name(), fi); err == nil {
			enc, _ := json.Marshal(orphan)
			f.Write(append(enc, '\n'))
			f.Close()
		}
		m.settleMeta(strings.TrimSuffix(e.Name(), ".jsonl"))
	}
}

// settleMeta closes a sidecar left saying "running" by a process that died.
// Without this a dead run would keep a directory busy forever, and the
// envelope refuses to build a blind tree over a busy tree.
func (m *Manager) settleMeta(id string) {
	meta, ok := readMeta(m.root, id)
	if !ok || meta.Status != StatusRunning {
		return
	}
	meta.Status, meta.ExitCode, meta.EndedAt = StatusError, -1, time.Now().UTC()
	_ = writeMeta(m.root, meta) // best-effort: a close (see writeMeta)
}

// liveElsewhere reports whether a run still in "running" belongs to a process
// that is alive and whose narration is recent enough to be a live invocation:
// every invocation is bounded by Timeout, so a longer silence is a dead run
// whose pid was reused. Without a pid (older sidecars) the log alone cannot
// prove life, and the run counts as an orphan as it always did.
func (m *Manager) liveElsewhere(id string, lastTS time.Time) bool {
	meta, ok := readMeta(m.root, id)
	if !ok || meta.PID == 0 || meta.Status != StatusRunning {
		return false
	}
	// the provider its owner left behind is still at work, as long as it
	// lives and is the same process: no narration speaks for it, nobody is
	// left to write it (findings b5e187 and cea64f)
	if provider(meta) {
		return true
	}
	limite := m.Timeout
	if meta.TimeoutS > 0 {
		// the run's own bound: a run of 2 h is not dead at 35 min
		limite = time.Duration(meta.TimeoutS) * time.Second
	}
	if !lastTS.IsZero() && time.Since(lastTS) > limite+5*time.Minute {
		return false // too old: a live PID may be another process by now
	}
	return alive(meta.PID)
}

// dirFor resolves where a run executes: an explicit directory (the envelope
// passes the blind tree there), the task's worktree, or the project root.
func (m *Manager) dirFor(opts StartOptions) (string, error) {
	if d := strings.TrimSpace(opts.Dir); d != "" {
		if st, err := os.Stat(d); err != nil || !st.IsDir() {
			return "", fmt.Errorf("el directorio de trabajo %q no existe", d)
		}
		return d, nil
	}
	return TaskDir(m.root, opts.Task)
}

// blindDirName is where the envelope keeps its quarantines. A run whose
// directory hangs from there IS a blind run: that is all runcmd needs to know
// about the isolation, and the sidecar records it.
const blindDirName = "isolated"

// blindFrom reports whether dir is a blind tree and, if so, the commit it was
// built from.
func blindFrom(dir string) (string, bool) {
	parent := filepath.Dir(filepath.Clean(dir))
	if filepath.Base(parent) != blindDirName || filepath.Base(filepath.Dir(parent)) != ".hoom" {
		return "", false
	}
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", true // es ciego aunque git no conteste; el commit es lo que falta
	}
	return strings.TrimSpace(string(out)), true
}

// EnvTask is the variable a run puts in its provider's environment with the
// task it belongs to. Whatever the role runs inside — `hoom finding add`
// above all — inherits it, so a finding lands tied to its task without the
// role's contract having to know.
const EnvTask = "HOOM_TASK"

// EnvRole, EnvRun and EnvProvider are what a run puts in its provider's
// environment about itself: the role it embodies, its id and its provider.
// `hoom finding resolve` reads them to know it runs inside a role's run.
const (
	EnvRole     = "HOOM_ROLE"
	EnvRun      = "HOOM_RUN"
	EnvProvider = "HOOM_PROVIDER"
)

// CurrentTask answers which task this process works for: an explicit flag
// wins; without one, the task the run that launched us put in EnvTask;
// without either, none.
func CurrentTask(flag string) string {
	if t := strings.TrimSpace(flag); t != "" {
		return t
	}
	return strings.TrimSpace(os.Getenv(EnvTask))
}

// ErrOtraRama: the task's worktree is there but not on its branch
// hoom/<slug>. It is a worktree to fix, not a task to start: the readers
// that show a card say so (findings 966474, c284d0).
var ErrOtraRama = errors.New("worktree fuera de su rama")

// TaskDir resolves where work for a task happens: its isolated worktree, or
// the project root when no task is given. It is the one gate from a task's
// slug to a folder: every command that runs, saves, discards or closes in a
// task asks here (finding 28c350). The slug must be one, no step of
// .hoom/worktrees/<slug> may be a symlink (a tracked one would take the
// task to another repository), and the folder must be a worktree root's
// repository registered at that path and on its branch hoom/<slug>, not a
// plain folder, a copy or a folder that points at another task's worktree
// (findings 28c350, 68644c).
func TaskDir(root, task string) (string, error) {
	if task == "" {
		return root, nil
	}
	if !item.ValidSlug(task) {
		return "", fmt.Errorf("tarea invalida %q: un slug usa minusculas, numeros y guiones (mira 'hoom task list')", task)
	}
	wt := filepath.Join(root, ".hoom", "worktrees", task)
	for _, d := range []string{filepath.Join(root, ".hoom"), filepath.Dir(wt), wt} {
		st, err := os.Lstat(d)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			// one that cannot be read is not a "no" (finding 48eeed)
			return "", fmt.Errorf("no pude comprobar la tarea %q: %w en %s: %v", task, gitx.ErrSinComprobar, d, err)
		}
		if err != nil || !st.IsDir() {
			return "", fmt.Errorf("la tarea %q no existe (mira 'hoom task list')", task)
		}
	}
	// git that cannot answer is not a "no": the error says so, and wraps
	// gitx.ErrSinComprobar for the readers that would hide the task
	rama, ok, err := gitx.WorktreeDe(root, wt)
	if err != nil {
		return "", fmt.Errorf("no pude comprobar la tarea %q: %w", task, err)
	}
	if !ok {
		return "", fmt.Errorf("la tarea %q no existe: %s no es un worktree de este repositorio (mira 'hoom task list')", task, filepath.Join(".hoom", "worktrees", task))
	}
	// its branch is hoom/<slug>, the one task done closes: on another
	// branch its commits would land on another task (finding 68644c)
	if want := "refs/heads/hoom/" + task; rama != want {
		en := "con HEAD separado"
		if rama != "" {
			en = "en la rama " + strings.TrimPrefix(rama, "refs/heads/")
		}
		return "", fmt.Errorf("%w: la tarea %q esta %s y no en hoom/%s: volve a su rama en %s", ErrOtraRama, task, en, task, filepath.Join(".hoom", "worktrees", task))
	}
	return wt, nil
}

// TareaDe is the task whose worktree is dir (spec riesgo-efectivo-y-tamano,
// «La tarea del veredicto»), when dir, cleaned and absolute, is exactly
// <principal>/.hoom/worktrees/<slug>, where <principal> is dir's main
// checkout (gitx.CheckoutPrincipal), and TaskDir(<principal>, slug) says:
//
//   - dir back (a worktree of the repository on its branch hoom/<slug>), or
//     ErrOtraRama (that worktree on another branch or with HEAD detached):
//     the task is slug, as the worktree where verify runs (finding 22a836);
//   - gitx.ErrSinComprobar (git, or a Lstat, could not answer): the task is
//     slug and sinComprobar is true, so verify reads its card as one that
//     cannot be read (rule 1: alto);
//   - anything else: "" (aclaracion 12).
//
// When git cannot give dir's main checkout (gitx.CheckoutPrincipal fails),
// dir of the shape <P>/.hoom/worktrees/<slug>, with a valid slug and a
// <P>/.git that is there or cannot be read, is also slug with sinComprobar
// true: git did not answer, and a "no" is not known (finding 64221a). With
// no <P>/.git it is outside a repository: "". git's stderr is not read.
//
// So "" is any other tree: the main checkout, a folder inside the worktree
// (a blind tree nested in it included), a plain folder or a copy under
// .hoom/worktrees/ that is not a worktree, a path that does not exist, and a
// dir outside a git repository. `hoom verify` without an envelope takes its
// task from here.
func TareaDe(dir string) (slug string, sinComprobar bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(abs))
	if err != nil {
		return "", false
	}
	principal, ok := gitx.CheckoutPrincipal(real)
	if !ok {
		return tareaSinGit(real)
	}
	rel, err := filepath.Rel(principal, real)
	if err != nil {
		return "", false
	}
	partes := strings.Split(filepath.ToSlash(rel), "/")
	if len(partes) != 3 || partes[0] != ".hoom" || partes[1] != "worktrees" {
		return "", false
	}
	wt, err := TaskDir(principal, partes[2])
	switch {
	case err == nil && filepath.Clean(wt) == real:
		return partes[2], false
	case err == nil:
		return "", false
	case errors.Is(err, ErrOtraRama):
		// the task's own worktree off its branch: still its task, with
		// the same card (a detached HEAD does not drop a card's tipo)
		return partes[2], false
	case errors.Is(err, gitx.ErrSinComprobar):
		return partes[2], true
	}
	return "", false
}

// tareaSinGit is TareaDe for a dir whose main checkout git could not give:
// slug and true when real is <P>/.hoom/worktrees/<slug>, slug is valid and
// the Lstat of <P>/.git does not say it does not exist; "" and false
// otherwise (outside a repository).
func tareaSinGit(real string) (string, bool) {
	slug := filepath.Base(real)
	worktrees := filepath.Dir(real)
	hoom := filepath.Dir(worktrees)
	if filepath.Base(worktrees) != "worktrees" || filepath.Base(hoom) != ".hoom" || !item.ValidSlug(slug) {
		return "", false
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(hoom), ".git")); errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	return slug, true
}

// Busy reports the run currently active in dir, if any. In-process state is
// authoritative; the sidecars cover a run another process started and has not
// settled yet. The envelope asks BEFORE building a blind tree: transplanting
// into a tree somebody else is editing would blame the role for the collision.
func (m *Manager) Busy(dir string) (string, bool) {
	m.mu.Lock()
	id, ok := m.byDir[dir]
	m.mu.Unlock()
	if ok {
		return id, true
	}
	return Active(m.root, dir)
}

// Check is Start's translation of opts without starting anything: the
// provider exists and takes every option asked for (Strict refuses what it
// does not). A caller that must decide before writing anything asks here.
func Check(opts StartOptions) error {
	p, err := providers.Lookup(opts.Provider)
	if err != nil {
		return err
	}
	_, err = p.Command(opts.request(opts.Prompt, opts.ResumeID, false))
	return err
}

// EsperaArbol is how long a discard or a save waits for a run that is being
// registered on the same tree.
const EsperaArbol = 2 * time.Second

// esperaRegistro is how long registering a run waits for a discard or a save
// of its tree to finish.
const esperaRegistro = 30 * time.Second

// LockArbol takes the lock of the working tree dir. Registering a run on it
// (Start, Input) and checking-then-acting on it (Discard, Save) take it, so
// no run starts between a "no run is active" check and the action that
// relies on it (findings b6e55b and ac2feb); a run does not hold it while it
// works. It lives in the repository's common git dir, keyed by the tree's
// real path: the CLI in the project, the CLI in a task worktree and the
// Studio find the same one, and nothing is written inside the tree (a blind
// tree stays as it is). A dir outside any git repository has nothing a
// discard or a save could race with: the lock is then a no-op. Any other
// failure of git (missing, unsafe directory, no permission) is an error:
// two processes that disagree on where the lock is would not exclude each
// other (finding 7a04de).
func LockArbol(dir string, wait time.Duration) (func(), error) {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("git", "-C", real, "rev-parse", "--path-format=absolute", "--git-common-dir")
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANGUAGE=C") // the message is read: untranslated
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return func() {}, nil
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("no pude ubicar el candado del arbol %s: git rev-parse: %s", real, msg)
	}
	sum := sha256.Sum256([]byte(real))
	path := filepath.Join(strings.TrimSpace(string(out)), "hoom-locks", hex.EncodeToString(sum[:8])+".lock")
	return hoomfs.Lock(path, wait)
}

// lockRegistro is LockArbol for registering a run: it waits longer, and says
// what it waited for.
func lockRegistro(dir string) (func(), error) {
	unlock, err := LockArbol(dir, esperaRegistro)
	if errors.Is(err, hoomfs.ErrLocked) {
		return nil, fmt.Errorf("se esta guardando o descartando el trabajo de %s: el run no arranco. Accion: vuelve a lanzarlo cuando termine", dir)
	}
	return unlock, err
}

// Active is the live run whose tree is dir, from its sidecar: in root's runs
// and in dir's own, where a run started from inside a task's worktree keeps
// it (finding f237b9).
func activeIDs(root, dir string) []string {
	var ids []string
	seen := map[string]bool{}
	for _, base := range []string{root, dir} {
		for _, meta := range Metas(base) {
			if meta.Status == StatusRunning && meta.Dir == dir && vivo(meta) && !seen[meta.ID] {
				seen[meta.ID] = true
				ids = append(ids, meta.ID)
			}
		}
	}
	return ids
}

func Active(root, dir string) (string, bool) {
	if ids := activeIDs(root, dir); len(ids) > 0 {
		return ids[0], true
	}
	return "", false
}

// nombreRunRe is the shape newID gives a run: <AAAAMMDD>T<HHMMSS>_<hex>, UTC.
var nombreRunRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}_[0-9a-f]+$`)

// FechaDelNombre is the UTC date (midnight UTC) a run id carries when it has
// newID's shape and a real date and time; ok false for any other name.
func FechaDelNombre(id string) (time.Time, bool) {
	if !nombreRunRe.MatchString(id) {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102T150405", id[:15])
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), true
}

func newID() string {
	raw := make([]byte, 3)
	rand.Read(raw)
	return time.Now().UTC().Format("20060102T150405") + "_" + hex.EncodeToString(raw)
}

// Start launches a new run. One active run per directory: a busy directory
// returns ErrBusy with the running id. The provider translates the request
// BEFORE anything is created, so a Strict refusal leaves no run and no log.
func (m *Manager) Start(opts StartOptions) (Run, error) {
	if strings.TrimSpace(opts.Prompt) == "" {
		return Run{}, fmt.Errorf("prompt vacio")
	}
	p, err := providers.Lookup(opts.Provider)
	if err != nil {
		return Run{}, err
	}
	if _, err := exec.LookPath(p.Bin()); err != nil {
		return Run{}, fmt.Errorf("el provider %q no esta instalado (no se encontro %q en PATH); instala su CLI primero", opts.Provider, p.Bin())
	}
	dir, err := m.dirFor(opts)
	if err != nil {
		return Run{}, err
	}
	inv, err := p.Command(opts.request(opts.Prompt, opts.ResumeID, false))
	if err != nil {
		return Run{}, err
	}
	// the run is registered under its tree's lock: a discard or a save that
	// checked "no run is active" has finished acting when it gets it
	unlock, err := lockRegistro(dir)
	if err != nil {
		return Run{}, err
	}
	defer unlock()
	// a run another process registered on the tree counts too: under the
	// lock, nobody registers one between this check and ours (finding
	// 57eff9). With AllowConcurrent, EVERY active run on dir must belong to
	// this Manager and also allow concurrency.
	if ids := activeIDs(m.root, dir); len(ids) > 0 {
		if !opts.AllowConcurrent {
			return Run{}, ErrBusy{RunID: ids[0]}
		}
		m.mu.Lock()
		for _, id := range ids {
			if existing, exists := m.runs[id]; !exists || !existing.opts.AllowConcurrent {
				m.mu.Unlock()
				return Run{}, ErrBusy{RunID: id}
			}
		}
		m.mu.Unlock()
	}

	m.mu.Lock()
	for otherID, existing := range m.runs {
		if existing.dir == dir && existing.info.Status == StatusRunning {
			if !opts.AllowConcurrent || !existing.opts.AllowConcurrent {
				m.mu.Unlock()
				return Run{}, ErrBusy{RunID: otherID}
			}
		}
	}
	id := newID()
	if err := os.MkdirAll(runsDir(m.root), 0o755); err != nil {
		m.mu.Unlock()
		return Run{}, err
	}
	logFile, err := os.Create(filepath.Join(runsDir(m.root), id+".jsonl"))
	if err != nil {
		m.mu.Unlock()
		return Run{}, err
	}
	r := &run{
		info: Run{ID: id, Provider: p.Name(), Task: opts.Task, Status: StatusRunning, ExitCode: -1, CreatedAt: time.Now().UTC()},
		dir:  dir, provider: p, opts: opts, log: logFile, normalize: normalizerFor(p),
	}
	r.meta = Meta{
		ID: id, Provider: p.Name(), Role: opts.Role, Task: opts.Task, Dir: dir,
		CreatedAt: r.info.CreatedAt, Status: StatusRunning, ExitCode: -1, PID: os.Getpid(),
		TimeoutS: int(m.timeoutOf(opts) / time.Second),
		Model:    strings.TrimSpace(opts.Model), Effort: strings.TrimSpace(opts.Effort),
	}
	r.meta.IsolatedFrom, r.meta.Isolated = blindFrom(dir)
	if opts.Encierro != nil {
		info := opts.Encierro.Info
		r.meta.Encierro = &info
	}
	// a run with no task (a review with --spec and no --task, at the root)
	// keeps the task of its findings: the only fact that ties its cost to
	// the task when it ends with no record (costo-por-spec, amendment 2)
	if opts.Task == "" && opts.FindingTask != "" && slugRe.MatchString(opts.FindingTask) {
		r.meta.FindingTask = opts.FindingTask
	}
	// the sidecar is how another process sees this run: without it the run
	// would not exclude anybody, so it does not start (finding da369a)
	if err := writeMeta(m.root, r.meta); err != nil {
		m.mu.Unlock()
		logFile.Close()
		os.Remove(filepath.Join(runsDir(m.root), id+".jsonl"))
		return Run{}, fmt.Errorf("no se pudo registrar el run: %v", err)
	}
	m.runs[id] = r
	m.byDir[dir] = id
	m.mu.Unlock()

	m.append(r, Event{TS: time.Now().UTC(), Kind: "start",
		Detail: fmt.Sprintf("run %s: %s en %s", id, p.Name(), displayDir(opts, r.meta.Isolated))})
	m.warnIgnored(r, inv.Ignored)
	// snapshot ANTES de lanzar la goroutine: execute escribe r.info en
	// paralelo y una copia sin lock seria una carrera de datos.
	m.mu.Lock()
	info := r.info
	m.mu.Unlock()
	go m.execute(r, inv)
	return info, nil
}

// Input continues a finished run's session with the next prompt (the "spec
// aprobado, adelante" of the tutorial). The run's original options travel
// again (a system prompt applies per launch) and the provider picks the
// strongest session mechanism it supports: resume by id when the session
// was captured, else continue-in-directory, else a fresh invocation — and
// the log says which. Declared degradation, never silent.
func (m *Manager) Input(id, prompt string) (Run, error) {
	if strings.TrimSpace(prompt) == "" {
		return Run{}, fmt.Errorf("prompt vacio")
	}
	m.mu.Lock()
	r, ok := m.runs[id]
	m.mu.Unlock()
	if !ok {
		return Run{}, fmt.Errorf("run no encontrado: %s", id)
	}
	// like Start: the run goes back to running under its tree's lock, and
	// not while another process's run works on the tree
	unlock, err := lockRegistro(r.dir)
	if err != nil {
		return Run{}, err
	}
	defer unlock()
	if active, ok := Active(m.root, r.dir); ok && active != id {
		return Run{}, ErrBusy{RunID: active}
	}
	m.mu.Lock()
	if r.info.Status == StatusRunning {
		m.mu.Unlock()
		return Run{}, ErrBusy{RunID: id}
	}
	if active, busy := m.byDir[r.dir]; busy {
		m.mu.Unlock()
		return Run{}, ErrBusy{RunID: active}
	}
	// Command is a pure translation: safe under the lock, and a refusal
	// leaves the run exactly as it was.
	// the session to resume: the one the provider reported, else the one
	// this run was asked to resume from the start
	resumeID := r.info.ProviderSessionID
	if resumeID == "" {
		resumeID = r.opts.ResumeID
	}
	inv, err := r.provider.Command(r.opts.request(prompt, resumeID, true))
	if err != nil {
		m.mu.Unlock()
		// Strict forbids silent degradation, and losing the session is the
		// loudest one: a fresh invocation does not continue anything, the
		// model starts from zero. The refusal leaves the run exactly as it
		// was — terminal, its directory free, its log untouched.
		var unsup providers.ErrUnsupported
		if errors.As(err, &unsup) && contains(unsup.Fields, providers.FieldContinue) {
			return Run{}, ErrNoContinuation{Provider: r.provider.Name(), RunID: id}
		}
		return Run{}, err
	}
	// like Start: the sidecar is how another process sees the run working
	// again, so without it the run does not continue, and the refusal leaves
	// it exactly as it was (finding 1da9c4)
	meta := r.meta
	meta.Status, meta.ExitCode, meta.Corte = StatusRunning, -1, ""
	if err := writeMeta(m.root, meta); err != nil {
		m.mu.Unlock()
		return Run{}, fmt.Errorf("no se pudo registrar la continuacion del run: %v", err)
	}
	r.info.Status = StatusRunning
	r.info.ExitCode = -1
	r.info.Corte = ""
	r.canceled = false
	r.meta = meta
	m.byDir[r.dir] = id
	m.mu.Unlock()

	// una sola linea sobre la sesion perdida, y que dice lo que importa: no
	// que se ignoro un campo, sino que el contexto anterior no viaja
	m.warnIgnored(r, without(inv.Ignored, providers.FieldContinue))
	if contains(inv.Ignored, providers.FieldContinue) {
		m.append(r, Event{TS: time.Now().UTC(), Kind: "text",
			Detail: fmt.Sprintf("aviso: %s no continua sesiones en headless; esta invocacion empieza de cero (el contexto anterior no viaja)", r.provider.Name())})
	}
	m.mu.Lock()
	info := r.info
	m.mu.Unlock()
	go m.execute(r, inv)
	return info, nil
}

// warnIgnored records declared degradation: one visible line per request
// field the provider could not honor.
func (m *Manager) warnIgnored(r *run, ignored []string) {
	for _, f := range ignored {
		m.append(r, Event{TS: time.Now().UTC(), Kind: "text",
			Detail: fmt.Sprintf("aviso: %s no soporta %s; se ignora", r.provider.Name(), f)})
	}
}

// without drops one field from an Ignored list: the caller that reports it
// with its own words does not want the generic line too.
func without(list []string, drop string) []string {
	var out []string
	for _, s := range list {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Cancel terminates the active subprocess. The log survives complete.
func (m *Manager) Cancel(id string) (Run, error) {
	m.mu.Lock()
	r, ok := m.runs[id]
	if !ok {
		m.mu.Unlock()
		return Run{}, fmt.Errorf("run no encontrado: %s", id)
	}
	if r.info.Status != StatusRunning || r.cancel == nil {
		info := r.info
		m.mu.Unlock()
		return info, fmt.Errorf("el run %s no esta corriendo (estado %s)", id, info.Status)
	}
	r.canceled = true
	cancel := r.cancel
	m.mu.Unlock()
	// El estado terminal (canceled) y el evento de cierre los escribe
	// settle cuando el subproceso muere: el log siempre queda completo.
	cancel()
	return m.Get(id)
}

// Get returns a run's current public state.
func (m *Manager) Get(id string) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return Run{}, fmt.Errorf("run no encontrado: %s", id)
	}
	return r.info, nil
}

// Events returns the run's events from index `after` on (incremental poll).
func (m *Manager) Events(id string, after int) (Run, []Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return Run{}, nil, fmt.Errorf("run no encontrado: %s", id)
	}
	if after < 0 {
		after = 0
	}
	if after > len(r.events) {
		after = len(r.events)
	}
	evs := make([]Event, len(r.events)-after)
	copy(evs, r.events[after:])
	return r.info, evs, nil
}

// List returns every run, newest first.
func (m *Manager) List() []Run {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Run, 0, len(m.runs))
	for _, r := range m.runs {
		out = append(out, r.info)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CreatedAt.After(out[i].CreatedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// Wait blocks until the run leaves the running state (CLI usage).
func (m *Manager) Wait(id string) Run {
	for {
		info, err := m.Get(id)
		if err != nil || info.Status != StatusRunning {
			return info
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// execute runs ONE subprocess invocation of the provider and settles state.
func (m *Manager) execute(r *run, inv providers.Invocation) {
	timeout := m.timeoutOf(r.opts)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	m.mu.Lock()
	r.cancel = cancel
	m.mu.Unlock()
	defer cancel()
	// a narration that already broke (the start line, or an earlier
	// invocation of the run) launches nothing more
	if err := r.logBroken(); err != nil {
		m.settle(r, StatusError, -1, detalleLogRoto(r.info.ID, err))
		return
	}

	cmd := exec.CommandContext(ctx, inv.Bin, inv.Args...) // nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command -- el binario sale del registro de providers y los argumentos los arma su adapter
	cmd.Dir = r.dir
	// The run tells whatever it launches which task it belongs to, which
	// role it embodies, its id and its provider — always, empty without a
	// value, so one inherited from the parent never leaks in. exec keeps the
	// LAST value of a repeated key.
	task := r.opts.FindingTask
	if task == "" {
		task = r.opts.Task
	}
	cmd.Env = append(os.Environ(), EnvTask+"="+task, EnvRole+"="+r.opts.Role,
		EnvRun+"="+r.info.ID, EnvProvider+"="+r.opts.Provider)
	// a prompt too large for argv (E2BIG on Linux, the 32 KiB command line on
	// Windows) travels by stdin; the adapter left it out of Args. It is a
	// pipe WE write and close, not an exec copier: an orphan that inherits
	// stdin and never reads cannot keep Wait from returning.
	var stdin io.WriteCloser
	if inv.Stdin != "" {
		w, err := cmd.StdinPipe()
		if err != nil {
			m.settle(r, StatusError, -1, "no se pudo lanzar el provider "+r.provider.Name()+": sin pipe de entrada")
			return
		}
		stdin = w
	}

	stdout, err1 := cmd.StdoutPipe()
	stderr, err2 := cmd.StderrPipe()
	if err1 != nil || err2 != nil {
		m.settle(r, StatusError, -1, "no se pudo lanzar el provider "+r.provider.Name()+": sin pipes")
		return
	}
	// with a plan (a role that executes, with a task, in a project with the
	// section encierro) the provider runs enclosed: bwrap around it, and
	// the run's gracia (none) kept (contencion-del-writer)
	// a plan with no mechanism (level ninguno) only carries its level to the
	// sidecar: the run starts as today
	plan := r.opts.Encierro
	if plan != nil && plan.Info.Mecanismo == "" {
		plan = nil
	}
	if plan != nil {
		if err := encierro.Envolver(cmd, *plan); err != nil {
			m.settle(r, StatusError, -1, fmt.Sprintf("no se pudo encerrar el provider %s: %v", r.provider.Name(), err))
			return
		}
	}
	var errArranque error
	if plan != nil {
		errArranque = encierro.Arrancar(cmd, 0)
	} else {
		errArranque = arrancar(cmd)
	}
	if errArranque != nil {
		// the cause matters: a missing binary and an argv too large (E2BIG
		// with a huge --system-prompt) look the same otherwise
		m.settle(r, StatusError, -1, fmt.Sprintf("no se pudo lanzar el provider %s: %v", r.provider.Name(), errArranque))
		return
	}
	if plan != nil {
		defer encierro.Liberar(cmd)
	} else {
		defer soltarGrupo(cmd.Process.Pid)
	}
	// the provider's PID keeps the run alive for other processes if this
	// one dies: without it on disk the run is not protected, so it does not
	// go on (finding da369a)
	// the level the run really had (ronda 1, decision 22): on Windows,
	// without the job nothing contains its processes; with exigir above
	// ninguno its tree is already dead and the run closes in error with why
	var sinJob error
	var real *encierro.Info
	if plan != nil {
		info, err := encierro.Comprobar(cmd, *plan)
		real, sinJob = &info, err
	}
	m.mu.Lock()
	if real != nil {
		r.meta.Encierro = real
	}
	r.meta.ChildPID, r.meta.ChildStartedAt = cmd.Process.Pid, time.Now().UTC()
	errPID := writeMeta(m.root, r.meta)
	m.mu.Unlock()
	if errPID != nil {
		procesos.MatarGrupo(cmd.Process.Pid)
	}
	// Si un hijo huerfano del provider retiene los pipes tras el kill,
	// los cerramos por la fuerza pasada una gracia: cancelar (o el timeout)
	// nunca puede colgar el cockpit esperando un EOF que no llega.
	go func() {
		<-ctx.Done()
		time.Sleep(3 * time.Second)
		stdout.Close()
		stderr.Close()
		if stdin != nil {
			stdin.Close() // destraba la escritura del prompt si nadie lo lee
		}
	}()
	// escrito dice si el pedido entero entro por stdin: un CLI que lee un
	// prefijo y sale con 0 no puede cerrar el run como hecho
	var escrito chan error
	if stdin != nil {
		escrito = make(chan error, 1)
		go func() {
			_, err := io.WriteString(stdin, inv.Stdin)
			stdin.Close() // su error no importa: Wait tambien lo cierra
			escrito <- err
		}()
	}

	// the run's normalizer, the same for every invocation of the run
	normalize := r.normalize
	var wg sync.WaitGroup
	var descartadas atomic.Int64
	// ultimo is when the provider last narrated in this invocation (0 =
	// never): the timeout's message depends on it
	var ultimo atomic.Int64
	narro := func(t int64) {
		// stdout and stderr each bring their own time: the later one stays
		for {
			old := ultimo.Load()
			if t <= old || ultimo.CompareAndSwap(old, t) {
				return
			}
		}
	}
	inicio := time.Now()
	med, _ := r.provider.(providers.Medidor)
	scan := func(src io.Reader, isErr bool) {
		defer wg.Done()
		fuente := "stdout"
		if isErr {
			fuente = "stderr"
		}
		// a line counts from when its bytes arrived, not from when it ends:
		// the pipe's close at the timeout ends a line the provider wrote long
		// before, and that is not narrating (finding d4e3bf)
		ll := &llegada{r: src}
		// a line over the cap is read to its end and dropped, and the
		// reading goes on: a provider is never left blocked on a pipe
		// nobody drains, and the drop is said (finding e8e42c)
		lineas(ll, MaxLinea, func(line string) {
			if isErr {
				if strings.TrimSpace(line) != "" {
					narro(ll.t)
					m.append(r, Event{TS: time.Now().UTC(), Kind: "text", Detail: "stderr: " + line})
				}
				return
			}
			for _, ev := range normalize(line) {
				narro(ll.t)
				m.append(r, ev)
			}
			if med != nil {
				m.anotarMedicion(r, med.MedirLinea(line))
			}
		}, func(n int) {
			// a dropped line is output too: the provider is narrating
			narro(ll.t)
			descartadas.Add(1)
			m.append(r, Event{TS: time.Now().UTC(), Kind: "text",
				Detail: fmt.Sprintf("aviso: hoom descarto una linea de %s de %d bytes del provider: supera el tope de %d bytes por linea", fuente, n, MaxLinea)})
		})
	}
	wg.Add(2)
	go scan(stdout, false)
	go scan(stderr, true)
	wg.Wait()
	err := cmd.Wait()

	exit := 0
	status := StatusDone
	detail := "invocacion completada"
	corte := ""
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		status, exit = StatusError, -1
		detail = detalleTimeout(timeout, inicio, ultimo.Load(), r.opts.Role)
		corte = CorteTiempo
	case m.wasCanceled(r):
		status, exit = StatusCanceled, -1
		detail = "cancelado por el operador"
	case err != nil:
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			exit = -1
		}
		status = StatusError
		detail = fmt.Sprintf("el provider termino con exit %d", exit)
	}
	if errPID != nil {
		status, exit = StatusError, -1
		detail = fmt.Sprintf("no se pudo registrar el PID del provider (%v): el run se corto", errPID)
		corte = ""
	}
	if sinJob != nil {
		// hoom killed it on start: what it did before is not a result
		status, exit = StatusError, -1
		detail = sinJob.Error()
		corte = ""
	}
	if escrito != nil {
		// Wait ya cerro el pipe: la escritura termino, bien o mal
		if werr := <-escrito; werr != nil && status == StatusDone {
			status = StatusError
			detail = fmt.Sprintf("el provider no leyo el pedido entero por stdin (%d bytes): %v", len(inv.Stdin), werr)
		}
	}
	if n := descartadas.Load(); n > 0 && status == StatusDone {
		// the close says it too: a dropped line can be the one that carried
		// the result
		detail = fmt.Sprintf("%s; hoom descarto %d linea(s) del provider de mas de %d bytes", detail, n, MaxLinea)
	}
	if lerr := r.logBroken(); lerr != nil {
		// the cut is the log's, whatever the provider did after it
		status, exit = StatusError, -1
		detail = detalleLogRoto(r.info.ID, lerr)
		corte = ""
	}
	m.mu.Lock()
	r.corte = corte
	m.mu.Unlock()
	m.settle(r, status, exit, detail)
}

// timeoutOf is the bound of each invocation of a run with opts: its own, or
// the Manager's.
func (m *Manager) timeoutOf(opts StartOptions) time.Duration {
	if opts.Timeout > 0 {
		return opts.Timeout
	}
	return m.Timeout
}

// detalleTimeout says why a run's time ran out, from its last narration: a
// CLI that narrated in the last VentanaNarrando was working, not waiting for
// a permission, and the action is a longer timeout (where it is set depends
// on the role) or a smaller request.
func detalleTimeout(timeout time.Duration, inicio time.Time, ultimo int64, role string) string {
	silencio := time.Since(inicio)
	if ultimo != 0 {
		silencio = time.Since(time.Unix(0, ultimo))
	}
	if ultimo != 0 && silencio < VentanaNarrando {
		donde := "--timeout o agents." + role + ".timeout en hoom.yaml"
		switch role {
		case "":
			donde = "--timeout" // hoom run: no role, no hoom.yaml key
		case "reviewer":
			donde = "--timeout o review.timeout en hoom.yaml"
		}
		return fmt.Sprintf("timeout tras %s: la CLI seguia narrando (ultimo evento hace %ds), no esperaba un permiso. Accion: subi el tiempo limite (%s) o pedi menos por run",
			Duracion(timeout), int(silencio/time.Second), donde)
	}
	return fmt.Sprintf("timeout tras %s sin narracion desde hace %s: la CLI puede estar esperando un permiso interactivo. Accion: preconfigura sus permisos headless",
		Duracion(timeout), Duracion(silencio))
}

// Duracion renders a duration the way hoom prints a timeout: 45m, 1h30m,
// 2h, 30s (to the second).
func Duracion(d time.Duration) string {
	d = d.Round(time.Second)
	if d <= 0 {
		return "0s"
	}
	out := ""
	if h := d / time.Hour; h > 0 {
		out += fmt.Sprintf("%dh", h)
	}
	if m := (d % time.Hour) / time.Minute; m > 0 {
		out += fmt.Sprintf("%dm", m)
	}
	if s := (d % time.Minute) / time.Second; s > 0 {
		out += fmt.Sprintf("%ds", s)
	}
	return out
}

func (m *Manager) wasCanceled(r *run) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return r.canceled
}

func (m *Manager) settle(r *run, status string, exit int, detail string) {
	// what the provider wrote in its own session file is read before the
	// lock: a file, and the close waits for nobody (spec costo-por-spec)
	sesion := m.medirSesion(r)
	kind := "end"
	if status != StatusDone {
		kind = "error"
	}
	ev := Event{TS: time.Now().UTC(), Kind: kind, Detail: detail}
	if !m.append(r, ev) {
		// the log could not take the close: the run ends cut by it, and the
		// close is published in memory alone — the one event the log lacks,
		// since it is the one that says why (finding 186b1a)
		if err := r.logBroken(); err != nil {
			status, exit = StatusError, -1
			ev = Event{TS: ev.TS, Kind: "error", Detail: detalleLogRoto(r.info.ID, err)}
		}
		r.logMu.Lock()
		m.publicar(r, ev)
		r.logMu.Unlock()
	}
	m.mu.Lock()
	r.info.Status = status
	r.info.ExitCode = exit
	r.cancel = nil
	r.meta.Status, r.meta.ExitCode = status, exit
	r.meta.ProviderSessionID, r.meta.EndedAt = r.info.ProviderSessionID, time.Now().UTC()
	// the timeout's cut is said in the sidecar and in the public state, and
	// only by the close that had it (autonomia-entre-firmas)
	r.info.Corte, r.meta.Corte = r.corte, r.corte
	r.corte = ""
	medir(r, sesion)
	if m.byDir[r.dir] == r.info.ID {
		delete(m.byDir, r.dir)
		for otherID, other := range m.runs {
			if other != r && other.dir == r.dir && other.info.Status == StatusRunning {
				m.byDir[r.dir] = otherID
				break
			}
		}
	}
	// el meta se escribe ANTES de soltar el lock, como en Start: quien ve el
	// run cerrado (Get, Wait, Events) ya puede leer su meta cerrado, y ningun
	// archivo aparece despues de que el run dejo de estar en curso.
	_ = writeMeta(m.root, r.meta) // best-effort: a close (see writeMeta)
	m.mu.Unlock()
}

// anotarMedicion keeps what one stdout line said about the model and the
// plan windows.
func (m *Manager) anotarMedicion(r *run, med providers.Medicion) {
	if med.Model == "" && len(med.Muestras) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if med.Model != "" {
		r.modelo = med.Model
	}
	r.muestras = append(r.muestras, med.Muestras...)
}

// medirSesion reads what the provider wrote about the run in its own
// session file, since the run started. No file, an unreadable one or a
// provider without one is the zero Medicion: the run closes the same.
func (m *Manager) medirSesion(r *run) providers.Medicion {
	med, ok := r.provider.(providers.Medidor)
	if !ok {
		return providers.Medicion{}
	}
	m.mu.Lock()
	sid, desde := r.info.ProviderSessionID, r.info.CreatedAt
	m.mu.Unlock()
	if sid == "" {
		return providers.Medicion{}
	}
	ses, err := med.MedirSesion(sid, desde)
	if err != nil {
		return providers.Medicion{}
	}
	return ses
}

// medir fills the meta's model, effort and windows from what hoom passed and
// what the provider said: hoom's choice first, the provider's when hoom made
// none. The caller holds m.mu.
func medir(r *run, sesion providers.Medicion) {
	if r.meta.Model == "" {
		r.meta.Model = primero(r.modelo, sesion.Model)
	}
	if r.meta.Effort == "" {
		r.meta.Effort = strings.TrimSpace(sesion.Effort)
	}
	muestras := append(append([][]providers.Ventana{}, r.muestras...), sesion.Muestras...)
	r.meta.Ventanas = ventanasDe(muestras)
}

func primero(vs ...string) string {
	for _, v := range vs {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// UmbralReinicio is how far a window's reset time may move between two
// reports and still be the same window: Codex jitters it by a second.
const UmbralReinicio = 60 * time.Second

// ventanasDe turns the reports of a run, oldest first, into one VentanaRun
// per window: the first report's percent, the last one's, the last reset
// time, and reiniciada when the reset time moved more than UmbralReinicio
// between two reports (the window reset mid-run). Nil when there were none.
func ventanasDe(muestras [][]providers.Ventana) []VentanaRun {
	por := map[string]*VentanaRun{}
	conocido := map[string]time.Time{} // the last reset time some report gave
	var orden []string
	for _, snap := range muestras {
		for _, v := range snap {
			w, ok := por[v.Nombre]
			if !ok {
				w = &VentanaRun{Nombre: v.Nombre, Inicio: v.Usado}
				por[v.Nombre] = w
				orden = append(orden, v.Nombre)
			} else if CambioDeReinicio(conocido[v.Nombre], v.ReiniciaEn) {
				w.Reiniciada = true
			}
			w.Fin = v.Usado
			// the last report's, as it gave it: a report without one leaves
			// none, never an older report's
			w.ReiniciaEn = v.ReiniciaEn.UTC()
			if v.ReiniciaEn.IsZero() {
				w.ReiniciaEn = time.Time{}
			} else {
				conocido[v.Nombre] = v.ReiniciaEn
			}
			if v.Plan != "" {
				w.Plan = v.Plan
			}
		}
	}
	if len(orden) == 0 {
		return nil
	}
	sort.SliceStable(orden, func(i, j int) bool { return providers.MenorVentana(orden[i], orden[j]) })
	out := make([]VentanaRun, 0, len(orden))
	for _, n := range orden {
		out = append(out, *por[n])
	}
	return out
}

// CambioDeReinicio says whether two reported reset times are two different
// windows: both known and more than UmbralReinicio apart.
func CambioDeReinicio(a, b time.Time) bool {
	if a.IsZero() || b.IsZero() {
		return false
	}
	d := a.Sub(b)
	if d < 0 {
		d = -d
	}
	return d > UmbralReinicio
}

// append records one event in the append-only jsonl log and then in memory,
// in that order and under the run's logMu: what the run shows is what it
// wrote, in the order it wrote it. An event the log could not take whole is
// not published, and neither is anything after it: the first failure cuts
// the run, whose close (settle) is the one event published without the log,
// to say why (finding 186b1a). It reports whether ev was published.
func (m *Manager) append(r *run, ev Event) bool {
	enc, merr := json.Marshal(ev)
	if merr == nil {
		ev = canonico(ev, enc)
	}
	r.logMu.Lock()
	defer r.logMu.Unlock()
	if r.log != nil {
		if r.logErr != nil {
			return false
		}
		if merr != nil {
			r.logErr = fmt.Errorf("un evento no se pudo serializar: %v", merr)
		} else {
			line := append(enc, '\n')
			n, err := r.log.Write(line)
			if err == nil && n != len(line) {
				err = io.ErrShortWrite
			}
			if err != nil {
				r.logErr = err
			}
		}
		if r.logErr != nil {
			// a half-written line is never followed by another one: the log
			// keeps what it had, and the provider stops here
			m.mu.Lock()
			cancel := r.cancel
			m.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			return false
		}
	}
	m.publicar(r, ev)
	return true
}

// publicar puts ev in the run's memory. The caller holds r.logMu, so the
// order in memory is the order of the log. A session id reported by the
// provider becomes the run's handle.
func (m *Manager) publicar(r *run, ev Event) {
	m.mu.Lock()
	r.events = append(r.events, ev)
	r.info.NumEvents = len(r.events)
	if ev.SessionID != "" {
		r.info.ProviderSessionID = ev.SessionID
	}
	if ev.Usage != nil {
		r.info.Usage = accumulate(r.info.Usage, ev.Usage)
		r.meta.Usage = r.info.Usage
	}
	m.mu.Unlock()
}

// canonico is the event exactly as its line enc reads back: JSON writes every
// byte of invalid UTF-8 as U+FFFD (the rune itself, or its escape with older
// encoders), so an event with such bytes is published as written, and the
// memory still equals the log after a restart (finding b7aba5). The test is
// on the line itself, not on a list of the event's fields, so a field added
// later is covered too (finding e3bd76). A line with a legitimate U+FFFD is
// decoded to the same event: harmless.
func canonico(ev Event, enc []byte) Event {
	if !bytes.Contains(enc, []byte("\uFFFD")) && !bytes.Contains(enc, []byte(`\ufffd`)) {
		return ev
	}
	var leido Event
	if json.Unmarshal(enc, &leido) != nil {
		return ev
	}
	return leido
}

// logBroken is the first failure writing the run's narration, or nil.
func (r *run) logBroken() error {
	r.logMu.Lock()
	defer r.logMu.Unlock()
	return r.logErr
}

// detalleLogRoto is the close of a run whose narration could not be written.
func detalleLogRoto(id string, err error) string {
	return fmt.Sprintf("la narracion del run no se pudo escribir en .hoom/runs/%s.jsonl (%v): el run se corto", id, err)
}

func displayDir(opts StartOptions, blind bool) string {
	if blind {
		return "un arbol ciego (sin implementacion en disco)"
	}
	if opts.Task == "" {
		return "el proyecto"
	}
	return "el worktree de la tarea " + opts.Task
}

// Alive reports whether a process with this pid exists: how another process
// tells a live run from one whose owner died.
func Alive(pid int) bool { return alive(pid) }

// MaxLinea caps one line of the provider's stdout or stderr. stream-json
// lines can be huge; one past this is read to its end and dropped, never
// held whole (finding e8e42c).
const MaxLinea = 4 << 20

// llegada reads r and keeps when its last bytes arrived (UnixNano): the
// reader of lineas, whose callbacks run in the same goroutine.
type llegada struct {
	r io.Reader
	t int64
}

func (l *llegada) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if n > 0 {
		l.t = time.Now().UnixNano()
	}
	return n, err
}

// lineas reads src line by line the way bufio.ScanLines does (the \n and a
// \r before it are dropped; a last line without \n counts) and hands each
// one to linea, holding at most about max bytes of a line: one longer is read
// to its end, never kept, and larga gets its size without the \n. It drains
// src until EOF or a read error, and either ends the reading: the only error
// a provider's pipe gives is being closed, at a cancel or a timeout, and the
// run's close already says that. A line too long is never a reason to stop.
func lineas(src io.Reader, max int, linea func(string), larga func(int)) {
	br := bufio.NewReaderSize(src, 64<<10)
	var buf []byte
	size, over := 0, false
	for {
		frag, err := br.ReadSlice('\n')
		size += len(frag)
		if !over {
			buf = append(buf, frag...)
			// a \r\n end is not content: the cap leaves room for both
			if len(buf) > max+2 {
				over, buf = true, nil
			}
		}
		if err == bufio.ErrBufferFull {
			continue // the same line goes on
		}
		if size > 0 {
			largo := size
			if err == nil {
				largo-- // the \n
			}
			content := bytes.TrimSuffix(bytes.TrimSuffix(buf, []byte{'\n'}), []byte{'\r'})
			if over || len(content) > max {
				larga(largo)
			} else {
				linea(string(content))
			}
		}
		buf, size, over = buf[:0], 0, false
		if err != nil {
			return
		}
	}
}
