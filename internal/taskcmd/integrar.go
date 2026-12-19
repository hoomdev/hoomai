package taskcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/sellado"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// IntegrarOpciones controls atomic integration after a task passes Ready.
type IntegrarOpciones struct {
	// Merge performs `git merge --no-ff hoom/<slug>` into the main checkout,
	// removes the worktree, marks the item done, seals/archives task records
	// and commits the closure/archive cleanly.
	Merge bool
	// PR pushes `hoom/<slug>` to origin, creates a GitHub PR with evidence via
	// `gh pr create`, and closes the local task via Done.
	PR bool
	// BorrarRama deletes the merged local branch `hoom/<slug>` (`git branch -d`)
	// after Merge succeeds.
	BorrarRama bool
}

// IntegrarResultado summarizes what IntegrarAtomico performed.
type IntegrarResultado struct {
	Slug          string   `json:"slug"`
	Branch        string   `json:"branch"`
	Base          string   `json:"base"`
	CommitFinal   string   `json:"commit_final,omitempty"`
	Merged        bool     `json:"merged,omitempty"`
	Archived      bool     `json:"archived,omitempty"`
	ArchiveFile   string   `json:"archive_file,omitempty"`
	SealedCount   int      `json:"sealed_count,omitempty"`
	BranchDeleted bool     `json:"branch_deleted,omitempty"`
	PRURL         string   `json:"pr_url,omitempty"`
	Notes         []string `json:"notes,omitempty"`
}

// IntegrarAtomico executes acceptance + integration atomically. Without Merge
// or PR it delegates to Done unchanged. With Merge or PR it validates all
// preconditions (Ready, clean main checkout on base, readable item, `gh` for
// PR) before mutating anything; on merge conflict it runs `git merge --abort`
// cleanly leaving both the main checkout and the worktree intact.
func IntegrarAtomico(root, slug, base string, opt IntegrarOpciones) (IntegrarResultado, error) {
	if err := checkSlug(slug); err != nil {
		return IntegrarResultado{}, err
	}
	if opt.Merge && opt.PR {
		return IntegrarResultado{}, errors.New("--merge y --pr no van juntos: elegi una sola forma de integrar")
	}
	if opt.BorrarRama && !opt.Merge {
		return IntegrarResultado{}, errors.New("--borrar-rama solo aplica con --merge")
	}
	branch := "hoom/" + slug
	res := IntegrarResultado{Slug: slug, Branch: branch, Base: base}
	if !opt.Merge && !opt.PR {
		if err := Done(root, slug, base, false); err != nil {
			return res, err
		}
		return res, nil
	}

	unlock, err := hoomfs.Lock(hoomfs.LockPath(root, "done-"+slug), 0)
	if errors.Is(err, hoomfs.ErrLocked) {
		return res, fmt.Errorf("la tarea %q ya se esta cerrando en otro proceso: espera a que termine y mira 'hoom task list'", slug)
	}
	if err != nil {
		return res, err
	}
	defer unlock()

	wt, err := runcmd.TaskDir(root, slug)
	if err != nil {
		return res, err
	}
	if err := Ready(root, slug, base); err != nil {
		return res, err
	}

	// Validate item upfront so a broken item aborts before touching git.
	itemPath := item.Path(root, slug)
	var itemData *item.Item
	if raw, rerr := os.ReadFile(itemPath); rerr == nil {
		parsed, perr := item.Parse(slug, raw)
		if perr != nil {
			return res, fmt.Errorf("el item %s es invalido: %v.\n  Accion: reparalo y repite la integracion", item.RelPath(slug), perr)
		}
		itemData = &parsed
	} else if !os.IsNotExist(rerr) {
		return res, fmt.Errorf("no pude leer el item %s: %v", item.RelPath(slug), rerr)
	}

	tip, err := run(root, "rev-parse", branch)
	if err != nil {
		return res, fmt.Errorf("no pude leer la punta de %s: %s", branch, tip)
	}
	res.CommitFinal = tip

	if opt.PR {
		return integrarPR(root, wt, slug, branch, base, itemData, res)
	}
	return integrarMerge(root, wt, slug, branch, base, itemData, opt.BorrarRama, res)
}

func integrarMerge(root, wt, slug, branch, base string, it *item.Item, borrarRama bool, res IntegrarResultado) (IntegrarResultado, error) {
	if st, err := run(root, "status", "--porcelain", "--", ".", ":!.hoom/cache"); err != nil {
		return res, fmt.Errorf("no pude consultar el estado de git del checkout principal: %s", st)
	} else if st != "" {
		return res, fmt.Errorf("el checkout principal tiene cambios sin commitear: commitea o guarda antes de usar --merge")
	}
	if cur, err := run(root, "rev-parse", "--abbrev-ref", "HEAD"); err != nil {
		return res, fmt.Errorf("no pude leer la rama actual del checkout principal: %s", cur)
	} else if base != "" && cur != base {
		return res, fmt.Errorf("el checkout principal esta en la rama %q, no en %q: cambia a %s antes de usar --merge", cur, base, base)
	}

	pendientes := lineaPendientes(root, wt, slug)
	titulo := slug
	if it != nil && strings.TrimSpace(it.Titulo) != "" {
		titulo = it.Titulo
	}
	msg := fmt.Sprintf("hoom: integrar %s (%s)", slug, titulo)
	if out, err := run(root, "merge", "--no-ff", "--no-edit", "-m", msg, branch); err != nil {
		// Cleanly roll back any half-merged state so the repo stays usable.
		_, _ = run(root, "merge", "--abort")
		return res, fmt.Errorf("conflicto al integrar %s en %s (merge abortado limpiamente): %s", branch, base, out)
	}
	res.Merged = true

	// Remove task worktree now that the branch is safely merged.
	if out, err := run(root, "worktree", "remove", wt); err != nil {
		res.Notes = append(res.Notes, fmt.Sprintf("merge hecho pero no pude quitar el worktree %s: %s", wt, out))
	}

	now := time.Now()
	if it != nil && it.HechoEn == nil {
		if _, err := item.MarkDone(root, slug, res.CommitFinal, now); err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("no pude marcar hecho en %s: %v", item.RelPath(slug), err))
		}
	}

	// Seal/archive task records now that hoom/<slug> is in root's HEAD.
	if unlockSello, err := sellado.Bloquear(root); err == nil {
		sres, serr := sellado.Sellar(root, slug, now)
		unlockSello()
		if serr != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("sin sellar: %v; despues: hoom archivar %s --si", serr, slug))
		} else if sres.Registros > 0 {
			res.Archived = true
			res.ArchiveFile = sres.Archivo
			res.SealedCount = sres.Registros
		}
	} else {
		res.Notes = append(res.Notes, fmt.Sprintf("sin sellar: %v; despues: hoom archivar %s --si", err, slug))
	}

	// Commit closure (item hecho_en + archived records) so main checkout stays clean.
	cierrePaths := []string{item.RelPath(slug), ".hoom/archivo", ".hoom/verdicts", ".hoom/reviews", ".hoom/findings"}
	var existentes []string
	for _, p := range cierrePaths {
		if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); err == nil {
			existentes = append(existentes, p)
		} else {
			// Still include tracked paths that may have been removed by sellado.
			if out, gerr := run(root, "status", "--porcelain", "--", p); gerr == nil && out != "" {
				existentes = append(existentes, p)
			}
		}
	}
	if len(existentes) > 0 {
		argsSt := append([]string{"status", "--porcelain", "--"}, existentes...)
		if st, err := run(root, argsSt...); err == nil && st != "" {
			argsAdd := append([]string{"add", "-A", "--"}, existentes...)
			if out, err := run(root, argsAdd...); err != nil {
				res.Notes = append(res.Notes, fmt.Sprintf("no pude preparar el commit de cierre: %s", out))
			} else if out, err := run(root, "commit", "-m", "hoom: cerrar y archivar "+slug); err != nil {
				res.Notes = append(res.Notes, fmt.Sprintf("no pude commitear el cierre: %s", out))
			}
		}
	}

	if borrarRama {
		if out, err := run(root, "branch", "-d", branch); err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("no pude borrar la rama %s: %s", branch, out))
		} else {
			res.BranchDeleted = true
		}
	}

	fmt.Printf("hoom: tarea %q integrada en %s (commit %s)\n", slug, base, short(res.CommitFinal))
	fmt.Println(pendientes)
	if res.Archived {
		fmt.Printf("hoom: sellados %d registros de %s en %s\n", res.SealedCount, slug, res.ArchiveFile)
	}
	if res.BranchDeleted {
		fmt.Printf("hoom: rama %s borrada\n", branch)
	}
	for _, n := range res.Notes {
		fmt.Printf("hoom: aviso: %s\n", n)
	}
	return res, nil
}

func integrarPR(root, wt, slug, branch, base string, it *item.Item, res IntegrarResultado) (IntegrarResultado, error) {
	if _, err := exec.LookPath("gh"); err != nil {
		return res, errors.New("no encontre 'gh' (GitHub CLI) en el PATH: instalalo y autentica con 'gh auth login' para usar --pr")
	}
	body := resumenEvidenciaPR(wt, slug, base, it)
	titulo := slug
	if it != nil && strings.TrimSpace(it.Titulo) != "" {
		titulo = it.Titulo
	}
	if out, err := run(root, "push", "-u", "origin", branch); err != nil {
		return res, fmt.Errorf("git push fallo para %s: %s", branch, out)
	}
	cmd := exec.Command("gh", "pr", "create", "--base", base, "--head", branch, "--title", titulo, "--body", body)
	cmd.Dir = root
	raw, err := cmd.CombinedOutput()
	out := strings.TrimSpace(string(raw))
	if err != nil {
		return res, fmt.Errorf("gh pr create fallo: %s", out)
	}
	// gh pr create prints the PR URL on its last line.
	lines := strings.Split(out, "\n")
	res.PRURL = strings.TrimSpace(lines[len(lines)-1])

	// Mark item done and remove local worktree (branch is pushed to origin).
	if it != nil && it.HechoEn == nil {
		if _, err := item.MarkDone(root, slug, res.CommitFinal, time.Now()); err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("PR creado pero no pude marcar hecho en %s: %v", item.RelPath(slug), err))
		}
	}
	if wout, err := run(root, "worktree", "remove", wt); err != nil {
		res.Notes = append(res.Notes, fmt.Sprintf("PR creado pero no pude quitar el worktree %s: %s", wt, wout))
	}
	fmt.Printf("hoom: tarea %q publicada en PR: %s\n", slug, res.PRURL)
	return res, nil
}

func resumenEvidenciaPR(wt, slug, base string, it *item.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Resumen de evidencia hoomAI\n\n")
	fmt.Fprintf(&b, "- **Tarjeta:** `%s`\n", slug)
	if it != nil && it.Tipo != "" {
		fmt.Fprintf(&b, "- **Tipo / Riesgo:** `%s` / `%s`\n", it.Tipo, it.Riesgo)
	}
	if all, err := verdict.LoadAll(wt); err == nil {
		if last := verdict.LatestComplete(all); last != nil {
			fmt.Fprintf(&b, "- **Veredicto:** `%s` (%s)\n", last.ID, strings.ToUpper(last.Verdict))
			if last.Git.ChangeFingerprint != "" {
				fmt.Fprintf(&b, "- **Huella del cambio:** `%s`\n", last.Git.ChangeFingerprint)
			}
			if last.Spec != "" {
				fmt.Fprintf(&b, "- **Spec:** `%s`\n", last.Spec)
			}
		}
	}
	if rev := ultimaReviewResumen(wt, slug); rev != "" {
		fmt.Fprintf(&b, "- **Review:** %s\n", rev)
	}
	if base != "" {
		fmt.Fprintf(&b, "- **Base:** `%s`\n", base)
	}
	return b.String()
}

func ultimaReviewResumen(wt, slug string) string {
	dir := filepath.Join(wt, ".hoom", "reviews")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for i := len(entries) - 1; i >= 0; i-- {
		name := entries[i].Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var r struct {
			ID       string   `json:"id"`
			Task     string   `json:"task"`
			Provider string   `json:"provider"`
			Lenses   []string `json:"lenses"`
		}
		if json.Unmarshal(raw, &r) == nil && r.Task == slug && r.ID != "" {
			return fmt.Sprintf("`%s` (%s, lentes: %s)", r.ID, r.Provider, strings.Join(r.Lenses, ", "))
		}
	}
	return ""
}
