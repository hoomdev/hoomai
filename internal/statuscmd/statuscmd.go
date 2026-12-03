// Package statuscmd composes the arbiter's window: one read-only snapshot of
// everything the harness can PROVE right now — check state, last verdict, the
// verify in progress (from live events), active runs with their role and what
// they cost, the ENVELOPES `hoom agent` is running (and the last one that
// closed), tasks and open findings. One brain, three skins: text, --json and
// --watch. It shows what it knows, labels what it cannot know, and never
// invents: a silent unfinished run or envelope is a "posible huerfano", and a
// run whose sidecar is missing says so instead of guessing its provider out
// of a sentence hoom itself wrote.
package statuscmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/checkcmd"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/live"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/ratchet"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/taskcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

const (
	cReset  = "\033[0m"
	cGreen  = "\033[32m"
	cRed    = "\033[31m"
	cYellow = "\033[33m"
	cGray   = "\033[90m"
	cBold   = "\033[1m"
)

// RunView is what the disk can prove about one hoom run: the sidecar
// IDENTIFIES it (provider, role, task, isolation, cost) and the jsonl proves
// what happened (how many events, when the last one was, whom it delegated
// to). Two different questions, two different sources — and no regex over a
// Spanish sentence hoom wrote itself.
type RunView struct {
	ID        string           `json:"id"`
	Provider  string           `json:"provider,omitempty"`  // del sidecar; vacio = no hay sidecar
	Role      string           `json:"role,omitempty"`      // el rol que el sobre le dio al run
	Delegated string           `json:"delegated,omitempty"` // ultimo subagente al que delego
	Task      string           `json:"task,omitempty"`
	Isolated  bool             `json:"isolated,omitempty"`
	Usage     *providers.Usage `json:"usage,omitempty"`
	Active    bool             `json:"active"`
	StartedAt time.Time        `json:"started_at"`
	LastEvent time.Time        `json:"last_event"`
	Events    int              `json:"events"`
}

// EnvelopeView is one `hoom agent` record plus the only thing status can add
// to it: whether it went silent. hoom labels, it never closes what it did not
// see close.
type EnvelopeView struct {
	envelope.Record
	PossibleOrphan bool `json:"possible_orphan,omitempty"`
}

// LastVerdict summarizes the newest verdict on disk.
type LastVerdict struct {
	ID        string          `json:"id"`
	Verdict   string          `json:"verdict"`
	Partial   bool            `json:"partial"`
	CreatedAt time.Time       `json:"created_at"`
	Summary   verdict.Summary `json:"summary"`
	// Riesgo and Tamano are that verdict's (riesgo-efectivo-y-tamano):
	// nil, and no key, when it does not carry them (a verdict older than
	// that spec; Tamano also outside a git repository). The text of `hoom
	// status` prints, under the verdict's line, its line `riesgo:`
	// (riesgo.Evaluacion.Linea) and its line `tamano:`
	// (riesgo.Tamano.Linea), each only when the verdict has it.
	Riesgo *riesgo.Evaluacion `json:"riesgo,omitempty"`
	Tamano *riesgo.Tamano     `json:"tamano,omitempty"`
}

// ultimoDe is v as `hoom status` shows it, with copies of its riesgo and
// its tamano (nil when it does not carry them).
func ultimoDe(v *verdict.Verdict) *LastVerdict {
	lv := &LastVerdict{ID: v.ID, Verdict: v.Verdict, Partial: v.IsPartial(), CreatedAt: v.CreatedAt, Summary: v.Summary}
	if v.Riesgo != nil {
		r := *v.Riesgo
		lv.Riesgo = &r
	}
	if v.Tamano != nil {
		t := *v.Tamano
		lv.Tamano = &t
	}
	return lv
}

// FindingsSummary counts open findings.
type FindingsSummary struct {
	Open     int    `json:"open"`
	OpenHigh int    `json:"open_high"`
	BlockOn  string `json:"block_on"` // umbral del gate findings_open; "" = apagado
	Blocking int    `json:"blocking"` // abiertos que llegan al umbral (alcance: todos)
}

// RatchetMetric is one baseline entry exactly as the file proves it: the
// frozen value plus its last recorded movement. status never measures.
type RatchetMetric struct {
	Name      string    `json:"name"`
	Value     *float64  `json:"value,omitempty"` // nil = declared but not frozen yet
	Direction string    `json:"direction"`
	Tolerance float64   `json:"tolerance,omitempty"`
	LastKind  string    `json:"last_kind,omitempty"` // frozen | tightened | loosened
	LastFrom  *float64  `json:"last_from,omitempty"`
	LastTo    float64   `json:"last_to,omitempty"`
	LastTS    time.Time `json:"last_ts,omitempty"`
	// History: every movement of this metric in the file, oldest first.
	History []ratchet.Change `json:"history"`
}

// RatchetView is the quality baseline as shown by status.
type RatchetView struct {
	Declared bool            `json:"declared"`
	Error    string          `json:"error,omitempty"` // unreadable baseline, labeled honestly
	Metrics  []RatchetMetric `json:"metrics"`
}

// Snapshot is the full status: one read, three renders.
type Snapshot struct {
	Root       string             `json:"root"`
	Now        time.Time          `json:"now"`
	Check      checkcmd.Result    `json:"check"`
	Last       *LastVerdict       `json:"last_verdict,omitempty"`
	Live       *live.State        `json:"live,omitempty"` // in-progress (or orphaned) verify
	LiveOrphan bool               `json:"live_orphan,omitempty"`
	Runs       []RunView          `json:"runs"`      // active runs only
	Envelopes  []EnvelopeView     `json:"envelopes"` // los que corren + el ultimo cerrado
	Tasks      []taskcmd.TaskInfo `json:"tasks"`
	Findings   FindingsSummary    `json:"findings"`
	Ratchet    RatchetView        `json:"ratchet"`
}

// Build composes the snapshot with the findings_open gate off.
func Build(root, base string) (*Snapshot, error) {
	return BuildFor(root, base, "")
}

// BuildFor composes the snapshot. blockOn is the project's findings_open
// threshold ("" = gate off). Strictly read-only: nothing under .hoom is
// created or modified by looking at it.
func BuildFor(root, base, blockOn string) (*Snapshot, error) {
	now := time.Now().UTC()
	s := &Snapshot{Root: root, Now: now, Runs: []RunView{}, Tasks: []taskcmd.TaskInfo{},
		Envelopes: []EnvelopeView{}}

	check, err := checkcmd.Run(root, base)
	if err != nil {
		return nil, err
	}
	s.Check = check

	all, err := verdict.LoadAll(root)
	if err != nil {
		return nil, err
	}
	if len(all) > 0 {
		v := all[len(all)-1]
		s.Last = ultimoDe(v)
	}

	st, err := live.Read(root)
	if err == nil && st != nil && !st.Done {
		s.Live = st
		s.LiveOrphan = st.PossibleOrphan(now)
	}

	s.Runs = activeRuns(root)
	s.Envelopes = envelopes(root, now)

	tasks, err := taskcmd.Snapshot(root, base)
	if err == nil {
		s.Tasks = tasks
	}

	// Same definition of "open" the findings_open gate applies (finding.List
	// is its single source). Status has no spec, so its scope is "all".
	s.Findings.BlockOn = blockOn
	items, _, err := finding.ListConUmbral(root, base, blockOn, true)
	if err == nil {
		s.Findings.Open = len(items)
		for _, it := range items {
			if it.Severity == "high" {
				s.Findings.OpenHigh++
			}
			// the one definition (finding.Bloquea); without block_on
			// nothing blocks, as the gate does not run
			if blockOn != "" && it.Bloquea {
				s.Findings.Blocking++
			}
		}
	}

	s.Ratchet = Ratchet(root)
	return s, nil
}

// Veredictos is the check and the verdicts as hoom tablero's [1] reads them.
type Veredictos struct {
	Check checkcmd.Result
	// Ultimo is the newest verdict (status's last_verdict); nil without one.
	Ultimo *LastVerdict
	// DelCheck is the verdict the check refers to (Check.VerdictID, the
	// newest complete one); nil without one.
	DelCheck *LastVerdict
	// Avisos are the verdicts that could not be read, as
	// verdict.LoadAllWithWarnings says them.
	Avisos []string
}

// CheckYVeredicto is the check and the verdicts the way hoom status reads
// them (checkcmd's rule, the newest verdict), read once and without
// writing anything: the verdicts that could not be read come back in
// Avisos instead of going to os.Stderr, which hoom tablero holds. hoom
// status itself (BuildFor) is not changed by it.
func CheckYVeredicto(root, base string) (Veredictos, error) {
	all, avisos, err := verdict.LoadAllWithWarnings(root)
	if err != nil {
		return Veredictos{}, err
	}
	check, err := checkcmd.RunCon(root, base, all)
	if err != nil {
		return Veredictos{}, err
	}
	out := Veredictos{Check: check, Avisos: avisos}
	if len(all) > 0 {
		out.Ultimo = ultimoDe(all[len(all)-1])
	}
	for _, v := range all {
		if v.ID == check.VerdictID && check.VerdictID != "" {
			out.DelCheck = ultimoDe(v)
		}
	}
	return out, nil
}

// Ratchet is the quality baseline as status shows it: the single source of
// `hoom status` (BuildFor) and the Studio's GET /api/ratchet (finding
// 58f3c9). It reads the baseline file — and ONLY reads it: measuring is
// verify --full's job. An unreadable file is labeled, never fatal.
func Ratchet(root string) RatchetView {
	view := RatchetView{Metrics: []RatchetMetric{}}
	f, err := ratchet.Load(root)
	if err != nil {
		view.Declared = true
		view.Error = err.Error()
		return view
	}
	if f == nil || len(f.Metrics) == 0 {
		return view
	}
	view.Declared = true
	names := make([]string, 0, len(f.Metrics))
	for n := range f.Metrics {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		m := f.Metrics[n]
		rm := RatchetMetric{Name: n, Value: m.Value, Direction: m.Direction, Tolerance: m.Tolerance,
			History: []ratchet.Change{}}
		for _, ch := range f.History {
			if ch.Metric == n {
				rm.History = append(rm.History, ch)
			}
		}
		// del mas viejo al mas nuevo: el archivo agrega al final, pero un
		// historial editado a mano no tiene por que venir ordenado
		sort.SliceStable(rm.History, func(i, j int) bool { return rm.History[i].TS.Before(rm.History[j].TS) })
		for i := len(f.History) - 1; i >= 0; i-- {
			if f.History[i].Metric == n {
				rm.LastKind = f.History[i].Kind
				rm.LastFrom = f.History[i].From
				rm.LastTo = f.History[i].To
				rm.LastTS = f.History[i].TS
				break
			}
		}
		view.Metrics = append(view.Metrics, rm)
	}
	return view
}

// activeRuns scans .hoom/runs/*.jsonl and keeps what the events prove: a run
// whose last event is not terminal is active. Its IDENTITY comes from the
// sidecar the run itself wrote — provider, role, task, isolation, cost — and
// a run without a sidecar (an older log) is listed all the same, with the
// provider unknown. Losing a datum beats inventing one.
func activeRuns(root string) []RunView {
	dir := filepath.Join(root, ".hoom", "runs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []RunView{}
	}
	metas := map[string]runcmd.Meta{}
	for _, m := range runcmd.Metas(root) {
		metas[m.ID] = m
	}
	out := []RunView{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		rv := RunView{ID: strings.TrimSuffix(e.Name(), ".jsonl")}
		meta, conMeta := metas[rv.ID]
		if conMeta && meta.Status != "" && meta.Status != runcmd.StatusRunning {
			// the sidecar closed the run: it is not active whatever its
			// narration says, and what hoom gc leaves (the meta without its
			// narration) lists the same (lo-cerrado-no-cuesta, CA-831)
			continue
		}
		if conMeta {
			rv.Provider, rv.Role, rv.Task = meta.Provider, meta.Role, meta.Task
			rv.Isolated, rv.Usage = meta.Isolated, meta.Usage
		}
		var last providers.Event
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var ev providers.Event
			if line == "" || json.Unmarshal([]byte(line), &ev) != nil {
				continue
			}
			rv.Events++
			if rv.Events == 1 {
				rv.StartedAt = ev.TS
			}
			if ev.Agent != "" {
				rv.Delegated = ev.Agent
			}
			last = ev
		}
		if rv.Events == 0 {
			continue
		}
		rv.LastEvent = last.TS
		rv.Active = last.Kind != "end" && last.Kind != "error"
		if rv.Active {
			out = append(out, rv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}

// envelopes reads the durable records of `hoom agent`: every one still open,
// plus the last one that closed — the same shape the verdict line has (what
// is happening, and what happened last). An open record without activity past
// the SAME threshold verify uses is labeled a possible orphan; it is never
// declared dead, because nobody watched it die.
func envelopes(root string, now time.Time) []EnvelopeView {
	out := []EnvelopeView{}
	cerrado := false
	for _, rec := range envelope.List(root) { // mas nuevo primero
		if !rec.Done() {
			out = append(out, EnvelopeView{Record: rec,
				PossibleOrphan: now.Sub(rec.UpdatedAt) > live.OrphanAfter})
			continue
		}
		if !cerrado {
			out = append(out, EnvelopeView{Record: rec})
			cerrado = true
		}
	}
	return out
}

// JSONBytes renders the snapshot for agents and the Studio: same data,
// machine skin.
func JSONBytes(s *Snapshot) ([]byte, error) {
	return json.MarshalIndent(s, "", "  ")
}

// paint wraps s in an ANSI color only when color is on.
func paint(color bool, code, s string) string {
	if !color {
		return s
	}
	return code + s + cReset
}

func ago(now, t time.Time) string {
	d := now.Sub(t).Round(time.Second)
	if d < 0 {
		d = 0
	}
	return d.String()
}

// Render prints the snapshot. With color=false the output carries zero ANSI
// escapes (CI logs, redirections).
func Render(w io.Writer, s *Snapshot, color bool) {
	fmt.Fprintf(w, "%s\n", paint(color, cBold, "hoomAI - status de "+filepath.Base(s.Root)))
	fmt.Fprintln(w, strings.Repeat("-", 72))

	// check
	if s.Check.OK {
		fmt.Fprintf(w, " check:     %s huella %s\n", paint(color, cGreen, "VERDE"), s.Check.FingerprintNow)
	} else {
		fmt.Fprintf(w, " check:     %s %s - %s\n", paint(color, cRed, "ROJO"), s.Check.Reason, s.Check.Action)
	}

	// ultimo veredicto
	if s.Last == nil {
		fmt.Fprintf(w, " veredicto: %s\n", paint(color, cGray, "ninguno todavia (ejecuta 'hoom verify')"))
	} else {
		badge := paint(color, cGreen, "VERDE")
		if s.Last.Verdict != "green" {
			badge = paint(color, cRed, "ROJO")
		}
		partial := ""
		if s.Last.Partial {
			partial = " " + paint(color, cYellow, "[PARCIAL]")
		}
		fmt.Fprintf(w, " veredicto: %s %s%s  pass:%d fail:%d err:%d aus:%d skip:%d\n",
			badge, s.Last.ID, partial, s.Last.Summary.Pass, s.Last.Summary.Fail,
			s.Last.Summary.Error, s.Last.Summary.Absent, s.Last.Summary.Skipped)
		if r := s.Last.Riesgo; r != nil {
			fmt.Fprintf(w, "   %s\n", r.Linea())
		}
		if t := s.Last.Tamano; t != nil {
			fmt.Fprintf(w, "   %s\n", t.Linea())
		}
	}

	// verify en curso
	if s.Live == nil {
		fmt.Fprintf(w, " verify:    %s\n", paint(color, cGray, "sin corrida en curso"))
	} else {
		done := 0
		for _, g := range s.Live.GateViews {
			if g.Status != "" {
				done++
			}
		}
		fmt.Fprintf(w, " verify:    corriendo (%d/%d gates)\n", done, s.Live.Gates)
		if s.LiveOrphan {
			fmt.Fprintf(w, "            %s\n", paint(color, cYellow,
				fmt.Sprintf("posible huerfano: sin actividad hace %s (arranco y no termino)", ago(s.Now, s.Live.LastEvent))))
		}
		for _, g := range s.Live.GateViews {
			scope := ""
			if g.Scope == "diff" {
				scope = " [diff]"
			}
			if g.Status == "" {
				fmt.Fprintf(w, "   %s %-14s %s\n", paint(color, cYellow, "..."), g.Name,
					paint(color, cYellow, "corriendo "+ago(s.Now, g.StartedAt))+scope)
			} else {
				badge := map[string]string{
					verdict.StatusPass:    paint(color, cGreen, "OK "),
					verdict.StatusFail:    paint(color, cRed, "FAI"),
					verdict.StatusError:   paint(color, cRed, "ERR"),
					verdict.StatusAbsent:  paint(color, cYellow, "AUS"),
					verdict.StatusSkipped: paint(color, cGray, "SKP"),
				}[g.Status]
				fmt.Fprintf(w, "   %s %-14s %dms%s\n", badge, g.Name, g.DurationMS, scope)
			}
		}
	}

	// runs activos: identidad del sidecar, actividad de los eventos
	if len(s.Runs) == 0 {
		fmt.Fprintf(w, " runs:      %s\n", paint(color, cGray, "sin runs activos"))
	} else {
		fmt.Fprintf(w, " runs:      %d activo(s)\n", len(s.Runs))
		for _, r := range s.Runs {
			provider := r.Provider
			if provider == "" {
				provider = paint(color, cGray, "provider ? (sin sidecar)")
			}
			parts := []string{r.ID, provider}
			if r.Role != "" {
				rol := "rol: " + r.Role
				if r.Isolated {
					rol += " (ciego)"
				}
				parts = append(parts, paint(color, cBold, rol))
			} else {
				parts = append(parts, paint(color, cGray, "sin rol"))
			}
			if r.Delegated != "" {
				parts = append(parts, "delego en "+r.Delegated)
			}
			if !r.Usage.Empty() {
				parts = append(parts, paint(color, cGray, r.Usage.Summary()))
			}
			parts = append(parts, "ultimo evento hace "+ago(s.Now, r.LastEvent))
			fmt.Fprintf(w, "   %s\n", strings.Join(parts, " · "))
		}
	}

	// sobres: lo que hoom agent esta haciendo, y como cerro el ultimo
	renderEnvelopes(w, s, color)

	// tareas
	if len(s.Tasks) == 0 {
		fmt.Fprintf(w, " tareas:    %s\n", paint(color, cGray, "ninguna activa"))
	} else {
		fmt.Fprintf(w, " tareas:    %d activa(s)\n", len(s.Tasks))
		for _, t := range s.Tasks {
			fmt.Fprintf(w, "   %-24s %s\n", t.Slug, t.State)
		}
	}

	// hallazgos
	gate := ""
	if s.Findings.BlockOn != "" {
		txt := fmt.Sprintf("gate %s: %d bloquean (block_on: %s)", finding.GateName, s.Findings.Blocking, s.Findings.BlockOn)
		if s.Findings.Blocking > 0 {
			gate = " · " + paint(color, cRed, txt)
		} else {
			gate = " · " + paint(color, cGray, txt)
		}
	}
	if s.Findings.Open == 0 {
		fmt.Fprintf(w, " hallazgos: %s%s\n", paint(color, cGray, "sin abiertos"), gate)
	} else {
		line := fmt.Sprintf("%d abierto(s)", s.Findings.Open)
		if s.Findings.OpenHigh > 0 {
			line += fmt.Sprintf(", %d high", s.Findings.OpenHigh)
		}
		fmt.Fprintf(w, " hallazgos: %s%s\n", paint(color, cYellow, line), gate)
	}

	// trinquete: solo lo que el archivo prueba; medir es de verify --full
	switch {
	case s.Ratchet.Error != "":
		fmt.Fprintf(w, " trinquete: %s\n", paint(color, cYellow, "linea base ilegible: "+s.Ratchet.Error))
	case !s.Ratchet.Declared:
		fmt.Fprintf(w, " trinquete: %s\n", paint(color, cGray, "sin linea base ('hoom ratchet init' para empezar a subir)"))
	default:
		fmt.Fprintf(w, " trinquete: %d metrica(s)\n", len(s.Ratchet.Metrics))
		for _, m := range s.Ratchet.Metrics {
			if m.Value == nil {
				fmt.Fprintf(w, "   %-14s %s (%s)\n", m.Name,
					paint(color, cYellow, "sin congelar (corre 'hoom verify --full')"), m.Direction)
				continue
			}
			last := ""
			if m.LastKind != "" {
				movement := fmt.Sprintf("%v", m.LastTo)
				if m.LastFrom != nil {
					movement = fmt.Sprintf("%v -> %v", *m.LastFrom, m.LastTo)
				}
				last = paint(color, cGray, fmt.Sprintf("  ultimo: %s %s (%s)",
					m.LastKind, movement, m.LastTS.Format("2006-01-02")))
			}
			fmt.Fprintf(w, "   %-14s base %v (%s)%s\n", m.Name, *m.Value, m.Direction, last)
		}
	}
	fmt.Fprintln(w, strings.Repeat("-", 72))
}

// renderEnvelopes prints the envelope section: what `hoom agent` is doing
// right now and how the last one closed. Same data as --json, human skin.
func renderEnvelopes(w io.Writer, s *Snapshot, color bool) {
	if len(s.Envelopes) == 0 {
		fmt.Fprintf(w, " sobres:    %s\n", paint(color, cGray, "ninguno todavia (ejecuta 'hoom agent --role <rol>')"))
		return
	}
	corriendo := 0
	for _, e := range s.Envelopes {
		if !e.Done() {
			corriendo++
		}
	}
	if corriendo == 0 {
		fmt.Fprintf(w, " sobres:    %s\n", paint(color, cGray, "ninguno en curso"))
	} else {
		fmt.Fprintf(w, " sobres:    %d en curso\n", corriendo)
	}
	for _, e := range s.Envelopes {
		rol := paint(color, cBold, "rol "+e.Role)
		if e.Isolated {
			rol += " (ciego)"
		}
		if !e.Done() {
			fmt.Fprintf(w, "   %s %s (%s) paso %d/%d %s · hace %s\n", e.ID, rol, e.Provider,
				e.Step, e.Steps, e.Stage, ago(s.Now, e.UpdatedAt))
			if e.PossibleOrphan {
				fmt.Fprintf(w, "            %s\n", paint(color, cYellow,
					fmt.Sprintf("posible huerfano: sin actividad hace %s (arranco y no termino)", ago(s.Now, e.UpdatedAt))))
			}
			continue
		}
		var badge string
		switch e.Status {
		case envelope.StatusDeliverable:
			badge = paint(color, cGreen, "ENTREGABLE")
		case envelope.StatusNoDelivery:
			// nothing to certify is not a red verdict: the note says why
			badge = paint(color, cYellow, "SIN ENTREGA")
		default:
			badge = paint(color, cRed, "NO ENTREGABLE") + " (" + e.Stage + ")"
		}
		line := fmt.Sprintf("   ultimo: %s %s (%s) %s · hace %s", e.ID, rol, e.Provider, badge, ago(s.Now, e.EndedAt))
		if e.Note != "" {
			line += " - " + e.Note
		}
		fmt.Fprintln(w, line)
		if !e.Usage.Empty() {
			fmt.Fprintf(w, "            %s\n", paint(color, cGray, e.Usage.Summary()))
		}
	}
}

// Options mirror the status verb's flags plus the terminal reality.
type Options struct {
	JSON     bool
	Watch    bool
	TTY      bool
	Interval time.Duration // watch refresh (0 = 1s)
	BlockOn  string        // umbral del gate findings_open del manifiesto ("" = apagado)
}

// Run executes the verb: one-shot text, --json, or --watch (TTY refresh).
// Without a TTY, --watch prints the snapshot ONCE with zero ANSI and exits 0.
func Run(root, base string, out io.Writer, opt Options) error {
	if opt.Interval == 0 {
		opt.Interval = time.Second
	}
	s, err := BuildFor(root, base, opt.BlockOn)
	if err != nil {
		return err
	}
	if opt.JSON {
		raw, err := JSONBytes(s)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, string(raw))
		return nil
	}
	if opt.Watch && !opt.TTY {
		Render(out, s, false)
		fmt.Fprintln(out, "hoom: --watch necesita una terminal (TTY); snapshot unico emitido")
		return nil
	}
	if !opt.Watch {
		Render(out, s, opt.TTY)
		return nil
	}
	for {
		fmt.Fprint(out, "\033[H\033[2J")
		Render(out, s, true)
		fmt.Fprintf(out, " %s\n", cGray+"refresco cada "+opt.Interval.String()+" · ctrl+c para salir"+cReset)
		time.Sleep(opt.Interval)
		if s, err = BuildFor(root, base, opt.BlockOn); err != nil {
			return err
		}
	}
}
