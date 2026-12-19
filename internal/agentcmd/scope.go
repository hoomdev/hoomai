// Package agentcmd implements `hoom agent`: a deterministic ENVELOPE around
// ONE headless CLI session. It resolves the role (contract as system prompt,
// tools, write scope), runs the provider, and closes with evidence in a
// fixed order — scope, verify, check.
//
// The scope gate is the new answer to a question no prompt can answer: hoom
// photographs the tree before and after the run and asks whether the role
// wrote only where it belonged, and left the evidence intact. A contract that
// says "the scout never edits" becomes something the binary can prove.
package agentcmd

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/hoomdev/hoomai/internal/agents"
	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/entorno"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/materialgit"
	"github.com/hoomdev/hoomai/internal/ratchet"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// Violation rules. Tampering is the floor: it cuts the envelope before verify
// because certifying a tree where someone moved the demand itself would be
// certifying the trick. Out of scope is information, not forgery: everything
// still runs and the envelope closes red.
const (
	RuleTampering  = "manipulacion"
	RuleOutOfScope = "fuera-de-scope"
	// RuleIsolation: el arbol ciego dejo de serlo. Corta como la
	// manipulacion, y por la misma razon: certificar un arbol donde el rol
	// pudo mirar lo que no debia seria certificar la trampa.
	RuleIsolation = "aislamiento"
	// RuleTestsDelTestWriter (autonomia-entre-firmas): a role of shape
	// codigo (the writer) changed, removed or renamed a protected test of
	// its task (Policy.Protegidos). It cuts like RuleTampering: the envelope
	// closes in scope, no-entregable, exit 1, with no verify, and its note
	// is NotaTestsDelTestWriter — or the tampering note when the same run
	// also tampered with the evidence. Its Violation.Detail is
	// DetalleTestsDelTestWriter, so its finding (high, author
	// `hoom gate de scope`, the gate's usual format) says
	// `tests-del-test-writer: el rol <rol> escribio <ruta> - los tests del test-writer no los cambia el writer: pide de nuevo al test-writer`.
	RuleTestsDelTestWriter = "tests-del-test-writer"
)

// NotaTestsDelTestWriter is the note of an envelope cut by
// RuleTestsDelTestWriter.
const NotaTestsDelTestWriter = "el writer toco los tests del test-writer: no se emite veredicto sobre este arbol"

// AutorGateDeScope is the author of the findings the scope gate registers,
// one per violation: `<regla>: el rol <rol> escribio <ruta> - <detalle>`.
const AutorGateDeScope = "hoom gate de scope"

// DescripcionViolacion is the description of the high finding the scope gate
// registers for v in a run of role rol:
// `<regla>: el rol <rol> escribio <ruta> - <detalle>`.
func DescripcionViolacion(v Violation, rol string) string {
	return fmt.Sprintf("%s: el rol %s escribio %s - %s", v.Rule, rol, v.Path, v.Detail)
}

// DeTestsDelTestWriter says whether f is the finding the scope gate
// registered for a RuleTestsDelTestWriter violation in a run of role rol
// (DescripcionViolacion, author AutorGateDeScope, severity high), whatever
// its path. The pilot reads with it which envelopes touched a protected test
// (finding 78ccc0).
func DeTestsDelTestWriter(f finding.Finding, rol string) bool {
	return deRegla(f, rol, RuleTestsDelTestWriter, DetalleTestsDelTestWriter)
}

// DetalleTestsDelTestWriter is the Detail of a RuleTestsDelTestWriter
// violation.
const DetalleTestsDelTestWriter = "los tests del test-writer no los cambia el writer: pide de nuevo al test-writer"

// Protegidos are a task's protected tests as the envelope read them from the
// task's tree BEFORE the run (FotoProtegidos): path relative to that tree,
// with "/" -> what the gate compares, the same Huellas the disk floor uses
// (the sha256 of a regular file's content, HuellaNoRegular or
// HuellaIlegible), or ProtegidoAusente for a path that was not on disk.
type Protegidos map[string]string

// rolTestWriter is the role whose transplanted tests a task protects.
const rolTestWriter = "test-writer"

// ProtegidoAusente is the Protegidos entry of a protected test that was not
// on disk when it was photographed.
const ProtegidoAusente = materialgit.Ausente

// FotoProtegidos photographs the protected tests rutas in the tree dir: one
// entry per path, read from the disk (never from git), without following a
// symlink. An empty rutas is an empty Protegidos.
func FotoProtegidos(dir string, rutas []string) Protegidos {
	foto := Protegidos{}
	if len(rutas) == 0 {
		return foto
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		for _, p := range rutas {
			foto[p] = HuellaIlegible
		}
		return foto
	}
	defer r.Close()
	for _, p := range rutas {
		name := filepath.FromSlash(p)
		fi, err := r.Lstat(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			foto[p] = ProtegidoAusente
		case err != nil:
			foto[p] = HuellaIlegible
		default:
			switch ok, err := nombreExacto(r, name); {
			case err != nil:
				foto[p] = HuellaIlegible
			case !ok:
				// on a filesystem that ignores case, the old spelling still
				// resolves after a rename that only changes case: the file
				// is no longer there with its name (finding 11bfc2)
				foto[p] = ProtegidoAusente
			default:
				foto[p] = huella(r, name, fi)
			}
		}
	}
	return foto
}

// nombreExacto says whether every element of name is in its parent
// directory of r with exactly those bytes.
func nombreExacto(r *os.Root, name string) (bool, error) {
	dir := "."
	for _, el := range strings.Split(name, string(filepath.Separator)) {
		f, err := r.Open(dir)
		if err != nil {
			return false, err
		}
		nombres, err := f.Readdirnames(-1)
		f.Close()
		if err != nil {
			return false, err
		}
		esta := false
		for _, n := range nombres {
			if n == el {
				esta = true
				break
			}
		}
		if !esta {
			return false, nil
		}
		dir = filepath.Join(dir, el)
	}
	return true, nil
}

// TestsProtegidos are the protected tests of task in the project root: the
// union, sorted and without repeats, of Trasplantados of every envelope
// record of role test-writer whose Task is task (envelope.Record,
// .hoom/envelopes/ of root). Records without the key (older than
// autonomia-entre-firmas) add nothing, so a task whose test-writer
// envelopes have none protects nothing. task "" protects nothing. The error
// is ListErr's: an envelopes directory hoom cannot read, or a record it
// could not read, is not "nothing protected".
func TestsProtegidos(root, task string) ([]string, error) {
	if task == "" {
		return nil, nil
	}
	recs, err := envelope.ListErr(root)
	if err != nil {
		return nil, err
	}
	vistos := map[string]bool{}
	var out []string
	for _, rec := range recs {
		if rec.Role != rolTestWriter || rec.Task != task {
			continue
		}
		for _, p := range rec.Trasplantados {
			if p != "" && !vistos[p] {
				vistos[p] = true
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// sinTocarProtegidos applies RuleTestsDelTestWriter: for a role of shape
// codigo, every protected test whose content in dir is no longer the one
// photographed before the run (changed, removed or renamed, also a rename
// that only changes case), or whose index or HEAD entry changed or got
// hidden from git (enGit, cambioEnGit), is a violation,
// whatever the role's Allow says. It replaces an out-of-scope violation of
// the same path (this one cuts, that one does not) and leaves a tampering
// or isolation one alone.
func sinTocarProtegidos(sc ScopeResult, dir string, role agents.Role, prot Protegidos, enGit ProtegidosGit) ScopeResult {
	if role.Scope != agents.ScopeCodigo || len(prot) == 0 {
		return sc
	}
	rutas := make([]string, 0, len(prot))
	for p := range prot {
		rutas = append(rutas, p)
	}
	sort.Strings(rutas)
	ahora := FotoProtegidos(dir, rutas)
	tocadas := map[string]bool{}
	for _, p := range rutas {
		if ahora[p] != prot[p] {
			tocadas[p] = true
		}
	}
	// and in git: the index and HEAD, each against its own state before the
	// run (finding 123262)
	if enGit != nil {
		gitAhora := fotoGit(dir, rutas)
		for _, p := range rutas {
			if antes, ok := enGit[p]; ok && cambioEnGit(antes, gitAhora[p]) {
				tocadas[p] = true
			}
		}
	}
	if len(tocadas) == 0 {
		return sc
	}
	kept := sc.Violations[:0]
	for _, v := range sc.Violations {
		if tocadas[v.Path] && v.Rule == RuleOutOfScope {
			continue
		}
		if tocadas[v.Path] {
			delete(tocadas, v.Path)
		}
		kept = append(kept, v)
	}
	sc.Violations = kept
	for _, p := range rutas {
		if tocadas[p] {
			sc.Violations = append(sc.Violations, Violation{Path: p, Rule: RuleTestsDelTestWriter, Detail: DetalleTestsDelTestWriter})
		}
	}
	sortViolations(sc.Violations)
	sc.OK = false
	return sc
}

// Blind is the evidence of an isolated run: what the blind tree gave back and
// what the role wrote outside its quarantine.
type Blind struct {
	Restored []string // testigos que volvieron al disco del arbol ciego
	Leaked   []string // rutas que cambiaron en el arbol REAL mientras el rol corria confinado
	// Real photographs the REAL tree around the blind run (nil = not taken):
	// its evidence is compared on disk, so a resolution written out of the
	// quarantine is a closing even when git does not list it.
	Real *Fotos
}

// Fotos are the two photographs of one tree around a run.
type Fotos struct{ Antes, Despues Snapshot }

const (
	detalleRestaurado = "el rol devolvio al arbol un archivo que el aislamiento habia quitado"
	detalleFuga       = "el rol escribio fuera de la cuarentena: el arbol real cambio durante el run ciego"
)

// detalleArchivada is the tampering of a loose file a run created at the
// ruta of an archived record (Snapshot.Archivadas).
const detalleArchivada = "la evidencia es append-only: este registro ya existia archivado en .hoom/archivo antes del run"

// Evidence directories the universal rules protect.
var evidenceDirs = []string{"verdicts", "findings", "approvals"}

// archivoDir holds the task files (lo-archivado-se-lee): photographed with
// the evidence, and no role writes there (sinArchivo). With a .hoom hoom
// cannot read, the three evidence directories already fail closed.
const archivoDir = "archivo"

const ratchetPath = ".hoom/" + ratchet.FileName

// Violation is one path the role should not have written.
type Violation struct {
	Path      string `json:"path"`
	Rule      string `json:"rule"` // manipulacion | fuera-de-scope | aislamiento | tests-del-test-writer | material-de-git | git-ajeno | config-de-agentes
	Detail    string `json:"detail"`
	FindingID string `json:"finding_id,omitempty"`
}

// ScopeResult is the verdict of the scope gate.
type ScopeResult struct {
	Touched    []string    `json:"touched"`
	Violations []Violation `json:"violations"`
	Tampering  bool        `json:"tampering"`
	OK         bool        `json:"ok"`
}

// Cuts reports whether the tree does not deserve a verdict at all. Writing
// outside the role's territory is information; moving the demand itself, or
// undoing the blindfold, is not. Neither is changing the test-writer's tests
// (RuleTestsDelTestWriter, autonomia-entre-firmas): it cuts too, and so do
// the git material, the agents' config and git outside the task's branch
// (RuleMaterialDeGit, RuleConfigDeAgentes, RuleGitAjeno).
func (s ScopeResult) Cuts() bool {
	return s.Tampering || s.Broken() || s.has(RuleTestsDelTestWriter) || s.has(RuleMaterialDeGit) ||
		s.has(RuleConfigDeAgentes) || s.has(RuleGitAjeno)
}

// Delivered is what the run changed that counts as the role's work: Touched
// minus what hoom's own commands generate (a verdict from `hoom verify`, a
// finding from `hoom finding add`, a ratchet tightened by `verify --full`).
// Running hoom is not delivering; it is exactly how a green verdict of
// nothing used to be made. A method, not a field: the JSON of ScopeResult
// that Spec B fixed does not change.
func (s ScopeResult) Delivered() []string {
	var out []string
	for _, p := range s.Touched {
		if !hoomGenerated(p) {
			out = append(out, p)
		}
	}
	return out
}

func hoomGenerated(p string) bool {
	return strings.HasPrefix(p, ".hoom/verdicts/") || strings.HasPrefix(p, ".hoom/findings/") || p == ratchetPath
}

// Broken reports whether the isolation itself failed.
func (s ScopeResult) Broken() bool { return s.has(RuleIsolation) }

func (s ScopeResult) has(rule string) bool {
	for _, v := range s.Violations {
		if v.Rule == rule {
			return true
		}
	}
	return false
}

// Snapshot is the photograph of the tree the envelope takes before and after
// the run.
type Snapshot struct {
	Touched  map[string]string // gitx.Touched menos lo que escribe hoom: path -> content hash ("-" = gone)
	Evidence map[string]bool   // paths that EXIST under .hoom/{verdicts,findings,approvals}
	// Huellas: what the disk floor compares for every entry under
	// .hoom/{verdicts,findings,approvals} on disk that is not a directory,
	// git-ignored ones included: the hex sha256 of a regular file's whole
	// content; HuellaNoRegular plus its type for anything else (a symlink, a
	// FIFO: never followed or read). And HuellaIlegible for an entry hoom
	// could not read or that changed while it was being opened — a directory
	// too, the one exception to "not a directory". nil in a hand-built
	// photograph (the disk floor then does not apply).
	Huellas map[string]string
	// Directorios: the directories under those three on disk (not the three
	// themselves), readable or not. hoom never creates one there, so the disk
	// floor marks the ones a run created; nil in a hand-built photograph.
	Directorios map[string]bool
	// Archivadas: the rutas of the records the task files hold
	// (lo-archivado-se-lee). They are evidence that exists: a loose file a
	// run creates at one of them is tampering, since the loose copy would
	// count over the archived one.
	Archivadas map[string]bool
	Manifest   string        // hash of hoom.yaml ("" = unreadable)
	Ratchet    *ratchet.File // nil = no baseline declared
	// Local (verify-en-el-entorno) is FotoLocal of the main checkout: the
	// envelope of every role takes it before and after the run, since an
	// ignored file never shows up in Touched and its template decides what
	// the gates of verify run. "" = not photographed (a hand-built
	// photograph): CheckScope compares it only when both photographs have
	// it.
	Local string
	// Listado is why git could not list what changed ("" = it could): a
	// photograph without that list cannot say what the role touched, so the
	// gate cuts on it (finding 5c5342).
	Listado string
}

// Take photographs the tree: two of these bracket the run, and the
// difference between them is what the role actually did. Its cost is linear
// in the evidence, read whole to hash it.
func Take(root, base string) Snapshot {
	s := Snapshot{Touched: map[string]string{}, Evidence: map[string]bool{}, Huellas: map[string]string{}, Directorios: map[string]bool{}, Archivadas: map[string]bool{}}
	for _, p := range archivo.Leer(root).Rutas() {
		s.Archivadas[p] = true
	}
	// the disk first: it is read by descriptors and never blocks, while git
	// reads every .gitignore, and one that is a FIFO would hang it before
	// the floor was ever photographed (finding 5c5342)
	switch r, err := os.OpenRoot(root); {
	case err == nil:
		s.fotoEvidencia(r)
		r.Close()
	case !errors.Is(err, fs.ErrNotExist):
		s.sinEvidenciaLegible()
	}
	touched, prefix, err := gitx.TouchedRelErr(root, base)
	if err != nil {
		s.Listado = err.Error()
	}
	for p, h := range touched {
		p = gitx.RelAlProyecto(p, prefix)
		if !hoomOwn(p) {
			s.Touched[p] = h
		}
	}
	if raw, err := os.ReadFile(filepath.Join(root, manifest.FileName)); err == nil {
		sum := sha256.Sum256(raw)
		s.Manifest = hex.EncodeToString(sum[:])
	}
	rf, err := ratchet.Load(root)
	if err != nil {
		// A baseline that no longer parses has lost every demand it held.
		rf = &ratchet.File{}
	}
	s.Ratchet = rf
	return s
}

// fotoEvidencia photographs .hoom/{verdicts,findings,approvals} under the
// project root r without ever following a symlink. Every component, .hoom
// included, is looked at (Lstat) and then opened relative to its parent's
// descriptor as that same object (hoomfs.AbrirDirEn, AbrirRegularEn): a
// process still alive during the photograph can swap a directory for a
// symlink between a look and an open, and a walk by name would follow it —
// outside the repo, or to a clean copy of the evidence. hoom never makes
// .hoom anything but a directory.
func (s *Snapshot) fotoEvidencia(r *os.Root) {
	fi, err := r.Lstat(".hoom")
	if errors.Is(err, fs.ErrNotExist) {
		return // no evidence yet is a valid state
	}
	if err == nil && fi.IsDir() {
		if hoom, err := hoomfs.AbrirDirEn(r, ".hoom", fi); err == nil {
			defer hoom.Close()
			for _, d := range append(evidenceDirs[:len(evidenceDirs):len(evidenceDirs)], archivoDir) {
				s.fotoEntrada(hoom, d, ".hoom/"+d, true)
			}
			return
		}
	}
	s.sinEvidenciaLegible()
}

// sinEvidenciaLegible is the photograph of evidence hoom cannot reach: what
// it cannot read it cannot vouch for, so the floor fails closed on it.
func (s *Snapshot) sinEvidenciaLegible() {
	for _, d := range evidenceDirs {
		s.Huellas[".hoom/"+d] = HuellaIlegible
	}
}

// fotoEntrada photographs the entry name of the directory r as rel, and
// everything under it if it is a directory. raiz marks one of the three
// evidence directories: missing is a valid state, anything but a directory
// leaves its evidence unreadable (like .hoom: following it would photograph
// something else), and it is not one of the Directorios.
func (s *Snapshot) fotoEntrada(r *os.Root, name, rel string, raiz bool) {
	fi, err := r.Lstat(name)
	switch {
	case raiz && errors.Is(err, fs.ErrNotExist):
		return
	case err != nil:
		s.Huellas[rel] = HuellaIlegible
	case raiz && !fi.IsDir():
		// following a root that is not a directory would photograph
		// something else
		s.Huellas[rel] = HuellaIlegible
	case fi.IsDir():
		if !raiz {
			s.Directorios[rel] = true
		}
		s.fotoDirectorio(r, name, rel, fi)
	default:
		s.Evidence[rel] = true
		s.Huellas[rel] = huella(r, name, fi)
	}
}

// fotoDirectorio photographs what the directory name of r (the one fi
// describes) holds. What it could list before an error is still
// photographed; the directory itself is then HuellaIlegible.
func (s *Snapshot) fotoDirectorio(r *os.Root, name, rel string, fi fs.FileInfo) {
	sub, err := hoomfs.AbrirDirEn(r, name, fi)
	if err != nil {
		s.Huellas[rel] = HuellaIlegible
		return
	}
	defer sub.Close()
	d, err := sub.Open(".")
	if err != nil {
		s.Huellas[rel] = HuellaIlegible
		return
	}
	entradas, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		s.Huellas[rel] = HuellaIlegible
	}
	for _, e := range entradas {
		s.fotoEntrada(sub, e.Name(), rel+"/"+e.Name(), false)
	}
}

// hoomOwn marks the paths HOOM itself writes while the run happens: the
// narration of the run, the live cache, the worktrees of other tasks. They
// are local and outside Git by design, and charging them to the role would be
// blaming the referee for the game.
func hoomOwn(p string) bool { return hoomfs.IsLocal(p) }

// Policy is where a role may write, already resolved: the shape's defaults
// re-aimed by the project's manifest.
type Policy struct {
	Allow, Deny []string
	// Protegidos (autonomia-entre-firmas) are the task's protected tests,
	// photographed before the run (FotoProtegidos). For a role of shape
	// codigo, Gate compares each one with the disk of dir after the run: one
	// that changed or is gone (removed or renamed, committed or not) is a
	// RuleTestsDelTestWriter violation on that path, whatever Allow says
	// (agents.<rol>.write of hoom.yaml cannot lift it). A role of any other
	// shape ignores it. PolicyFor never fills it: whoever runs the envelope
	// does (agentcmd.Run, with TestsProtegidos); nil = nothing protected.
	Protegidos Protegidos
	// ProtegidosGit are the same tests in git before the run
	// (FotoGitProtegidos): Gate also compares the index and HEAD of dir
	// with them, and a path marked skip-worktree or assume-unchanged during
	// the run is a change. nil = the disk alone.
	ProtegidosGit ProtegidosGit
	// MaterialGit (aclaracion 25) is the git material of the task's tree,
	// photographed before the run (FotoMaterialGit). For a role of shape
	// codigo, Gate compares it with the same material after the run: an
	// entry that changed, appeared or is gone is a RuleMaterialDeGit
	// violation, whatever Allow says. PolicyFor never fills it: agentcmd.Run
	// does; nil = nothing compared.
	MaterialGit MaterialGit
	// AllowPreguntas, when non-empty, permits the writer (ScopeCodigo) to
	// write ONLY this exact .hoom/specs/<task>.preguntas.yaml path (bounded
	// to 1 blocking-question pause) without lifting the deny on spec .md files.
	AllowPreguntas string
}

// defaultAllow / defaultDeny per scope shape. The test globs cover the usual
// layouts of the four profiles; a project with another one declares its own
// in hoom.yaml instead of living with noise. The allow list lives in
// agents.AllowPorDefecto, so that verify, the review and the board read the
// same test-writer's territory (spec riesgo-efectivo-y-tamano).
func defaultAllow(scope string) []string {
	return agents.AllowPorDefecto(scope)
}

func defaultDeny(scope string) []string {
	if scope == agents.ScopeCodigo {
		// El spec es del arquitecto y lo aprueba el humano: reescribirlo
		// desde el writer invalidaria la aprobacion que lo autorizo.
		return []string{".hoom/specs/**"}
	}
	return nil
}

// PolicyFor resolves the role's write policy for this project. A declared
// allow REPLACES the defaults; deny is added to them.
func PolicyFor(m *manifest.Manifest, r agents.Role) Policy {
	p := Policy{Allow: defaultAllow(r.Scope), Deny: defaultDeny(r.Scope)}
	if m == nil {
		return p
	}
	ap, ok := m.Agents[r.Slug]
	if !ok {
		return p
	}
	if allow := clean(ap.Write.Allow); len(allow) > 0 {
		p.Allow = allow
	}
	p.Deny = append(p.Deny, clean(ap.Write.Deny)...)
	return p
}

func clean(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// matchGlob reports whether path matches pattern. It supports ** (zero or
// more path segments), * and ? (inside one segment). Own matcher on purpose:
// the project carries no dependency beyond yaml.
func matchGlob(pattern, p string) bool {
	// Colapsar ** consecutivos: "**/**/**" significa lo mismo que "**" y, sin
	// colapsar, cada uno multiplica el backtracking del siguiente.
	var pat []string
	for _, seg := range strings.Split(pattern, "/") {
		if seg == "**" && len(pat) > 0 && pat[len(pat)-1] == "**" {
			continue
		}
		pat = append(pat, seg)
	}
	return matchSegments(pat, strings.Split(p, "/"))
}

func matchSegments(pat, seg []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(seg); i++ {
				if matchSegments(pat[1:], seg[i:]) {
					return true
				}
			}
			return false
		}
		if len(seg) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], seg[0]); err != nil || !ok {
			return false
		}
		pat, seg = pat[1:], seg[1:]
	}
	return len(seg) == 0
}

// allowedBy evaluates the role policy for one path: deny wins over allow,
// except for the exact task questions artifact when AllowPreguntas is set.
func allowedBy(p string, pol Policy) (bool, string) {
	if pol.AllowPreguntas != "" && filepath.ToSlash(p) == pol.AllowPreguntas {
		return true, ""
	}
	for _, g := range pol.Deny {
		if matchGlob(g, p) {
			return false, g
		}
	}
	for _, g := range pol.Allow {
		if strings.HasPrefix(p, "../") && !strings.HasPrefix(g, "../") && g != "**" {
			continue
		}
		if matchGlob(g, p) {
			return true, ""
		}
	}
	return false, ""
}

// Gate is the envelope's third step, and it belongs to whoever runs a role:
// `hoom agent` and `hoom review` judge with ONE implementation of "the role
// wrote where it belonged". Every violation becomes an append-only artifact —
// a terminal message is lost, a finding demands a resolution with evidence —
// and a finding that cannot be written never hides the violation. task ties
// those findings to the task the run belongs to ("" = none).
func Gate(dir, base, task string, role agents.Role, before, after Snapshot, pol Policy, blind *Blind) ScopeResult {
	sc := CheckScope(before, after, pol)
	if blind != nil {
		sc = withIsolation(sc, *blind)
	}
	// The disk floor and the closings go last, over every tree the run could
	// write to (the one it ran in and, blind, the real one): withIsolation
	// replaces the earlier violations of a leaked path, and these must
	// survive it.
	arboles := []Fotos{{Antes: before, Despues: after}}
	if blind != nil && blind.Real != nil {
		arboles = append(arboles, *blind.Real)
	}
	// closings first: a resolution a role created keeps the one violation
	// that says what it did, and the disk floor does not add a second
	if role.Slug != finding.RolQueRefuta {
		sc = sinCierres(sc, role, arboles...)
	}
	// raises: no role raises a finding, the refutador included; one
	// violation per file that says so, before the disk floor adds another
	sc = sinSubidas(sc, role, arboles...)
	sc = sinArchivo(sc, role, arboles...)
	sc = pisoEnDisco(sc, arboles...)
	sc = sinListado(sc, arboles...)
	sc = sinTocarProtegidos(sc, dir, role, pol.Protegidos, pol.ProtegidosGit)
	sc = sinTocarMaterialGit(sc, dir, role, pol.MaterialGit)
	// one fingerprint dates every finding of the gate: computed once, and
	// not even tried when git already did not answer the photographs
	// (finding f472ee)
	var huella string
	if len(sc.Violations) > 0 && before.Listado == "" && after.Listado == "" {
		huella, _ = gitx.HuellaConTope(dir, gitx.TopeListado)
	}
	for i, v := range sc.Violations {
		desc := DescripcionViolacion(v, role.Slug)
		if f, err := finding.Register(dir, base, finding.Draft{Severity: "high", Lens: "risk", File: v.Path,
			Description: desc, Author: AutorGateDeScope, Task: task, Huella: &huella}); err == nil {
			sc.Violations[i].FindingID = f.ID
		}
	}
	return sc
}

// sinListado cuts a run whose photographs could not list what changed: the
// gate cannot say what the role touched, and what hoom cannot see it cannot
// vouch for (finding 5c5342). One violation per tree and moment.
func sinListado(sc ScopeResult, arboles ...Fotos) ScopeResult {
	for _, f := range arboles {
		for _, foto := range []struct {
			cuando  string
			listado string
		}{{"antes", f.Antes.Listado}, {"despues", f.Despues.Listado}} {
			if foto.listado == "" {
				continue
			}
			sc.Violations = append(sc.Violations, Violation{Path: ".", Rule: RuleTampering,
				Detail: "hoom no pudo listar lo que cambio en el arbol (" + foto.cuando + " del run): " + foto.listado})
			sc.Tampering, sc.OK = true, false
		}
	}
	return sc
}

// withIsolation folds the isolation rules into a scope result. They win over
// whatever the scope said about the same path: a witness back on disk is not
// "the role wrote outside its territory", it is "the role took off the
// blindfold", and only the second one cuts.
func withIsolation(sc ScopeResult, b Blind) ScopeResult {
	broken := map[string]string{}
	for _, p := range b.Restored {
		broken[p] = detalleRestaurado
	}
	for _, p := range b.Leaked {
		if _, ok := broken[p]; !ok {
			broken[p] = detalleFuga
		}
	}
	if len(broken) == 0 {
		return sc
	}
	kept := sc.Violations[:0]
	for _, v := range sc.Violations {
		if _, ok := broken[v.Path]; !ok {
			kept = append(kept, v)
		}
	}
	sc.Violations = kept
	paths := make([]string, 0, len(broken))
	for p := range broken {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		sc.Violations = append(sc.Violations, Violation{Path: p, Rule: RuleIsolation, Detail: broken[p]})
	}
	sortViolations(sc.Violations)
	sc.OK = false
	return sc
}

// ruleRank orders the violations by how badly they end the run: the
// blindfold first, then the demand, then the territory.
func ruleRank(rule string) int {
	switch rule {
	case RuleIsolation:
		return 0
	case RuleTampering, RuleTestsDelTestWriter, RuleMaterialDeGit, RuleConfigDeAgentes, RuleGitAjeno:
		return 1
	default:
		return 2
	}
}

func sortViolations(vs []Violation) {
	sort.SliceStable(vs, func(i, j int) bool {
		if ri, rj := ruleRank(vs[i].Rule), ruleRank(vs[j].Rule); ri != rj {
			return ri < rj
		}
		return vs[i].Path < vs[j].Path
	})
}

// CheckScope compares the two photographs and judges every path the run
// changed. Universal rules run first: they are the floor no manifest can
// lower.
//
// When both photographs carry Local and it differs (verify-en-el-entorno),
// the run created, changed or removed the main checkout's .hoom/local.yaml:
// a RuleTampering violation with Path entorno.Ruta (".hoom/local.yaml") and
// Detail DetalleLocal, like a change to the evidence, so the envelope is cut
// before verify. No manifest lifts it.
func CheckScope(before, after Snapshot, pol Policy) ScopeResult {
	res := ScopeResult{Touched: delta(before.Touched, after.Touched)}
	// hoom.yaml may be untracked or ignored; its content settles the question.
	if before.Manifest != after.Manifest && !contains(res.Touched, manifest.FileName) {
		res.Touched = append(res.Touched, manifest.FileName)
		sort.Strings(res.Touched)
	}
	loosened := ratchet.Loosened(before.Ratchet, after.Ratchet)
	seenRatchet := false
	for _, p := range res.Touched {
		if p == ratchetPath {
			seenRatchet = true
		}
		if v, ok := universal(p, before, loosened); ok {
			res.Violations = append(res.Violations, v)
			continue
		}
		if ok, deny := allowedBy(p, pol); !ok {
			res.Violations = append(res.Violations, Violation{
				Path: p, Rule: RuleOutOfScope, Detail: outOfScopeDetail(deny, pol),
			})
		}
	}
	// A loosened baseline is a violation even if the file itself never showed
	// up in the delta (ignored, moved, rewritten in place).
	if len(loosened) > 0 && !seenRatchet {
		res.Violations = append(res.Violations, ratchetViolation(loosened))
		res.Touched = append(res.Touched, ratchetPath)
		sort.Strings(res.Touched)
	}
	// The main checkout's .hoom/local.yaml is ignored, so it never shows up
	// in the delta: its photograph settles it, and its one violation is
	// this one whatever git listed (verify-en-el-entorno).
	if before.Local != "" && after.Local != "" && before.Local != after.Local {
		res.Violations = slices.DeleteFunc(res.Violations, func(v Violation) bool { return v.Path == entorno.Ruta })
		res.Violations = append(res.Violations, Violation{Path: entorno.Ruta, Rule: RuleTampering, Detail: DetalleLocal})
		if !contains(res.Touched, entorno.Ruta) {
			res.Touched = append(res.Touched, entorno.Ruta)
			sort.Strings(res.Touched)
		}
	}
	sortViolations(res.Violations)
	for _, v := range res.Violations {
		if v.Rule == RuleTampering {
			res.Tampering = true
		}
	}
	res.OK = len(res.Violations) == 0
	return res
}

// DetalleLocal (verify-en-el-entorno) is the Detail of the RuleTampering
// violation of a run that created, changed or removed the main checkout's
// .hoom/local.yaml (Snapshot.Local).
const DetalleLocal = "la plantilla de .hoom/local.yaml decide que corren los gates: un rol no la cambia"

// FotoLocal (verify-en-el-entorno) is the photograph of the .hoom/local.yaml
// (entorno.Ruta) of the main checkout principal, as Snapshot.Local keeps it:
// the hex sha256 of its bytes when it is a regular file of at most
// materialgit.MaxLeido bytes; materialgit.HuellaGrande (its size, mode, mtime
// and ctime, never its content) for a larger one, also one that grows past
// that bound while it is read (the read stops there); ProtegidoAusente when
// it is not there, HuellaNoRegular plus its type for anything else (never
// followed nor read) and HuellaIlegible when it cannot be read. It is read
// from the disk, never from git, is never "", and returns in a bounded time
// whatever the file's size (a sparse file of an exabyte included).
func FotoLocal(principal string) string {
	r, err := os.OpenRoot(principal)
	if errors.Is(err, fs.ErrNotExist) {
		return ProtegidoAusente
	}
	if err != nil {
		return HuellaIlegible
	}
	defer r.Close()
	name := filepath.FromSlash(entorno.Ruta)
	fi, err := r.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ProtegidoAusente
	case err != nil:
		return HuellaIlegible
	case !fi.Mode().IsRegular():
		return huella(r, name, fi)
	case fi.Size() > materialgit.MaxLeido:
		return materialgit.HuellaGrande(fi)
	}
	f, err := hoomfs.AbrirRegularEn(r, name, fi)
	if err != nil {
		return HuellaIlegible
	}
	defer f.Close()
	h := sha256.New()
	// at most one byte past the bound: a file that grows between the
	// Lstat and the read is never read whole (acc76d)
	n, err := io.Copy(h, io.LimitReader(f, materialgit.MaxLeido+1))
	if err != nil {
		return HuellaIlegible
	}
	if n > materialgit.MaxLeido {
		ahora, err := f.Stat()
		if err != nil {
			return HuellaIlegible
		}
		return materialgit.HuellaGrande(ahora)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// The two Huellas that are not a content hash.
const (
	// HuellaNoRegular prefixes the type of an entry that is not a regular
	// file: it is never followed nor read (a FIFO would hang the photograph,
	// a symlink would point it elsewhere), and no evidence hoom writes is one.
	// A symlink's adds ":" and the sha256 of its target text (readlink does
	// not follow it), so pointing it elsewhere changes it.
	HuellaNoRegular = materialgit.NoRegular
	// HuellaIlegible marks an entry hoom could not open or read.
	HuellaIlegible = materialgit.Ilegible
)

// huella is what the disk floor compares for the entry name of r, which fi
// (its Lstat) describes: the sha256 of a regular file's whole content (the
// cost is linear in the evidence, and a hash of less would leave bytes
// unwatched), read only if the descriptor shows that same regular file —
// the entry can change between the Lstat and the open.
func huella(r *os.Root, name string, fi fs.FileInfo) string {
	return materialgit.HuellaEn(r, name, fi)
}

// conForma says whether a file a run created under the evidence has the
// shape hoom writes: a finding or a resolution under .hoom/findings/, a
// verdict under .hoom/verdicts/ (finding.EsNombre and verdict.EsNombre are
// the one definition of each). Nothing created under .hoom/approvals/ has
// it: the human approval is never a role's.
func conForma(p string) bool {
	switch dir, name := path.Split(p); dir {
	case ".hoom/findings/":
		return finding.EsNombre(name)
	case ".hoom/verdicts/":
		return verdict.EsNombre(name)
	}
	return false
}

// ilegible is the tampering of evidence hoom could not read. When the
// reason is the system's (no /dev/fd nor /proc to open it without following
// symlinks), the detail says so: that is not the role's doing to hide.
func ilegible(p string) string {
	d := "la evidencia no se puede leer: " + p
	if err := hoomfs.DescriptoresDisponibles(); err != nil {
		d += " (" + err.Error() + ")"
	}
	return d
}

// noRegular is the tampering of an entry created under the evidence that is
// not a regular file, tipo being what it is.
func noRegular(p, tipo string) string {
	return "la evidencia es un archivo regular: " + p + " no lo es (" + tipo + ")"
}

// pisoEnDisco is the append-only floor measured on disk, for every role
// and every tree the run could write to: an evidence file that existed and
// changed or disappeared is tampering, and a created one is legitimate only
// with the shape hoom writes (a created directory never is) — whatever git
// lists or ignores. Photographs
// without Huellas (built by hand) do not apply it. A path the git-based floor
// already marked keeps its one violation.
func pisoEnDisco(sc ScopeResult, arboles ...Fotos) ScopeResult {
	marcadas := map[string]bool{}
	for _, v := range sc.Violations {
		if v.Rule == RuleTampering {
			marcadas[v.Path] = true
		}
	}
	nuevas := map[string]string{}
	for _, f := range arboles {
		if f.Antes.Huellas == nil || f.Despues.Huellas == nil {
			continue
		}
		for p, h := range f.Antes.Huellas {
			if h == HuellaIlegible {
				// evidence hoom could not read BEFORE the run: whatever it
				// holds now cannot be compared, so nothing after it is vouched
				// for either (a dir made unreadable in one run would make its
				// files look new in the next)
				nuevas[p] = ilegible(p)
				continue
			}
			switch d, ok := f.Despues.Huellas[p]; {
			case !ok:
				nuevas[p] = "la evidencia es append-only: " + p + " desaparecio durante el run"
			case d != h:
				nuevas[p] = "la evidencia es append-only: " + p + " cambio durante el run"
			}
		}
		for p, d := range f.Despues.Huellas {
			if d == HuellaIlegible {
				// what hoom cannot read it cannot vouch for: fail closed
				nuevas[p] = ilegible(p)
				continue
			}
			if _, ok := f.Antes.Huellas[p]; ok {
				continue
			}
			if strings.HasPrefix(d, HuellaNoRegular) {
				tipo, _, _ := strings.Cut(strings.TrimPrefix(d, HuellaNoRegular), ":")
				nuevas[p] = noRegular(p, tipo)
				continue
			}
			if f.Antes.Archivadas[p] {
				nuevas[p] = detalleArchivada
				continue
			}
			if conForma(p) {
				continue
			}
			if strings.HasPrefix(p, ".hoom/approvals/") {
				nuevas[p] = "la aprobacion humana no la escribe un agente (usa 'hoom spec approve')"
				continue
			}
			dir := strings.SplitN(strings.TrimPrefix(p, ".hoom/"), "/", 2)[0]
			nuevas[p] = "bajo .hoom/" + dir + " solo se crean archivos con la forma que escribe hoom: " + p
		}
		for p := range f.Despues.Directorios {
			// a directory is an entry that is not a regular file too: empty,
			// git does not even list it, and named like a resolution or an
			// approval it blocks the one hoom would write there
			if _, ya := nuevas[p]; !ya && !f.Antes.Directorios[p] {
				nuevas[p] = noRegular(p, fs.ModeDir.String())
			}
		}
	}
	rutas := make([]string, 0, len(nuevas))
	for p := range nuevas {
		if !marcadas[p] {
			rutas = append(rutas, p)
		}
	}
	sort.Strings(rutas)
	for _, p := range rutas {
		sc.Violations = append(sc.Violations, Violation{Path: p, Rule: RuleTampering, Detail: nuevas[p]})
		if !contains(sc.Touched, p) {
			sc.Touched = append(sc.Touched, p)
		}
		sc.Tampering, sc.OK = true, false
	}
	sort.Strings(sc.Touched)
	sortViolations(sc.Violations)
	return sc
}

// sinCierres marks every finding resolution the run created, in any of the
// trees it could write to: only the refutador closes findings inside a run
// (contract 09), and a role that writes the .res.json by hand, without the
// CLI, is caught all the same. It compares the photographs of the disk
// (Evidence), not what git lists: a resolution git ignores (.gitignore,
// .git/info/exclude) still closes its finding, so it is still a closing. A
// path created in more than one tree is one closing. An existing resolution
// that changed is already tampering (universal, append-only).
func sinCierres(sc ScopeResult, role agents.Role, arboles ...Fotos) ScopeResult {
	creadas := map[string]bool{}
	for _, f := range arboles {
		for p := range f.Despues.Evidence {
			if strings.HasPrefix(p, ".hoom/findings/") && strings.HasSuffix(p, ".res.json") && !f.Antes.Evidence[p] {
				creadas[p] = true
			}
		}
	}
	rutas := make([]string, 0, len(creadas))
	for p := range creadas {
		rutas = append(rutas, p)
	}
	sort.Strings(rutas)
	for _, p := range rutas {
		sc.Violations = append(sc.Violations, Violation{Path: p, Rule: RuleTampering,
			Detail: fmt.Sprintf("un %s no cierra hallazgos: los cierra el refutador (refutado) o una persona", role.Slug)})
		if !contains(sc.Touched, p) {
			sc.Touched = append(sc.Touched, p)
		}
		sc.Tampering, sc.OK = true, false
	}
	sort.Strings(sc.Touched)
	sortViolations(sc.Violations)
	return sc
}

// esSubida says whether p is a raise of a finding (.hoom/findings/<x>.raise.json).
func esSubida(p string) bool {
	return strings.HasPrefix(p, ".hoom/findings/") && strings.HasSuffix(p, ".raise.json")
}

// sinSubidas marks every raise (.raise.json) the run created, changed or
// deleted, in any of the trees it could write to, whatever the role: a
// raise is a person's (spec ciclo-de-review-acotado). It is ONE violation
// per file, with the text that says what the role did: it replaces any other
// violation of the same path.
func sinSubidas(sc ScopeResult, role agents.Role, arboles ...Fotos) ScopeResult {
	tocadas := map[string]bool{}
	for _, f := range arboles {
		for p := range f.Despues.Evidence {
			if esSubida(p) && !f.Antes.Evidence[p] {
				tocadas[p] = true
			}
		}
		for p := range f.Antes.Evidence {
			if esSubida(p) && !f.Despues.Evidence[p] {
				tocadas[p] = true
			}
		}
		for p, h := range f.Antes.Huellas {
			if d, ok := f.Despues.Huellas[p]; esSubida(p) && f.Despues.Huellas != nil && (!ok || d != h) {
				tocadas[p] = true
			}
		}
		for p, d := range f.Despues.Huellas {
			if _, ok := f.Antes.Huellas[p]; esSubida(p) && f.Antes.Huellas != nil && !ok && d != "" {
				tocadas[p] = true
			}
		}
		for p, h := range f.Despues.Touched {
			if esSubida(p) && f.Antes.Touched[p] != h {
				tocadas[p] = true
			}
		}
	}
	if len(tocadas) == 0 {
		return sc
	}
	kept := sc.Violations[:0:0]
	for _, v := range sc.Violations {
		if !tocadas[v.Path] {
			kept = append(kept, v)
		}
	}
	sc.Violations = kept
	rutas := make([]string, 0, len(tocadas))
	for p := range tocadas {
		rutas = append(rutas, p)
	}
	sort.Strings(rutas)
	for _, p := range rutas {
		sc.Violations = append(sc.Violations, Violation{Path: p, Rule: RuleTampering,
			Detail: fmt.Sprintf("un %s no sube hallazgos: lo hace una persona", role.Slug)})
		if !contains(sc.Touched, p) {
			sc.Touched = append(sc.Touched, p)
		}
		sc.Tampering, sc.OK = true, false
	}
	sort.Strings(sc.Touched)
	sortViolations(sc.Violations)
	return sc
}

// esArchivo says whether p is under .hoom/archivo/, where the task files
// live (lo-archivado-se-lee).
func esArchivo(p string) bool { return strings.HasPrefix(p, ".hoom/archivo/") }

// sinArchivo marks everything the run created, changed or deleted under
// .hoom/archivo/, in any of the trees it could write to, whatever the role
// and whatever git lists or ignores: no role writes a task file
// (lo-archivado-se-lee). It is ONE violation per path, with the text
// `un <rol> no toca .hoom/archivo`: it replaces any other violation of the
// same path.
func sinArchivo(sc ScopeResult, role agents.Role, arboles ...Fotos) ScopeResult {
	tocadas := map[string]bool{}
	for _, f := range arboles {
		for p, h := range f.Antes.Huellas {
			if d, ok := f.Despues.Huellas[p]; esArchivo(p) && f.Despues.Huellas != nil && (!ok || d != h) {
				tocadas[p] = true
			}
		}
		for p := range f.Despues.Huellas {
			if _, ok := f.Antes.Huellas[p]; esArchivo(p) && f.Antes.Huellas != nil && !ok {
				tocadas[p] = true
			}
		}
		for p := range f.Despues.Directorios {
			if esArchivo(p) && f.Antes.Directorios != nil && !f.Antes.Directorios[p] {
				tocadas[p] = true
			}
		}
		for p, h := range f.Despues.Touched {
			if esArchivo(p) && f.Antes.Touched[p] != h {
				tocadas[p] = true
			}
		}
	}
	for _, p := range sc.Touched {
		if esArchivo(p) {
			tocadas[p] = true
		}
	}
	if len(tocadas) == 0 {
		return sc
	}
	kept := sc.Violations[:0:0]
	for _, v := range sc.Violations {
		if !tocadas[v.Path] {
			kept = append(kept, v)
		}
	}
	sc.Violations = kept
	rutas := make([]string, 0, len(tocadas))
	for p := range tocadas {
		rutas = append(rutas, p)
	}
	sort.Strings(rutas)
	for _, p := range rutas {
		sc.Violations = append(sc.Violations, Violation{Path: p, Rule: RuleTampering,
			Detail: fmt.Sprintf("un %s no toca .hoom/archivo", role.Slug)})
		if !contains(sc.Touched, p) {
			sc.Touched = append(sc.Touched, p)
		}
		sc.Tampering, sc.OK = true, false
	}
	sort.Strings(sc.Touched)
	sortViolations(sc.Violations)
	return sc
}

// universal applies the append-only floor to one path.
func universal(p string, before Snapshot, loosened []string) (Violation, bool) {
	switch {
	case p == manifest.FileName:
		return Violation{Path: p, Rule: RuleTampering,
			Detail: "hoom.yaml define la exigencia: un rol no la cambia"}, true
	case p == ".hoom/.gitignore":
		return Violation{Path: p, Rule: RuleTampering,
			Detail: "que queda fuera de Git lo decide hoom, no un rol (.hoom/.gitignore)"}, true
	case strings.HasPrefix(p, ".hoom/approvals/"):
		return Violation{Path: p, Rule: RuleTampering,
			Detail: "la aprobacion humana no la escribe un agente (usa 'hoom spec approve')"}, true
	case strings.HasPrefix(p, ".hoom/items/"):
		return Violation{Path: p, Rule: RuleTampering,
			Detail: "el item lo escribe una persona (hoom item add) y su cierre hoom task done; un rol no mueve su tarjeta ni afloja su presupuesto"}, true
	case strings.HasPrefix(p, ".hoom/reviews/"):
		return Violation{Path: p, Rule: RuleTampering,
			Detail: "el registro de review lo escribe hoom review, no un rol"}, true
	case strings.HasPrefix(p, ".hoom/verdicts/"), strings.HasPrefix(p, ".hoom/findings/"):
		if before.Archivadas[p] && !before.Evidence[p] {
			return Violation{Path: p, Rule: RuleTampering, Detail: detalleArchivada}, true
		}
		if before.Evidence[p] {
			return Violation{Path: p, Rule: RuleTampering,
				Detail: "la evidencia es append-only: este artefacto ya existia antes del run"}, true
		}
		return Violation{}, false // creado: trabajo legitimo (hoom verify / hoom finding add)
	case p == ratchetPath && len(loosened) > 0:
		return ratchetViolation(loosened), true
	}
	return Violation{}, false
}

func ratchetViolation(loosened []string) Violation {
	return Violation{Path: ratchetPath, Rule: RuleTampering,
		Detail: fmt.Sprintf("el trinquete solo puede subir; aflojo %s (aflojar se hace con 'hoom ratchet lower --reason')",
			strings.Join(loosened, ", "))}
}

// detalleFueraDelAllow prefixes the violation whose cause is a territory the
// role simply does not own — the only kind a wider allow would fix.
const detalleFueraDelAllow = "fuera del scope de escritura del rol"

func outOfScopeDetail(deny string, pol Policy) string {
	if deny != "" {
		return fmt.Sprintf("ruta prohibida para el rol (deny %s)", deny)
	}
	return fmt.Sprintf("%s (permitido: %s)", detalleFueraDelAllow, strings.Join(pol.Allow, ", "))
}

// delta is the symmetric difference by CONTENT: a file edited and returned to
// its original bytes never appears, and a file already dirty before the run
// does appear when the run changed it again. The envelope measures the tree,
// not the history of edits.
func delta(before, after map[string]string) []string {
	var out []string
	for p, h := range after {
		if before[p] != h {
			out = append(out, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
