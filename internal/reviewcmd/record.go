package reviewcmd

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/encierro"
	"github.com/hoomdev/hoomai/internal/hoomfs"
)

// RecordsDir is where the review records live, under .hoom/.
const RecordsDir = "reviews"

// Record is the trace a review leaves: "I reviewed this", never "this is
// fine" — that is verify's job. Append-only, versioned in Git like findings,
// outside the change candidate. It is what lets a CLEAN review exist on disk:
// a review that found nothing used to leave no trace at all.
type Record struct {
	ID          string    `json:"id"`
	CreatedAt   time.Time `json:"created_at"`
	Task        string    `json:"task"`
	Spec        string    `json:"spec"`
	Fingerprint string    `json:"fingerprint"` // change fingerprint of the reviewed tree
	VerdictID   string    `json:"verdict_id"`  // latest complete verdict when the review started
	Verdict     string    `json:"verdict"`     // its color
	Lenses      []string  `json:"lenses"`
	Provider    string    `json:"provider"` // the reviewer's
	Writer      string    `json:"writer"`   // provider of the last run that wrote
	Cross       string    `json:"cross"`    // cruzada | no-cruzada | cruzada-declarada | desconocida
	// WritersDeclared: the providers of the item's sessions (see Result).
	WritersDeclared []string `json:"writers_declared"`
	Findings        []string `json:"findings"` // ids hoom saw appear
	// Notes: what hoom saw go wrong with the evidence, e.g. findings that
	// do not carry the review's task.
	Notes []string `json:"notes,omitempty"`
	// Model and Effort as requested ("" = not chosen: the provider's default).
	// A Model that was a level (proporcion-por-riesgo) is the provider's
	// model for it, and Nivel the level ("" = it was a name).
	Model          string `json:"model"`
	Nivel          string `json:"nivel,omitempty"`
	Effort         string `json:"effort"`
	Isolated       bool   `json:"isolated"`
	EvidenceBytes  int    `json:"evidence_bytes"`
	EvidenceSHA256 string `json:"evidence_sha256"`
	// Usage: one entry per pass the provider reported usage for. The board
	// never adds it up: the runs already carry their spend (CA-334).
	Usage []LensUsage `json:"usage"`
	// Runs names the run of each lens (spec costo-por-spec): what lets
	// `hoom costo` tell one round of review from another. Records older than
	// that spec do not have it.
	Runs []LensRun `json:"runs,omitempty"`
	// Desde and Hasta are the full shas the evidence went from and to: the
	// anchor that lets the board tell whether the code changed after the
	// review. Records older than review-por-diferencia do not have them.
	Desde     string `json:"desde"`
	Hasta     string `json:"hasta"`
	Cobertura string `json:"cobertura"` // completa | delta | parcial
	// DesdeReview names the record this delta continues.
	DesdeReview string `json:"desde_review,omitempty"`
	// Base is the name the base was resolved from (--base or the project's
	// base_branch), never the candidate's.
	Base string `json:"base"`
	// BaseIntegrada is the full sha of the base the branch integrated after
	// desde, when the range left out what it brought (a synthetic merge of
	// desde with it: spec evidencia-de-la-review).
	BaseIntegrada string `json:"base_integrada,omitempty"`
	// Riesgo is the effective riesgo the lenses were chosen with
	// (riesgo.Clasificador.Evaluar over the task's card and the whole
	// change, with the merge-base's rutas), and RiesgoDeclarado the item's,
	// only when it differs from Riesgo (a card that a risk path, its tipo or
	// a producto file outside de_bajo_riesgo raised). Records older than
	// ciclo-de-review-acotado have neither: they count with their lenses
	// like any other.
	Riesgo          string `json:"riesgo"`
	RiesgoDeclarado string `json:"riesgo_declarado,omitempty"`
	// RiesgoMotivo is the motivo of Riesgo (riesgo-efectivo-y-tamano):
	// riesgo.Evaluacion.Motivo of the rule that gave it, never empty in a
	// record of that spec or later. LentesMotivo is why the review ran
	// Lenses: the motivo of ReglaDeLentes with its range suffixes, the same
	// text the line `lentes` prints. Records older than that spec have
	// neither.
	RiesgoMotivo string `json:"riesgo_motivo,omitempty"`
	LentesMotivo string `json:"lentes_motivo,omitempty"`
	// Encierro is the level of the encierro the passes had
	// (contencion-del-writer, encierro.Info): only in a project whose
	// hoom.yaml has the section `encierro`; without it the record has no
	// key.
	Encierro *encierro.Info `json:"encierro,omitempty"`
	// Independencia records the honest independence level of the review:
	// cruzada | cruzada-declarada | mismo-provider-otro-modelo |
	// mismo-provider-mismo-modelo | desconocida.
	Independencia string `json:"independencia,omitempty"`
	// WriterModel and WriterSessionID record the writer's model and provider
	// session id from its last run meta, making isolated-session review
	// auditable on disk.
	WriterModel             string `json:"writer_model,omitempty"`
	WriterSessionID         string `json:"writer_session_id,omitempty"`
	SesionAisladaVerificada *bool  `json:"sesion_aislada_verificada,omitempty"`
}

// LensRun pairs a lens with the run that applied it.
type LensRun struct {
	Lens string `json:"lens"`
	Run  string `json:"run"`
}

// LensUsage is what one lens cost, as its provider reported it.
type LensUsage struct {
	Lens         string `json:"lens"`
	InputTokens  int    `json:"input_tokens"`
	CachedTokens int    `json:"cached_input_tokens"`
	OutputTokens int    `json:"output_tokens"`
	Turns        int    `json:"turns"`
}

func recordsDir(dir string) string { return filepath.Join(dir, ".hoom", RecordsDir) }

// maxRecord caps one review record. It is evidence, read whole, so the cap
// only stops a file no hoom would write from filling the memory; one past it
// is unreadable and comes back as a warning.
const maxRecord = 256 << 20

// WriteRecord persists r under dir/.hoom/reviews/<id>.json, whole or not at
// all, stamping ID and CreatedAt when empty. It never overwrites an existing
// record.
func WriteRecord(dir string, r Record) (Record, error) {
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
	}
	if r.ID == "" {
		raw := make([]byte, 3)
		rand.Read(raw)
		r.ID = r.CreatedAt.UTC().Format("20060102T150405") + "_" + hex.EncodeToString(raw)
	}
	if !validRecordID(r.ID) {
		return Record{}, fmt.Errorf("id de registro invalido %q", r.ID)
	}
	if r.Lenses == nil {
		r.Lenses = []string{}
	}
	if r.Findings == nil {
		r.Findings = []string{}
	}
	if r.Usage == nil {
		r.Usage = []LensUsage{}
	}
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return Record{}, err
	}
	if err := os.MkdirAll(recordsDir(dir), 0o755); err != nil {
		return Record{}, err
	}
	// append-only and whole: a record is never rewritten, and an error
	// leaves no file under its name, so Run's no-entregable is never
	// contradicted by a record the board reads (finding c6ddec)
	if err := hoomfs.PublicarNuevo(filepath.Join(recordsDir(dir), r.ID+".json"), append(raw, '\n'), 0o644, hoomfs.LockPath(dir, "reviews")); err != nil {
		return Record{}, err
	}
	return r, nil
}

// Records reads every review record of dir, oldest first, plus one warning
// per unreadable file (never fatal). The file name is the address: a record
// whose id does not match its name, or is not a plain id, is not trusted —
// ids reach the reviewer's pedido and the board's reasons.
func Records(dir string) ([]Record, []string) {
	out, warnings, _ := RecordsErr(dir)
	return out, warnings
}

// RecordsErr is Records for whoever must not take "unreadable" for "none"
// (the doctor, finding d0d331): a records directory that exists and cannot
// be listed is an error; one that does not exist yet is no records.
func RecordsErr(dir string) ([]Record, []string, error) {
	out, warnings := []Record{}, []string{}
	// down by descriptors and as regular files: a record that is a FIFO or
	// a symlink to another project is not read (finding 53c2af)
	// the loose files and the records of the task files, as one directory
	// (lo-archivado-se-lee)
	lec, err := archivo.Recorrer(dir, RecordsDir,
		func(n string) bool { return strings.HasSuffix(n, ".json") }, maxRecord,
		func(e archivo.Entrada) {
			if e.Err != nil {
				warnings = append(warnings, fmt.Sprintf("registro de review ilegible %s: %v", e.Nombre, e.Err))
				return
			}
			var r Record
			if err := json.Unmarshal(e.Contenido, &r); err != nil || r.ID != strings.TrimSuffix(e.Nombre, ".json") || !validRecordID(r.ID) {
				warnings = append(warnings, fmt.Sprintf("registro de review ilegible %s", e.Nombre))
				return
			}
			out = append(out, r)
		})
	warnings = append(warnings, lec.Avisos...)
	if err != nil {
		return out, warnings, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, warnings, nil
}

// Rondas is the number of rounds of findings of the task tarea
// (ciclo-lo-decide-hoom, «Que es una ronda»): how many of records (the
// review records of .hoom/reviews/, as Records reads them, in any order)
// have Task tarea, Cobertura CoberturaDelta and a CreatedAt after the
// CreatedAt of the task's newest record with Cobertura CoberturaCompleta.
// Without a completa record of the task it is 0, and a new complete review
// takes it back to 0. Records of other tasks, parcial ones and those
// without cobertura never count. A delta with no corrections (after
// integrating the base, say) is a round: the definition is by records.
//
// It lives here, next to the records it counts, because every path that
// counts rounds already imports reviewcmd: the pilot (boardcmd.Piloto, over
// Estado.Reviews), the board (boardcmd.Derive, over Evidence.Reviews, which
// `hoom siguiente` and `hoom pedir` read through boardcmd.CardFor). They all
// count with this one function.
func Rondas(records []Record, tarea string) int {
	var completa time.Time
	hay := false
	for _, r := range records {
		if r.Task == tarea && r.Cobertura == CoberturaCompleta && (!hay || r.CreatedAt.After(completa)) {
			completa, hay = r.CreatedAt, true
		}
	}
	if !hay {
		return 0
	}
	n := 0
	for _, r := range records {
		if r.Task == tarea && r.Cobertura == CoberturaDelta && r.CreatedAt.After(completa) {
			n++
		}
	}
	return n
}

// validRecordID is the shape WriteRecord gives an id: 20060102T150405_
// plus 6 lowercase letters or digits. Anything else — a newline, a space,
// text glued to a real-looking id — would carry text into the pedido outside
// the evidence, so a record with another id is not trusted.
func validRecordID(id string) bool {
	if len(id) != len("20060102T150405_")+6 || id[8] != 'T' || id[15] != '_' {
		return false
	}
	for i, c := range id {
		switch {
		case i == 8 || i == 15:
		case i < 15:
			if c < '0' || c > '9' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z') {
				return false
			}
		}
	}
	return true
}
