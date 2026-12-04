// Package finding turns review findings into ARTIFACTS: append-only
// records under .hoom/findings/, bound to the tree fingerprint at the
// moment of discovery, with an explicit lifecycle (abierto -> corregido |
// refutado). Two files per lifecycle, both immutable: the finding itself
// and, if closed, one terminal resolution carrying mandatory evidence —
// nobody closes a finding without saying why, and nobody edits history.
// Findings travel in Git like approvals and they are narration (qualified
// and auditable): recording one never changes the candidate fingerprint, and
// check never reads them. A project may opt in (hoom.yaml findings.block_on)
// to let verify COUNT them through the synthetic gate findings_open — it
// counts states, it never judges the evidence of a resolution.
package finding

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/gitx"
)

// Severities and terminal states.
var (
	validSeverities = map[string]bool{"low": true, "medium": true, "high": true}
	validStates     = map[string]bool{"corregido": true, "refutado": true}
)

// Derived status values.
const (
	StatusOpen      = "abierto"
	StatusCorrected = "corregido"
	StatusRefuted   = "refutado"
)

// Finding is the immutable record of one review finding.
type Finding struct {
	ID          string    `json:"id"`
	CreatedAt   time.Time `json:"created_at"`
	Severity    string    `json:"severity"` // low | medium | high
	Lens        string    `json:"lens"`
	File        string    `json:"file,omitempty"`
	Description string    `json:"description"`
	Author      string    `json:"author"`
	Fingerprint string    `json:"fingerprint,omitempty"` // huella del arbol al encontrarlo
	// Task: the task the finding belongs to. The cockpit uses it to put a
	// finding on its card, and `verify --spec` uses it to scope the
	// findings_open gate to the spec's task; check never reads it.
	Task string `json:"task,omitempty"`
}

// Draft is what a new finding says before hoom stamps it (id, time,
// fingerprint).
type Draft struct {
	Severity, Lens, File, Description, Author string
	Task                                      string // slug de la tarea; "" = sin tarea
	// Huella is the tree fingerprint already computed by whoever registers
	// several findings at once (the scope gate), so a git that does not
	// answer costs one bound and not one per finding (finding f472ee); nil
	// = Register computes it.
	Huella *string
}

// taskRe is the slug shape `hoom task start` accepts. A finding validates the
// SHAPE only: from inside a task's worktree the task registry lives in
// another directory, and a finding outlives the worktree `hoom task done`
// removes.
var taskRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Resolution is the single terminal transition of a finding.
type Resolution struct {
	FindingID  string    `json:"finding_id"`
	As         string    `json:"as"` // corregido | refutado
	Evidence   string    `json:"evidence"`
	Author     string    `json:"author"`
	ResolvedAt time.Time `json:"resolved_at"`
	// Role and Run: the role and the run that wrote the resolution, when it
	// was written inside a role's run; empty outside one.
	Role string `json:"role,omitempty"`
	Run  string `json:"run,omitempty"`
}

// Item is the derived view: finding + state, for list/API.
type Item struct {
	Finding
	Status      string      `json:"status"` // abierto | corregido | refutado
	Resolution  *Resolution `json:"resolution,omitempty"`
	CodeChanged bool        `json:"code_changed"` // la huella ya no coincide con el arbol
	// Bloquea and Motivo are Bloquea's answer for an open finding of a
	// judged listing (Juzgar, ListConUmbral, JSONBytesConUmbral, JSONBytes);
	// false and "" for a closed one, and in a listing nobody judged (List,
	// ListConIlegibles).
	Bloquea bool   `json:"bloquea"`
	Motivo  string `json:"motivo"`
}

func dir(root string) string { return filepath.Join(root, ".hoom", "findings") }

// maxArchivo caps one finding or resolution file. It is evidence, read
// whole (CA-440 reads one of more than 16 MiB), so the cap only stops a
// file no hoom would write from filling the memory; one past it is
// unreadable, and an unreadable finding keeps findings_open red.
const maxArchivo = 256 << 20

func findingPath(root, id string) string { return filepath.Join(dir(root), id+".json") }
func resPath(root, id string) string     { return filepath.Join(dir(root), id+".res.json") }
func raisePath(root, id string) string   { return filepath.Join(dir(root), id+".raise.json") }

// The id newID gives a finding: its UTC second written in idFecha, "_", and
// idHex random hex digits. EsNombre checks a name against the same two, so
// the name hoom writes and the name the scope gate accepts have one
// definition.
const (
	idFecha = "20060102T150405"
	idHex   = 6
)

// EsNombre says whether name is the file name hoom gives a finding (its id
// plus ".json") or its resolution (plus ".res.json"): the one definition the
// scope gate uses to tell them from anything else.
func EsNombre(name string) bool {
	id, ok := strings.CutSuffix(name, ".json")
	if !ok {
		return false
	}
	fecha, azar, ok := strings.Cut(strings.TrimSuffix(id, ".res"), "_")
	t, err := time.Parse(idFecha, fecha)
	// Format gives the same text back only for a second written as newID
	// writes it
	return ok && err == nil && t.Format(idFecha) == fecha &&
		len(azar) == idHex && strings.Trim(azar, "0123456789abcdef") == ""
}

func newID() string {
	raw := make([]byte, idHex/2)
	rand.Read(raw)
	return time.Now().UTC().Format(idFecha) + "_" + hex.EncodeToString(raw)
}

// Add records a new immutable finding bound to the current tree fingerprint,
// with no task.
func Add(root, base, severity, lens, file, description, author string) (Finding, error) {
	return Register(root, base, Draft{Severity: severity, Lens: lens, File: file,
		Description: description, Author: author})
}

// Register records a new immutable finding bound to the current tree
// fingerprint and, when the draft names one, to its task. An invalid task is
// an error and writes nothing.
func Register(root, base string, d Draft) (Finding, error) {
	severity, lens, file, description, author := d.Severity, d.Lens, d.File, d.Description, d.Author
	task := strings.TrimSpace(d.Task)
	if task != "" && !taskRe.MatchString(task) {
		return Finding{}, fmt.Errorf("tarea invalida %q: usa el slug de la tarea (minusculas, numeros y guiones)", d.Task)
	}
	severity = strings.ToLower(strings.TrimSpace(severity))
	if !validSeverities[severity] {
		return Finding{}, fmt.Errorf("severidad invalida %q (low|medium|high)", severity)
	}
	if strings.TrimSpace(description) == "" {
		return Finding{}, fmt.Errorf("la descripcion del hallazgo no puede ser vacia")
	}
	if strings.TrimSpace(author) == "" {
		author = gitx.Identity(root)
	}
	// the tree's fingerprint dates the finding; it is not what the finding
	// says. A git that does not answer leaves it without one instead of
	// hanging whoever registers it — the scope gate, among others (finding
	// 5c5342)
	var huella string
	if d.Huella != nil {
		huella = *d.Huella
	} else {
		huella, _ = gitx.HuellaConTope(root, gitx.TopeListado)
	}
	f := Finding{
		ID:          newID(),
		CreatedAt:   time.Now().UTC(),
		Severity:    severity,
		Lens:        strings.TrimSpace(lens),
		File:        strings.TrimSpace(file),
		Description: strings.TrimSpace(description),
		Author:      author,
		Fingerprint: huella,
		Task:        task,
	}
	if err := os.MkdirAll(dir(root), 0o755); err != nil {
		return Finding{}, err
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return Finding{}, err
	}
	if err := os.WriteFile(findingPath(root, f.ID), raw, 0o644); err != nil {
		return Finding{}, err
	}
	return f, nil
}

// Resolve writes the single terminal transition. Mandatory evidence: the
// binary refuses to close a finding without it. A resolved finding admits
// no second transition — reopening is a NEW finding citing the old one.
func Resolve(root, id, as, evidence, author string) (Resolution, error) {
	return ResolveEnCorrida(root, id, as, evidence, author, Corrida{})
}

// ResolveEnCorrida is Resolve for a process that runs inside a role's run
// (c.Role != ""; the CLI reads it from the run's environment): only the
// refutador closes, only as refutado, and hoom signs it — a role never
// closes a finding in someone else's name. An empty Corrida is Resolve.
func ResolveEnCorrida(root, id, as, evidence, author string, c Corrida) (Resolution, error) {
	as = strings.ToLower(strings.TrimSpace(as))
	if !validStates[as] {
		return Resolution{}, fmt.Errorf("estado invalido %q (corregido|refutado)", as)
	}
	if strings.TrimSpace(evidence) == "" {
		return Resolution{}, fmt.Errorf("falta --evidence: nadie cierra un hallazgo sin decir por que")
	}
	// Inside a role's run only the refutador closes, only as refutado, and
	// hoom signs it: a role never closes a finding in someone else's name.
	var role, run string
	if c.Role = strings.TrimSpace(c.Role); c.Role != "" {
		if c.Role != RolQueRefuta {
			return Resolution{}, NoCierra(fmt.Sprintf("un %s no cierra hallazgos: los cierra el refutador (refutado) o una persona", c.Role))
		}
		if as != "refutado" {
			return Resolution{}, NoCierra("el refutador solo refuta: corregido lo cierra el Orquestador o una persona, con el gate verde")
		}
		sello := fmt.Sprintf("%s@%s (run %s)", c.Role, strings.TrimSpace(c.Provider), strings.TrimSpace(c.Run))
		if a := strings.TrimSpace(author); a != "" && a != sello {
			return Resolution{}, NoCierra(fmt.Sprintf("dentro de un run el autor lo pone hoom (%s)", sello))
		}
		author, role, run = sello, c.Role, strings.TrimSpace(c.Run)
	}
	if _, err := os.Stat(findingPath(root, id)); err != nil {
		// archived, it exists all the same (lo-archivado-se-lee)
		if _, ok := archivo.Buscar(root, ".hoom/findings/"+id+".json", maxArchivo); !ok {
			return Resolution{}, fmt.Errorf("hallazgo no encontrado: %s", id)
		}
	}
	raw, err := os.ReadFile(resPath(root, id))
	donde := resPath(root, id)
	if err != nil {
		// an archived resolution closes it as a loose one does, and nothing
		// writes a loose file on an archived ruta
		if e, ok := archivo.Buscar(root, ".hoom/findings/"+id+".res.json", maxArchivo); ok {
			raw, err, donde = e.Contenido, e.Err, e.Origen+" ("+donde+")"
			if err != nil {
				raw, err = nil, nil // unreadable: parseResolution says ilegible
			}
		}
	}
	if err == nil {
		prev, motivo := parseResolution(raw)
		if motivo != "" {
			// The binary never rewrites append-only evidence: repairing or
			// deleting a broken record is a human act, visible in Git.
			return Resolution{}, fmt.Errorf("la resolucion existente de %s es invalida (%s): el hallazgo sigue ABIERTO.\nAccion: repara o borra a mano %s (el cambio queda en el diff de Git) y vuelve a resolver",
				id, motivo, donde)
		}
		return Resolution{}, fmt.Errorf("el hallazgo %s ya esta resuelto como %q; reabrir = un hallazgo NUEVO que cite a este", id, prev.As)
	}
	if strings.TrimSpace(author) == "" {
		author = gitx.Identity(root)
	}
	r := Resolution{
		FindingID:  id,
		As:         as,
		Evidence:   strings.TrimSpace(evidence),
		Author:     author,
		ResolvedAt: time.Now().UTC(),
		Role:       role,
		Run:        run,
	}
	raw, err = json.MarshalIndent(r, "", "  ")
	if err != nil {
		return Resolution{}, err
	}
	if err := os.WriteFile(resPath(root, id), raw, 0o644); err != nil {
		return Resolution{}, err
	}
	return r, nil
}

// RolQueRefuta is the one role that closes findings inside a run, and only
// as refutado (contract 09).
const RolQueRefuta = "refutador"

// AutorPiloto is the author of the resolutions the pilot writes in its step
// cerrar-hallazgos (autonomia-entre-firmas): Resolve outside a run, as
// corregido, never inside one. What the agent does alone is signed by a
// rule, never by a person.
const AutorPiloto = "hoom piloto"

// NoCierra is the refusal of a resolve inside a role's run: the role may not
// close that finding, or not that way, or not in that name.
type NoCierra string

func (e NoCierra) Error() string { return string(e) }

// Corrida is the role's run a process runs inside, as the run that launched
// it declared (runcmd.EnvRole, EnvRun, EnvProvider); Role "" = not inside
// one.
type Corrida struct{ Role, Run, Provider string }

// parseResolution reads a resolution record and says why it does not close
// its finding ("" = it does). This is the single definition of "closed": a
// terminal state hoom knows and evidence that is not blank. A record written
// by hand without evidence, or with a state nobody defined, closes nothing.
func parseResolution(raw []byte) (Resolution, string) {
	var r Resolution
	if json.Unmarshal(raw, &r) != nil || r.FindingID == "" {
		return r, "ilegible"
	}
	r.As = strings.ToLower(strings.TrimSpace(r.As))
	if !validStates[r.As] {
		return r, fmt.Sprintf("estado %q (corregido|refutado)", r.As)
	}
	if strings.TrimSpace(r.Evidence) == "" {
		return r, "sin evidencia"
	}
	return r, ""
}

// ResolucionValida says whether raw is a resolution that closes its finding
// (parseResolution, the single definition of "closed") and of which finding:
// what sealing a task (lo-cerrado-se-archiva) needs to know which findings
// are closed.
func ResolucionValida(raw []byte) (findingID string, ok bool) {
	r, motivo := parseResolution(raw)
	return r.FindingID, motivo == ""
}

// scanned is one read of .hoom/findings/: the findings that parsed, the
// finding files that did not (a gate cannot know what they say, so it fails
// closed on them) and the warnings about resolutions that close nothing.
type scanned struct {
	items    []Item
	broken   []string          // "<archivo>: <motivo>" de hallazgos ilegibles
	archivo  []string          // "archivo ilegible <archivo>[:<linea>]": no se sabe si son hallazgos
	warnings []string          // resoluciones y subidas ilegibles o invalidas
	subidas  map[string]Subida // las subidas validas, por id de hallazgo
}

func scan(root string) (scanned, error) {
	var out scanned
	// down by descriptors and as regular files (a finding or a resolution
	// that is a FIFO or a symlink to another project is not read, finding
	// 53c2af), one file at a time: resolutions and findings are parsed as
	// they come and joined after the walk (finding c85840)
	resolutions := map[string]*Resolution{}
	var findings []Finding
	type leida struct {
		nombre string
		s      Subida
	}
	var subidas []leida
	// the loose files and the records of the task files, as one directory
	// (lo-archivado-se-lee)
	lec, err := archivo.Recorrer(root, "findings",
		func(n string) bool { return strings.HasSuffix(n, ".json") }, maxArchivo,
		func(e archivo.Entrada) {
			if id, ok := strings.CutSuffix(e.Nombre, ".raise.json"); ok {
				// a raise, never a finding: one that raises nothing warns
				// and never breaks the reading
				if e.Err != nil {
					out.warnings = append(out.warnings, fmt.Sprintf("subida ilegible %s: %v", e.Nombre, e.Err))
					return
				}
				sub, motivo := parseSubida(e.Contenido, id)
				switch {
				case motivo == "ilegible":
					out.warnings = append(out.warnings, "subida ilegible "+e.Nombre)
				case motivo != "":
					out.warnings = append(out.warnings, fmt.Sprintf("subida invalida %s: %s; el hallazgo %s no sube", e.Nombre, motivo, id))
				default:
					subidas = append(subidas, leida{e.Nombre, sub})
				}
				return
			}
			if strings.HasSuffix(e.Nombre, ".res.json") {
				if e.Err != nil {
					out.warnings = append(out.warnings, fmt.Sprintf("resolucion ilegible %s: %v", e.Nombre, e.Err))
					return
				}
				r, motivo := parseResolution(e.Contenido)
				switch {
				case motivo == "ilegible":
					out.warnings = append(out.warnings, "resolucion ilegible "+e.Nombre)
				case motivo != "":
					out.warnings = append(out.warnings, fmt.Sprintf("resolucion invalida %s: %s; el hallazgo %s sigue abierto",
						e.Nombre, motivo, r.FindingID))
				default:
					res := r
					resolutions[r.FindingID] = &res
				}
				return
			}
			if e.Err != nil {
				out.broken = append(out.broken, fmt.Sprintf("%s: %v", e.Nombre, e.Err))
				return
			}
			var f Finding
			if json.Unmarshal(e.Contenido, &f) != nil || f.ID == "" {
				out.broken = append(out.broken, e.Nombre+": JSON ilegible o sin id")
				return
			}
			findings = append(findings, f)
		})
	// a line of a task file that is no record could be a finding: the gate
	// fails closed on it, as on an unreadable finding
	out.archivo = lec.Ilegibles
	out.warnings = append(out.warnings, lec.Avisos...)
	if err != nil {
		return out, err
	}
	existe := map[string]bool{}
	for _, f := range findings {
		existe[f.ID] = true
	}
	out.subidas = map[string]Subida{}
	for _, l := range subidas {
		if !existe[l.s.FindingID] {
			out.warnings = append(out.warnings, fmt.Sprintf("subida huerfana %s: no existe el hallazgo %s", l.nombre, l.s.FindingID))
			continue
		}
		out.subidas[l.s.FindingID] = l.s
	}
	for _, f := range findings {
		it := Item{Finding: f, Status: StatusOpen}
		if r := resolutions[f.ID]; r != nil {
			it.Status = r.As
			it.Resolution = r
		}
		out.items = append(out.items, it)
	}
	// stable: ties keep the name order they were read in (finding 3cb01b)
	sort.SliceStable(out.items, func(i, j int) bool { return out.items[i].CreatedAt.Before(out.items[j].CreatedAt) })
	return out, nil
}

// List derives the current state of every finding, oldest first. Corrupt
// files are skipped and reported as warnings — never fatal, like verdicts.
// A resolution that closes nothing (unreadable, no evidence, unknown state)
// leaves its finding OPEN and says so in a warning. A .raise.json is a raise,
// never a finding (see Subida): one that raises nothing leaves its warning
// here too. List does not judge: Bloquea and Motivo stay false and "" (see
// ListConUmbral).
func List(root, base string, openOnly bool) ([]Item, []string, error) {
	items, _, warnings, err := ListConIlegibles(root, base, openOnly)
	return items, warnings, err
}

// ListConIlegibles is List that also gives, apart, the finding files that
// could not be read: their state is unknown, and the board blocks on them
// (boardcmd.Evidence.UnreadableFindings) the way the gate fails closed. The
// warnings name them too, but only to be shown (finding 6b3eb7).
func ListConIlegibles(root, base string, openOnly bool) (items []Item, ilegibles, warnings []string, err error) {
	items, ilegibles, warnings, _, err = ListConSubidas(root, base, openOnly)
	return items, ilegibles, warnings, err
}

// ListConSubidas is ListConIlegibles that also gives the valid raises it
// read, by finding id (never nil): what the board judges its cards with,
// from one reading of .hoom/findings/.
func ListConSubidas(root, base string, openOnly bool) (items []Item, ilegibles, warnings []string, subidas map[string]Subida, err error) {
	sc, err := scan(root)
	subidas = sc.subidas
	if subidas == nil {
		subidas = map[string]Subida{}
	}
	if err != nil {
		return nil, nil, nil, subidas, err
	}
	ilegibles = append([]string{}, sc.broken...)
	for _, b := range sc.broken {
		warnings = append(warnings, "hallazgo ilegible "+b)
	}
	ilegibles = append(ilegibles, sc.archivo...)
	warnings = append(warnings, sc.archivo...)
	warnings = append(warnings, sc.warnings...)
	if len(sc.items) == 0 {
		return []Item{}, ilegibles, warnings, subidas, nil
	}

	current := gitx.Snapshot(root, base).ChangeFingerprint
	items = []Item{}
	for _, it := range sc.items {
		if it.Fingerprint != "" && current != "" && it.Fingerprint != current {
			it.CodeChanged = true // a re-verificar, no a asumir
		}
		if openOnly && it.Status != StatusOpen {
			continue
		}
		items = append(items, it)
	}
	return items, ilegibles, warnings, subidas, nil
}

// ListJSON renders exactly what both the CLI and the Studio emit.
type ListView struct {
	Warnings []string `json:"warnings"`
	Findings []Item   `json:"findings"`
}

// JSONBytes is JSONBytesConUmbral with blockOn "": the findings judged with
// the threshold high.
func JSONBytes(root, base string, openOnly bool) ([]byte, error) {
	return JSONBytesConUmbral(root, base, "", openOnly)
}
