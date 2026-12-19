// Package taskcmd implements parallel task isolation via git worktrees:
// hoomAI's adaptation of SwarmForge's worktree-per-role idea, reshaped to our
// unit of work. One task = one branch (hoom/<slug>) = one worktree under
// .hoom/worktrees/<slug> = one writer = its own verdict history. Two tasks
// can run in parallel with hard filesystem isolation, and a task can only be
// closed when its own `hoom check` is green: verdict + fingerprint, per
// worktree, no exceptions.
package taskcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/entorno"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/sellado"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// checkSlug is the one gate every verb that turns a slug into a path goes
// through: the card's own rule (item.ValidSlug), so `../x` never reaches a
// worktree path, and a task can never be one no card could name.
func checkSlug(slug string) error {
	if !item.ValidSlug(slug) {
		return fmt.Errorf("slug invalido %q: usa minusculas, numeros y guiones (ej: precios-por-region)", slug)
	}
	return nil
}

func run(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func worktreeDir(root, slug string) string {
	return filepath.Join(root, ".hoom", "worktrees", slug)
}

// ensureIgnored guarantees .hoom/.gitignore hides worktrees/ so parallel
// checkouts never pollute the change candidate or the fingerprint.
func ensureIgnored(root string) error {
	_, err := hoomfs.EnsureIgnored(root, "worktrees")
	return err
}

// Start creates the branch hoom/<slug> and its isolated worktree.
//
// verify-en-el-entorno (CA-771, as amended): right after the slug check and
// before it creates or writes anything (no branch, no worktree, no
// .hoom/.gitignore completed), Start reads the main checkout's
// .hoom/local.yaml with the same rules as `hoom verify`:
// entorno.Leer(root, the names of the gates of root's hoom.yaml merged with
// its profile, as manifest.Load(root, profiles.Resolve) gives them). When
// the file does not exist, root's hoom.yaml is not read for it, and a root
// without one starts its task as before. Then:
//   - an error of Leer (entorno.ErrClaveDesconocida, ErrSinCmd,
//     ErrGateDesconocido, ErrNoIgnorado or another that starts with the path
//     .hoom/local.yaml, a colon and a space), or of loading root's hoom.yaml
//     when the file exists, is Start's error, exactly, and nothing is
//     created;
//   - with entorno.Ajuste.WorktreesRelativos and gitx.AceptaRutasRelativas(root)
//     false (a git older than 2.48), Start refuses with
//     errors.New(entorno.ErrWorktreesRelativosGitViejo) and nothing is
//     created;
//   - with WorktreesRelativos and a git that accepts it, the worktree is
//     added with `git worktree add --relative-paths`: its .git and the
//     repository's registry (.git/worktrees/<id>/gitdir) hold relative
//     paths, git writes extensions.relativeWorktrees in .git/config, and
//     `hoom task list`, `hoom verify` and `hoom task done` recognize it as
//     before (gitx.WorktreeDe resolves relative paths);
//   - without it (no file, no key, false, null or empty) the worktree is
//     added as before this card, with absolute paths, whatever the git and
//     whatever its config says (a worktree.useRelativePaths=true in the
//     repository's or the global config is overridden with
//     `git -c worktree.useRelativePaths=false worktree add`), and
//     .git/config does not gain extensions.relativeWorktrees.
func Start(root, slug, base string) error {
	if err := checkSlug(slug); err != nil {
		return err
	}
	relativos, err := worktreesRelativos(root)
	if err != nil {
		return err
	}
	if err := ensureIgnored(root); err != nil {
		return err
	}
	wt := worktreeDir(root, slug)
	if _, err := os.Stat(wt); err == nil {
		return fmt.Errorf("la tarea %q ya existe (%s); usa 'hoom task list' o elegi otro slug", slug, wt)
	}
	branch := "hoom/" + slug
	ref := base
	if _, err := run(root, "rev-parse", "--verify", ref); err != nil {
		ref = "HEAD" // base branch may not exist yet in young repos
	}
	add := []string{"worktree", "add"}
	if relativos {
		// the worktree stays valid where a container mounts the project
		// under another path (verify-en-el-entorno, CA-771)
		add = append(add, "--relative-paths")
	} else {
		// absolute paths whatever git's own config says: a
		// worktree.useRelativePaths=true (repository or global) would write
		// relative ones and extensions.relativeWorktrees (053a71). An older
		// git ignores the key; --no-relative-paths would need 2.48.
		add = append([]string{"-c", "worktree.useRelativePaths=false"}, add...)
	}
	if out, err := run(root, append(add, "-b", branch, wt, ref)...); err != nil {
		return fmt.Errorf("git worktree add fallo: %s", out)
	}
	fmt.Printf("hoom: tarea %q creada\n", slug)
	fmt.Printf("  rama:     %s (desde %s)\n", branch, ref)
	fmt.Printf("  worktree: %s\n", wt)
	fmt.Println("  siguiente paso:")
	fmt.Printf("    cd %s\n", wt)
	fmt.Println("    (abri tu CLI ahi; UN writer por tarea; hoom verify corre aislado en este worktree)")
	fmt.Println("  cierre: commitea TODO (codigo + veredictos) y ejecuta 'hoom task done " + slug + "' desde el proyecto principal")
	return nil
}

// worktreesRelativos is the machine's choice for Start's worktree, read as
// Start's doc says: false without the main checkout's .hoom/local.yaml (and
// then hoom.yaml is not read), the error of manifest.Load or entorno.Leer as
// it comes, and entorno.ErrWorktreesRelativosGitViejo when the file asks for
// relative paths and git cannot write them. It creates nothing.
func worktreesRelativos(root string) (bool, error) {
	if _, err := os.Lstat(filepath.Join(entorno.Principal(root), filepath.FromSlash(entorno.Ruta))); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	m, err := manifest.Load(root, profiles.Resolve)
	if err != nil {
		return false, err
	}
	a, err := entorno.Leer(root, m.SortedGateNames())
	if err != nil {
		return false, err
	}
	if a.WorktreesRelativos && !gitx.AceptaRutasRelativas(root) {
		return false, errors.New(entorno.ErrWorktreesRelativosGitViejo)
	}
	return a.WorktreesRelativos, nil
}

// Task states, machine-readable. The human rendering derives from these.
const (
	StateGreen     = "green"
	StateDrift     = "drift"
	StateRed       = "red"
	StateNoVerdict = "no-verdict"
)

// TaskInfo is one task's state, shared verbatim by `hoom task list --json`
// and by the Studio's /api/tasks (one brain, several skins).
type TaskInfo struct {
	Slug      string `json:"slug"`
	Branch    string `json:"branch"`
	State     string `json:"state"` // green | drift | red | no-verdict
	VerdictID string `json:"verdict_id,omitempty"`
	Dirty     bool   `json:"dirty"`
}

// Snapshot collects every task worktree with its verdict state. No tasks
// yields an empty (non-nil) slice so JSON renders as [] and never null.
func Snapshot(root, base string) ([]TaskInfo, error) {
	out := []TaskInfo{}
	dir := filepath.Join(root, ".hoom", "worktrees")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		wt := filepath.Join(dir, e.Name())
		ti := TaskInfo{Slug: e.Name()}
		ti.Branch, _ = run(wt, "rev-parse", "--abbrev-ref", "HEAD")
		if st, _ := run(wt, "status", "--porcelain"); st != "" {
			ti.Dirty = true
		}
		ti.State, ti.VerdictID = taskState(wt, base)
		out = append(out, ti)
	}
	return out, nil
}

// JSONBytes renders the snapshot exactly as both the CLI and the Studio
// emit it, so the two representations cannot diverge.
func JSONBytes(root, base string) ([]byte, error) {
	tasks, err := Snapshot(root, base)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(tasks, "", "  ")
}

// List shows every task worktree with its verdict state.
func List(root, base string) error {
	tasks, err := Snapshot(root, base)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		fmt.Println("hoom: sin tareas activas (crea una con 'hoom task start <slug>')")
		return nil
	}
	fmt.Println("hoom: tareas activas")
	for _, t := range tasks {
		fmt.Printf("  %-24s %-12s %s\n", t.Slug, t.Branch, humanState(t))
	}
	return nil
}

func humanState(t TaskInfo) string {
	switch t.State {
	case StateRed:
		return "ROJO (" + t.VerdictID + ")"
	case StateDrift:
		return "VERDE con drift (re-ejecuta hoom verify)"
	case StateGreen:
		return "VERDE listo para cerrar (" + t.VerdictID + ")"
	default:
		return "SIN-VEREDICTO (corre hoom verify dentro del worktree)"
	}
}

func taskState(wt, base string) (state, verdictID string) {
	all, err := verdict.LoadAll(wt)
	if err != nil || len(all) == 0 {
		return StateNoVerdict, ""
	}
	// Same reference rule as hoom check: --gate diagnostics never count.
	last := verdict.LatestComplete(all)
	if last == nil {
		return StateNoVerdict, ""
	}
	if last.Verdict != "green" {
		return StateRed, last.ID
	}
	g := gitx.Snapshot(wt, base)
	if g.ChangeFingerprint != last.Git.ChangeFingerprint {
		return StateDrift, last.ID
	}
	return StateGreen, last.ID
}

// Done closes a task: requires a clean tree (code AND verdicts committed) and
// a green verdict whose fingerprint matches, then records the close on the
// task's item (when this tree has one) and removes the worktree, leaving the
// branch ready to merge. --force skips the checks and force-removes, and
// never marks the item done: a card does not earn Hecho without evidence.
//
// Right after its closing line it prints the task's pendientes (open
// findings of the task that do not block, finding.Bloquea):
// `pendientes: 3 medium, 5 low abiertos (hoom finding list --open)`, naming
// only the severities present, or `sin pendientes`.
//
// Without --force, once the card is marked done it seals the task in root
// when the tip of hoom/<slug> is already in root's HEAD (sellarAlCerrar,
// lo-cerrado-se-archiva). A sealing that fails says why and never undoes the
// close.
func Done(root, slug, base string, force bool) error {
	if err := checkSlug(slug); err != nil {
		return err
	}
	// One close per task at a time (a double click in the Studio, the CLI
	// and the Studio together): the second never undoes the first's mark.
	unlock, err := hoomfs.Lock(hoomfs.LockPath(root, "done-"+slug), 0)
	if errors.Is(err, hoomfs.ErrLocked) {
		return fmt.Errorf("la tarea %q ya se esta cerrando en otro proceso: espera a que termine y mira 'hoom task list'", slug)
	}
	if err != nil {
		return err
	}
	defer unlock()
	// the gate: a symlink or a folder that is not this repository's
	// worktree is not the task, and --force never closes it (finding 28c350)
	wt, err := runcmd.TaskDir(root, slug)
	if err != nil {
		return err
	}
	branch := "hoom/" + slug
	if !force {
		if err := Ready(root, slug, base); err != nil {
			return err
		}
	}
	// the task's pendientes are read from its tree, which the close removes
	pendientes := lineaPendientes(root, wt, slug)

	// The item is read BEFORE touching the worktree: an invalid item stops
	// the close with everything still in place.
	var (
		itemPath  = item.Path(root, slug)
		itemNote  string
		commit    string
		wroteItem bool
	)
	switch raw, err := os.ReadFile(itemPath); {
	case os.IsNotExist(err):
		itemNote = fmt.Sprintf("hoom: sin item %s en este arbol: no hay tarjeta que cerrar", item.RelPath(slug))
	case err != nil:
		return fmt.Errorf("no pude leer el item %s: %v", item.RelPath(slug), err)
	default:
		it, perr := item.Parse(slug, raw)
		switch {
		case perr != nil && !force:
			return fmt.Errorf("el item %s es invalido: %v.\n  Accion: reparalo y repite 'hoom task done %s' (o cerra con --force, que no lo marca hecho)", item.RelPath(slug), perr, slug)
		case force:
			itemNote = fmt.Sprintf("hoom: con --force el item %s no se marca hecho", slug)
		case it.HechoEn != nil:
			itemNote = fmt.Sprintf("hoom: el item %s ya estaba hecho (%s): no se reescribe", slug, it.HechoEn.Format("2006-01-02 15:04 UTC"))
		default:
			tip, cerr := run(root, "rev-parse", branch)
			if cerr != nil {
				return fmt.Errorf("no pude leer la punta de %s: %s", branch, tip)
			}
			commit = tip
			wrote, err := item.MarkDone(root, slug, commit, time.Now())
			if err != nil {
				return fmt.Errorf("no pude registrar el cierre en %s: %v", item.RelPath(slug), err)
			}
			wroteItem = wrote
			itemNote = fmt.Sprintf("hoom: item %s hecho (commit_final %s) - commitea %s", slug, short(commit), item.RelPath(slug))
		}
	}

	args := []string{"worktree", "remove", wt}
	if force {
		args = []string{"worktree", "remove", "--force", wt}
	}
	if out, err := run(root, args...); err != nil {
		if wroteItem {
			// the task did not close, so the card did not either: only this
			// close's own mark goes back, whatever was written since stays
			if _, uerr := item.UnmarkDone(root, slug, commit); uerr != nil {
				return fmt.Errorf("git worktree remove fallo: %s\n  y no pude deshacer el cierre en %s: %v", out, item.RelPath(slug), uerr)
			}
		}
		return fmt.Errorf("git worktree remove fallo: %s", out)
	}
	if force {
		fmt.Printf("hoom: tarea %q cerrada con --force (sin verificar)\n", slug)
	} else {
		fmt.Printf("hoom: tarea %q cerrada con veredicto verde y huella coincidente\n", slug)
	}
	fmt.Println(pendientes)
	fmt.Println(itemNote)
	if !force {
		// after the card is marked done: a sealing that fails never undoes
		// the close (lo-cerrado-se-archiva)
		for _, l := range sellarAlCerrar(root, slug, branch) {
			fmt.Println(l)
		}
	}
	fmt.Printf("  la rama %s queda lista para integrar:\n", branch)
	fmt.Printf("    git merge --no-ff %s\n", branch)
	fmt.Printf("    git branch -d %s   (despues del merge)\n", branch)
	return nil
}

// sellarAlCerrar seals the task slug in root (sellado.Sellar) when the tip
// of its branch is already in root's HEAD, and gives the lines task done
// prints about it: `hoom: sellados <n> registros de <slug> en <archivo> -
// commitealo con la tarjeta`, or why it did not seal and the action that
// seals it later. The records it leaves loose (uncommitted or changed) are
// named.
func sellarAlCerrar(root, slug, branch string) []string {
	accion := "hoom archivar " + slug + " --si"
	tip, err := run(root, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil || tip == "" {
		return []string{fmt.Sprintf("hoom: sin sellar: la rama %s no esta en este arbol; despues de integrarla: %s", branch, accion)}
	}
	if _, err := run(root, "merge-base", "--is-ancestor", tip, "HEAD"); err != nil {
		return []string{fmt.Sprintf("hoom: sin sellar: la rama %s no esta en este arbol; despues de integrarla: %s", branch, accion)}
	}
	unlock, err := sellado.Bloquear(root)
	if err != nil {
		return []string{fmt.Sprintf("hoom: sin sellar: %v; despues: %s", err, accion)}
	}
	defer unlock()
	res, err := sellado.Sellar(root, slug, time.Now())
	var out []string
	for _, n := range res.NoSellados {
		out = append(out, fmt.Sprintf("hoom: %s no se sella: %s", n.Ruta, n.Motivo))
	}
	switch {
	case err != nil:
		out = append(out, fmt.Sprintf("hoom: sin sellar: %v; cuando lo resuelvas: %s", err, accion))
	case res.Registros == 0:
		out = append(out, fmt.Sprintf("hoom: nada que sellar de %s", slug))
	default:
		out = append(out, fmt.Sprintf("hoom: sellados %d registros de %s en %s - commitealo con la tarjeta", res.Registros, slug, res.Archivo))
	}
	return out
}

// lineaPendientes is the line `hoom task done` prints right after its
// closing line: the open findings of task slug in its tree wt that do not
// block (finding.Bloquea, with the project's block_on, the riesgo of the
// project's item and the tree's raises and complete reviews).
func lineaPendientes(root, wt, slug string) string {
	blockOn := ""
	if raw, err := os.ReadFile(filepath.Join(root, manifest.FileName)); err == nil {
		if pol, err := manifest.ParseFindings(raw); err == nil && pol != nil && pol.BlockOn != nil {
			blockOn = *pol.BlockOn
		}
	}
	items, _, err := finding.List(wt, "", true)
	if err != nil {
		return "pendientes: no se pudieron leer los hallazgos (hoom finding list --open)"
	}
	c, _ := finding.ContextoDe(wt, root, blockOn)
	medium, low := 0, 0
	for _, it := range finding.Juzgar(items, c) {
		if it.Task != slug || it.Bloquea {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(it.Severity)) {
		case "medium":
			medium++
		case "low":
			low++
		}
	}
	if cuenta := finding.CuentaPendientes(medium, low); cuenta != "" {
		return "pendientes: " + cuenta + " abiertos (hoom finding list --open)"
	}
	return "sin pendientes"
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// Ready is the check `hoom task done` makes without --force — the task
// exists, its tree is clean, it has a complete verdict, the latest complete
// one is green and its fingerprint matches — with the same messages. nil
// means task done would close it.
//
// Last, the cap of findings.max_pendientes, read from the task's tree (its
// hoom.yaml and its .hoom/findings/: what the project would have once
// integrated): with a cap n, when the task has at least one open medium of
// its own and the tree has more than n open mediums (of any task or none),
// it fails with kind ReadyTopePendientes and the message
// `aceptar "<slug>" dejaria <m> medium abiertos en el proyecto (tope <n>): corrige o refuta alguno (hoom finding list --open) o sube findings.max_pendientes`.
// A task without open mediums of its own passes even over the cap; without
// the key there is no cap. The board shows it as
// `aceptarla dejaria demasiados medium abiertos en el proyecto` with the
// action `hoom finding list --open`; --force skips it.
//
// gates-por-ruta: when the latest complete verdict (verdict.LatestComplete)
// is green and has at least one gate in verdict.StatusNoAplica, Ready fails
// with kind ReadySinCierre and the message FormatoSinCierre, after the check
// of ReadyRojo and before the one of ReadyHuella. The same error reaches
// `hoom task done`, `hoom integrar` and POST /api/tasks/{slug}/done, which
// then close nothing; after a green `hoom verify --cierre` (no no_aplica)
// with the same fingerprint they close. The board shows it as
// `falta la verificacion de cierre del espacio de trabajo`, with the action
// the message carries after "Accion: ". --force skips it. `hoom check`
// does not change: it accepts no_aplica.
func Ready(root, slug, base string) error {
	wt, err := runcmd.TaskDir(root, slug)
	if err != nil {
		return notReady(ReadySinTarea, "%v", err)
	}
	if st, _ := run(wt, "status", "--porcelain"); st != "" {
		return notReady(ReadySinGuardar, "la tarea %q tiene cambios sin commitear (incluidos posibles veredictos).\n  Accion: commitea todo dentro de %s y repite 'hoom task done %s'", slug, wt, slug)
	}
	all, err := verdict.LoadAll(wt)
	if err != nil || len(all) == 0 {
		return notReady(ReadySinVeredicto, "la tarea %q no tiene veredictos. Accion: ejecuta 'hoom verify' dentro del worktree", slug)
	}
	last := verdict.LatestComplete(all)
	if last == nil {
		return notReady(ReadySoloParciales, "la tarea %q solo tiene veredictos PARCIALES (--gate), que no son referencia. Accion: ejecuta 'hoom verify' completo dentro del worktree", slug)
	}
	if last.Verdict != "green" {
		return notReady(ReadyRojo, "el ultimo veredicto de %q es ROJO (%s). Accion: corrige y re-ejecuta 'hoom verify' en el worktree", slug, last.ID)
	}
	if noAplicaron := noAplicaronEn(last); len(noAplicaron) > 0 {
		// Prototype cards declare skipping mutation as part of their contract;
		// any other no_aplica gate still requires a closing verify.
		if item.TarjetaDeRiesgo(wt, slug).Tipo == riesgo.TipoPrototipo {
			var restantes []string
			for _, g := range noAplicaron {
				if g != "mutation" {
					restantes = append(restantes, g)
				}
			}
			noAplicaron = restantes
		}
		if len(noAplicaron) > 0 {
			// a verify de trabajo is not a cierre: the cierre runs every gate (I8)
			return notReady(ReadySinCierre, FormatoSinCierre, slug, strings.Join(noAplicaron, ", "))
		}
	}
	g := gitx.Snapshot(wt, base)
	if g.ChangeFingerprint != last.Git.ChangeFingerprint {
		return notReady(ReadyHuella, "el arbol de %q cambio despues del ultimo veredicto verde (huella %s vs %s).\n  Accion: re-ejecuta 'hoom verify' dentro del worktree y commitea", slug, g.ChangeFingerprint, last.Git.ChangeFingerprint)
	}
	return topePendientes(wt, slug, base)
}

// noAplicaronEn are the gates of v in verdict.StatusNoAplica, in the
// verdict's order (gates-por-ruta).
func noAplicaronEn(v *verdict.Verdict) []string {
	var out []string
	for _, g := range v.Gates {
		if g.Status == verdict.StatusNoAplica {
			out = append(out, g.Name)
		}
	}
	return out
}

// topePendientes is Ready's last check: findings.max_pendientes of the
// task's tree wt, over the open mediums of that tree (what the project
// would have once integrated). A hoom.yaml it cannot read leaves no cap
// here: verify already refuses an invalid manifest.
func topePendientes(wt, slug, base string) error {
	raw, err := os.ReadFile(filepath.Join(wt, manifest.FileName))
	if err != nil {
		return nil
	}
	pol, err := manifest.ParseFindings(raw)
	if err != nil || pol == nil || pol.MaxPendientes == nil {
		return nil
	}
	tope := *pol.MaxPendientes
	items, _, err := finding.List(wt, base, true)
	if err != nil {
		return nil
	}
	total, propios := 0, 0
	for _, it := range items {
		if strings.ToLower(strings.TrimSpace(it.Severity)) != "medium" {
			continue
		}
		total++
		if it.Task == slug {
			propios++
		}
	}
	if propios > 0 && total > tope {
		return notReady(ReadyTopePendientes, "aceptar %q dejaria %d medium abiertos en el proyecto (tope %d): corrige o refuta alguno (hoom finding list --open) o sube findings.max_pendientes", slug, total, tope)
	}
	return nil
}

// DiscardResult is what `hoom task discard` did, with paths relative to
// root.
type DiscardResult struct {
	Slug     string   `json:"slug"`
	Restored []string `json:"restored"`
	Removed  []string `json:"removed"`
}

// Discardable lists the uncommitted paths of the task's workspace outside
// .hoom/ (relative to root): what Discard would take back.
func Discardable(root, slug string) ([]string, error) {
	local, origins, err := discardable(root, slug)
	if err != nil {
		return nil, err
	}
	return mostradas(slug, local, origins), nil
}

// mostradas are the paths a discard shows and checks against what the person
// saw: those it restores or deletes, and the origin of each rename, which
// goes back too and which the card shows as its own path (finding 0c71ae).
func mostradas(slug string, local, origins []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range append(append([]string{}, local...), origins...) {
		if r := taskRel(slug, p); !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// ErrChanged: the paths a person saw are not the ones there are now.
const ErrChanged = "los cambios de la tarjeta cambiaron desde que los viste: revisalos de nuevo"

// discardable lists, relative to the worktree, its uncommitted paths outside
// .hoom/ — the same list the board shows — plus, apart, the origins of the
// renames among them: they go back too, without being a path of their own.
func discardable(root, slug string) ([]string, []string, error) {
	if err := checkSlug(slug); err != nil {
		return nil, nil, err
	}
	wt, err := runcmd.TaskDir(root, slug)
	if err != nil {
		return nil, nil, err
	}
	cambios, err := gitx.Cambios(wt)
	if err != nil {
		return nil, nil, fmt.Errorf("%v (en %s)", err, wt)
	}
	seen := map[string]bool{}
	var out, origins []string
	keep := func(p string) bool {
		return p != "" && p != ".hoom" && !strings.HasPrefix(p, ".hoom/") && !seen[p]
	}
	for _, c := range cambios {
		if p := filepath.ToSlash(c.Ruta); keep(p) {
			seen[p] = true
			out = append(out, p)
		}
		// el origen de un rename vuelve tambien
		if o := filepath.ToSlash(c.Origen); c.XY[0] == 'R' && keep(o) {
			origins = append(origins, o)
		}
	}
	sort.Strings(out)
	return out, origins, nil
}

func taskRel(slug, p string) string { return ".hoom/worktrees/" + slug + "/" + p }

// Discard takes the task's workspace back to HEAD outside .hoom/: paths HEAD
// has are restored, the others removed. A non-nil expect must equal
// Discardable as a set. Evidence is never discarded.
func Discard(root, slug string, expect []string) (DiscardResult, error) {
	res := DiscardResult{Slug: slug, Restored: []string{}, Removed: []string{}}
	if err := checkSlug(slug); err != nil {
		return res, err
	}
	wt, err := runcmd.TaskDir(root, slug)
	if err != nil {
		return res, err
	}
	// from the check of runs to the last deletion, under the tree's lock: a
	// run that starts meanwhile waits until it is over (finding b6e55b)
	unlock, err := runcmd.LockArbol(wt, runcmd.EsperaArbol)
	if errors.Is(err, hoomfs.ErrLocked) {
		return res, fmt.Errorf("un run esta arrancando en el espacio de trabajo de la tarea %q: descartar ahora pisaria su trabajo. Accion: espera a que termine", slug)
	}
	if err != nil {
		return res, err
	}
	defer unlock()
	local, origins, err := discardable(root, slug)
	if err != nil {
		return res, err
	}
	if id, busy := runcmd.Active(root, wt); busy {
		return res, fmt.Errorf("hay un run activo (%s) en el espacio de trabajo de la tarea %q: descartar ahora pisaria su trabajo. Accion: espera a que termine", id, slug)
	}
	if expect != nil {
		if !sameSet(expect, mostradas(slug, local, origins)) {
			return res, fmt.Errorf("%s", ErrChanged)
		}
	}
	// what HEAD has comes from git, before touching anything: a git that
	// cannot say is an error, never "HEAD does not have it" (finding b1b1bc)
	enHEAD, err := headEntries(wt)
	if err != nil {
		return res, err
	}
	// restaurar is every path that goes back to HEAD, the one set the
	// content check, git restore and the result use: the local paths HEAD has
	// and the origins of renames, which the card showed as paths too
	// (findings 0c71ae, af25ed, cfe12b); remove is what HEAD does not have
	var restaurar, remove, blobs []string
	for _, p := range local {
		if _, ok := enHEAD[p]; ok {
			restaurar = append(restaurar, p)
		} else {
			remove = append(remove, p)
		}
	}
	restaurar = append(restaurar, origins...)
	for _, p := range restaurar {
		if e := enHEAD[p]; e.tipo == "blob" {
			blobs = append(blobs, e.objeto)
		}
	}
	// git restore deletes a file whose content HEAD names and the repository
	// lacks, and with several paths it can restore some before failing on
	// that one: so nothing is touched (findings b1b1bc, af25ed)
	if falta, err := faltantes(wt, blobs); err != nil {
		return res, err
	} else if len(falta) > 0 {
		var rutas []string
		for _, p := range restaurar {
			if falta[enHEAD[p].objeto] {
				rutas = append(rutas, taskRel(slug, p))
			}
		}
		return res, fmt.Errorf("al repositorio le falta el contenido de HEAD de %s: descartar ahora borraria esos archivos, asi que no se toco nada. Accion: recupera los objetos que faltan (git fsck) y vuelve a descartar", strings.Join(rutas, ", "))
	}
	// git lists a nested repository as one path, a directory: deleting it
	// would take another repository's work, and failing halfway would leave
	// the rest discarded; so it is refused before touching anything
	// (finding 5e4bcd)
	for _, p := range remove {
		if st, err := os.Lstat(filepath.Join(wt, filepath.FromSlash(p))); err == nil && st.IsDir() {
			return res, fmt.Errorf("%s es un directorio con contenido propio (un repositorio anidado): descartar no lo borra, y no se toco nada. Accion: muevelo o borralo a mano y vuelve a descartar", taskRel(slug, p))
		}
	}
	// the paths are names, never patterns: `:(glob)**` is a file
	// (finding 3113eb)
	if len(restaurar) > 0 {
		if out, err := run(wt, append([]string{"--literal-pathspecs", "restore", "--source=HEAD", "--staged", "--worktree", "--"}, restaurar...)...); err != nil {
			return res, fmt.Errorf("git restore fallo: %s", out)
		}
		// the result names the origin of a rename too (finding 0c71ae)
		for _, p := range restaurar {
			res.Restored = append(res.Restored, taskRel(slug, p))
		}
	}
	for _, p := range remove {
		// lo que HEAD no tiene: fuera del indice (si estaba) y recien
		// entonces fuera del disco (finding 646e6f)
		if out, err := run(wt, "--literal-pathspecs", "rm", "-q", "--cached", "--ignore-unmatch", "--", p); err != nil {
			return res, fmt.Errorf("git rm --cached %s fallo: %s", p, out)
		}
		if err := os.Remove(filepath.Join(wt, filepath.FromSlash(p))); err != nil && !os.IsNotExist(err) {
			return res, fmt.Errorf("no pude borrar %s: %v", p, err)
		}
		res.Removed = append(res.Removed, taskRel(slug, p))
	}
	return res, nil
}

// headEntry is a path of HEAD's tree: the kind of object (blob, or commit for
// a submodule) and its id.
type headEntry struct{ tipo, objeto string }

// headEntries is every path HEAD tracks in dir (gitlinks included, without
// entering submodules), listed from its trees: a missing blob does not hide
// that HEAD has the path.
func headEntries(dir string) (map[string]headEntry, error) {
	cmd := exec.Command("git", "ls-tree", "-r", "-z", "--full-tree", "HEAD")
	cmd.Dir = dir
	raw, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-tree HEAD fallo en %s: %s", dir, gitStderr(err))
	}
	out := map[string]headEntry{}
	for _, rec := range strings.Split(string(raw), "\x00") {
		// "<modo> <tipo> <objeto>\t<ruta>"
		meta, ruta, ok := strings.Cut(rec, "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 {
			out[ruta] = headEntry{tipo: f[1], objeto: f[2]}
		}
	}
	return out, nil
}

// faltantes are the objects among ids that the repository of dir does not
// have.
func faltantes(dir string, ids []string) (map[string]bool, error) {
	falta := map[string]bool{}
	if len(ids) == 0 {
		return falta, nil
	}
	cmd := exec.Command("git", "cat-file", "--batch-check")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file --batch-check fallo en %s: %s", dir, gitStderr(err))
	}
	for _, l := range strings.Split(string(out), "\n") {
		// "<objeto> missing" for an object the repository lacks
		if id, ok := strings.CutSuffix(l, " missing"); ok {
			falta[id] = true
		}
	}
	return falta, nil
}

// gitStderr is what a git that failed said, or its exit status.
func gitStderr(err error) string {
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return strings.TrimSpace(string(ee.Stderr))
	}
	return err.Error()
}

func sameSet(a, b []string) bool {
	x, y := append([]string{}, a...), append([]string{}, b...)
	sort.Strings(x)
	sort.Strings(y)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// RunDiscard is `hoom task discard <slug> [--yes] [--json]`. Without yes it
// lists what would be discarded and fails (exit 1) without touching
// anything; with yes it discards and reports.
func RunDiscard(root, slug string, yes, asJSON bool, w io.Writer) error {
	if !yes {
		paths, err := Discardable(root, slug)
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			fmt.Fprintf(w, "hoom task discard: la tarea %s no tiene cambios que descartar\n", slug)
			return nil
		}
		fmt.Fprintf(w, "hoom task discard: la tarea %s tiene %s sin guardar fuera de .hoom/:\n", slug, cambios(len(paths)))
		for _, p := range paths {
			fmt.Fprintf(w, "  %s\n", p)
		}
		fmt.Fprintln(w, "  Accion: repeti con --yes para descartarlos (no se puede deshacer)")
		return fmt.Errorf("no se descarto nada: descartar no se puede deshacer, repeti con --yes")
	}
	res, err := Discard(root, slug, nil)
	if err != nil {
		return err
	}
	if asJSON {
		raw, err := json.MarshalIndent(res, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(w, string(raw))
		return nil
	}
	if len(res.Restored)+len(res.Removed) == 0 {
		fmt.Fprintf(w, "hoom task discard: la tarea %s no tiene cambios que descartar\n", slug)
		return nil
	}
	fmt.Fprintf(w, "hoom task discard: tarea %s: %d restaurada(s) como en HEAD, %d borrada(s)\n", slug, len(res.Restored), len(res.Removed))
	for _, p := range res.Restored {
		fmt.Fprintf(w, "  restaurada %s\n", p)
	}
	for _, p := range res.Removed {
		fmt.Fprintf(w, "  borrada    %s\n", p)
	}
	return nil
}

func cambios(n int) string {
	if n == 1 {
		return "1 cambio"
	}
	return fmt.Sprintf("%d cambios", n)
}
