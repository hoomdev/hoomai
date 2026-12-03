package finding

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// GateName is the synthetic gate that lets open findings block verify.
const GateName = "findings_open"

// severityRank orders the three severities; a threshold blocks its own rank
// and every rank above it.
var severityRank = map[string]int{"low": 0, "medium": 1, "high": 2}

// Blocks reports whether an open finding of this severity blocks under the
// blockOn threshold (low | medium | high: that severity or worse). An unknown
// severity or an empty threshold blocks nothing: the gate itself fails closed
// on unknown severities before it ever asks.
func Blocks(severity, blockOn string) bool {
	sev, okS := severityRank[strings.ToLower(strings.TrimSpace(severity))]
	min, okB := severityRank[strings.ToLower(strings.TrimSpace(blockOn))]
	return okS && okB && sev >= min
}

// TaskOfSpec is the task a spec binds a verify to: its file name without .md
// (.hoom/specs/<slug>.md -> <slug>), the same slug `hoom task start` takes.
func TaskOfSpec(specPath string) string {
	return strings.TrimSuffix(filepath.Base(filepath.ToSlash(specPath)), ".md")
}

// descMax bounds each finding's description in the gate's output tail.
const descMax = 160

// Gate evaluates the open findings of the tree at root against blockOn.
// specPath "" counts every finding (scope full); otherwise it counts the
// findings of TaskOfSpec(specPath) plus the ones without a task (scope spec):
// a finding without a task may be anyone's, so only one that provably
// belongs to ANOTHER task stays out.
//
// It fails closed: a finding file it cannot read, or an in-scope open finding
// with a severity hoom does not know, is an ERROR — the gate cannot tell
// whether it blocks, so it does not assume it does not. base is taken for
// parity with List; counting states needs no tree fingerprint.
//
// Whether an in-scope open finding blocks is Bloquea under
// ContextoDe(root, root, blockOn): its severity, its raise, its file and the
// riesgo and complete reviews of its task. Gate is GateDelVerify with a
// DelVerify without task, and the classifier of root's hoom.yaml
// (profiles.Clasificador; its defaults without one). The gate fails exactly for the
// findings Bloquea says block, and its detail (OutputTail) names the motivo
// of each one that blocks by a raise, by a risk path or by riesgo alto; one
// that blocks by its severity reads as before. A raise that raises nothing
// is a warning in OutputTail, never an ERROR.
func Gate(root, base, blockOn, specPath string) verdict.GateResult {
	cl, err := ClasificadorDelProyecto(root)
	if err != nil {
		res := verdict.GateResult{Name: GateName, Required: true, Scope: "full", Status: verdict.StatusError, Notes: err.Error()}
		if specPath != "" {
			res.Scope = "spec"
		}
		return res
	}
	return GateDelVerify(root, base, blockOn, specPath, DelVerify{Clasificador: cl})
}

// gate is the body of Gate and GateDelVerify.
func gate(root, blockOn, specPath string, d DelVerify) (res verdict.GateResult) {
	start := time.Now()
	res = verdict.GateResult{Name: GateName, Required: true, Scope: "full"}
	task := ""
	if specPath != "" {
		res.Scope = "spec"
		task = TaskOfSpec(specPath)
	}
	defer func() { res.DurationMS = time.Since(start).Milliseconds() }()

	sc, err := scan(root)
	if err != nil {
		res.Status = verdict.StatusError
		res.Notes = err.Error()
		return res
	}

	ctx := contextoDesde(sc, root, root, blockOn, d.Clasificador)
	if d.Tarea != "" && d.Efectivo != "" {
		ctx.Riesgos[d.Tarea] = d.Efectivo
	}
	var blocking []Item
	motivos := map[string]string{} // los de los casos 2, 3 y 4 de Bloquea
	quiet := map[string]int{}      // abiertos que no bloquean, por severidad
	others := 0
	broken := append(append([]string{}, sc.broken...), sc.archivo...)
	for _, it := range sc.items {
		if it.Status != StatusOpen {
			continue
		}
		if task != "" && it.Task != "" && it.Task != task {
			others++
			continue
		}
		if motivo, ok := ctx.riesgoIlegible(it.Task); ok {
			broken = append(broken, it.ID+".json: "+motivo)
			continue
		}
		sev := strings.ToLower(strings.TrimSpace(it.Severity))
		if _, ok := severityRank[sev]; !ok {
			broken = append(broken, fmt.Sprintf("%s.json: severidad desconocida %q (low|medium|high)", it.ID, it.Severity))
			continue
		}
		if b, motivo := Bloquea(it.Finding, ctx); b {
			blocking = append(blocking, it)
			if !strings.HasPrefix(motivo, "severidad ") {
				motivos[it.ID] = motivo
			}
		} else {
			quiet[sev]++
		}
	}

	if len(broken) > 0 {
		res.Status = verdict.StatusError
		res.Notes = fmt.Sprintf("hallazgos que no se pueden evaluar (no se sabe si bloquean): %s. Accion: reparalos a mano; son evidencia versionada y el cambio queda en el diff de Git",
			strings.Join(broken, "; "))
		res.OutputTail = strings.Join(sc.warnings, "\n")
		return res
	}

	alcance := "todos los hallazgos"
	if task != "" {
		alcance = "tarea " + task + " + sin tarea"
		if others > 0 {
			alcance += fmt.Sprintf(" (%d de otras tareas no cuentan)", others)
		}
	}
	var notes string
	if len(blocking) == 0 {
		res.Status = verdict.StatusPass
		notes = fmt.Sprintf("0 abiertos que bloquean (block_on: %s)", blockOn)
	} else {
		res.Status = verdict.StatusFail
		ids := make([]string, 0, len(blocking))
		for _, it := range blocking {
			ids = append(ids, it.ID+" ["+lensOf(it)+"]")
		}
		notes = fmt.Sprintf("%d abiertos que bloquean (block_on: %s): %s", len(blocking), blockOn, strings.Join(ids, ", "))
	}
	notes += " · alcance: " + alcance
	var silent []string
	for _, sev := range []string{"high", "medium", "low"} {
		if quiet[sev] > 0 {
			silent = append(silent, fmt.Sprintf("%d %s", quiet[sev], sev))
		}
	}
	if len(silent) > 0 {
		notes += " · no bloquean: " + strings.Join(silent, ", ")
	}
	res.Notes = notes

	var tail []string
	if len(blocking) > 0 {
		for _, it := range blocking {
			where := ""
			if it.File != "" {
				where = " " + it.File
			}
			por := ""
			if m := motivos[it.ID]; m != "" {
				por = " (bloquea: " + m + ")"
			}
			tail = append(tail, fmt.Sprintf("%s %s [%s]%s%s: %s", it.ID, it.Severity, lensOf(it), where, por, recortar(it.Description)))
		}
		tail = append(tail, "Accion: corrige y cierra cada uno con evidencia, o refutalo con la evidencia que lo tumba:")
		for _, it := range blocking {
			tail = append(tail, fmt.Sprintf("  hoom finding resolve %s --as corregido|refutado --evidence \"...\"", it.ID))
		}
		tail = append(tail, "despues vuelve a correr 'hoom verify'")
	}
	tail = append(tail, sc.warnings...)
	res.OutputTail = strings.Join(tail, "\n")
	return res
}

func lensOf(it Item) string {
	if strings.TrimSpace(it.Lens) == "" {
		return "sin lente"
	}
	return it.Lens
}

func recortar(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > descMax {
		return string(r[:descMax]) + "..."
	}
	return s
}

// DelVerify is what a `hoom verify` measured that its findings_open gate
// judges with (spec riesgo-efectivo-y-tamano, «finding.Bloquea»).
type DelVerify struct {
	// Clasificador is the one of the hoom.yaml verify verifies with (its
	// tree's, as the gates read it): its Rutas.DeRiesgo is the Contexto's
	// Rutas (case 3 of Bloquea), and the whole classifier measures the
	// verdicts older than the spec of the other tasks (RiesgoDeTarjeta).
	Clasificador riesgo.Clasificador
	// Tarea is the verify's task ("" = none), and Efectivo the effective
	// riesgo that verify computed for it (its verdict's riesgo.efectivo):
	// for that task it is the one in Contexto.Riesgos, instead of its
	// card's. Every other task has its card's (RiesgoDeTarjeta).
	Tarea    string
	Efectivo string
}

// GateDelVerify is Gate with what the verify measured: the same rules,
// scope, errors and output, judged with ContextoDe(root, root, blockOn) but
// with d.Clasificador's rutas and, for d.Tarea, d.Efectivo as its riesgo. So
// a medium of a complete review blocks when the riesgo this verify computed
// for its task is alto, also with the card's declared normal. `hoom verify`
// runs it as its findings_open gate.
func GateDelVerify(root, base, blockOn, specPath string, d DelVerify) verdict.GateResult {
	return gate(root, blockOn, specPath, d)
}
