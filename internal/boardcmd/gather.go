package boardcmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/entorno"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/live"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/spec"
	"github.com/hoomdev/hoomai/internal/taskcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// Gather reads the evidence of one item. Read-only: it creates and modifies
// nothing, and the only commands it runs are git reads.
func Gather(root, base, blockOn string, it item.Item, now time.Time) Evidence {
	return newGatherer(root, base, blockOn, now).gather(it)
}

// Build derives the card of every valid item of root: the eight columns
// always, in order, and the warnings of the items that could not be read.
func Build(root, base, blockOn string, now time.Time) (Board, error) {
	return build(newGatherer(root, base, blockOn, now))
}

// build is Build over a gatherer the caller keeps: the doctor reads what
// the board read, and what it could not.
func build(g *gatherer) (Board, error) {
	root := g.root
	items, warnings, err := item.List(root)
	if err != nil {
		return Board{}, err
	}
	b := Board{Columns: make([]BoardColumn, 0, len(Columns)), Warnings: append([]string{}, warnings...)}
	for _, col := range Columns {
		b.Columns = append(b.Columns, BoardColumn{ID: col.ID, Name: col.Name, Human: col.Human, Cards: []Card{}})
	}
	for _, it := range items {
		c := Derive(g.gather(it))
		for i := range b.Columns {
			if b.Columns[i].ID == c.Column {
				b.Columns[i].Cards = append(b.Columns[i].Cards, c)
			}
		}
	}
	resolverDependencias(&b)
	// every source of the project is read even without cards: a board that
	// never looked cannot say it could not (finding d0d331)
	g.sondearFuentes(root)
	// what the board could not read goes where a person sees it, like the
	// items it could not read
	dirs := make([]string, 0, len(g.trees))
	for d := range g.trees {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	for _, d := range dirs {
		for _, w := range g.trees[d].findingWarnings {
			b.Warnings = append(b.Warnings, g.prefijo(d)+textoSeguro(w))
		}
	}
	// the sources it could not read, once: an unreadable findings
	// directory is already among the findings' warnings above. A set, not
	// a search per falla: a degraded tree can report thousands (findings
	// 83b100, 68b1e2)
	ya := make(map[string]bool, len(b.Warnings))
	for _, w := range b.Warnings {
		ya[w] = true
	}
	for _, f := range g.fallas {
		if !ya[f] {
			ya[f] = true
			b.Warnings = append(b.Warnings, f)
		}
	}
	b.Pelota = pelotaBoard(b)
	return b, nil
}

// CardFor derives the card of one item.
//
// The card's item takes riesgo, auto and presupuesto_usd from the item of
// the project's main checkout when it has one, and from the item of root
// otherwise (autonomia-entre-firmas: `auto` and `presupuesto_usd` are read
// like the riesgo, item.ArbolDelRiesgo), so a `hoom item set` the pilot has
// not saved counts at once from the task's worktree too.
func CardFor(root, base, blockOn, slug string, now time.Time) (Card, error) {
	it, err := loadItem(root, slug)
	if err != nil {
		return Card{}, err
	}
	g := newGatherer(root, base, blockOn, now)
	c := Derive(g.gather(it))
	c.Dependencias = dependenciasDeCard(g, it)
	return c, nil
}

// resolverDependencias fills Card.Dependencias for every card in b that
// declares depende_de, purely in memory from which slugs reached ColHecho.
func resolverDependencias(b *Board) {
	hechas := map[string]bool{}
	for _, col := range b.Columns {
		if col.ID != ColHecho {
			continue
		}
		for _, c := range col.Cards {
			hechas[c.Slug] = true
		}
	}
	for i := range b.Columns {
		for j := range b.Columns[i].Cards {
			c := &b.Columns[i].Cards[j]
			if len(c.Item.DependeDe) == 0 {
				continue
			}
			faltan := []string{}
			for _, dep := range c.Item.DependeDe {
				if !hechas[dep] {
					faltan = append(faltan, dep)
				}
			}
			c.Dependencias = &Dependencias{
				Todas:  append([]string{}, c.Item.DependeDe...),
				Faltan: faltan,
				Lista:  len(faltan) == 0,
			}
		}
	}
}

// dependenciasDeCard computes Dependencias for a single CardFor lookup without
// recursing into transitive dependencies (a dependency only needs to know if
// it reached ColHecho).
func dependenciasDeCard(g *gatherer, it item.Item) *Dependencias {
	if len(it.DependeDe) == 0 {
		return nil
	}
	faltan := []string{}
	for _, dep := range it.DependeDe {
		dit, err := item.Load(g.root, dep)
		if err != nil {
			faltan = append(faltan, dep)
			continue
		}
		if dit.HechoEn != nil {
			continue
		}
		if dit.Historico != "" {
			if Derive(g.gather(dit)).Column == ColHecho {
				continue
			}
		}
		faltan = append(faltan, dep)
	}
	return &Dependencias{
		Todas:  append([]string{}, it.DependeDe...),
		Faltan: faltan,
		Lista:  len(faltan) == 0,
	}
}

// loadItem is how the board says an item cannot be shown: one message for
// the terminal and the Studio. A missing or invalid item is the item's
// answer; a file that exists and could not be read keeps its *fs.PathError
// (errors.As) because that one is the reader failing.
func loadItem(root, slug string) (item.Item, error) {
	it, err := item.Load(root, slug)
	if os.IsNotExist(err) {
		return item.Item{}, fmt.Errorf("no existe el item %q (%s). Accion: crealo con 'hoom item add \"<titulo>\" --slug %s'", slug, item.RelPath(slug), slug)
	}
	var read *fs.PathError
	if errors.As(err, &read) {
		return item.Item{}, fmt.Errorf("no se pudo leer el item %s: %w", item.RelPath(slug), err)
	}
	if err != nil {
		return item.Item{}, fmt.Errorf("el item %s es invalido: %v", item.RelPath(slug), err)
	}
	return it, nil
}

// gatherer reads each evidence tree ONCE: every card of the current tree
// shares its verdicts, findings, reviews, status and fingerprint.
type gatherer struct {
	root, base, blockOn string
	now                 time.Time
	trees               map[string]*tree
	envelopes           map[string][]envelope.Record
	metas               map[string][]runcmd.Meta
	providers           []providers.Info // detected once per Build
	detected            bool
	riesgos             map[string]string // the items' riesgo by slug, read once (historic cards)
	ilegibles           map[string]string // the items whose riesgo cannot be read, with it
	// fallas: what it could not read, each one once — a directory of
	// envelopes, runs, verdicts, findings or reviews that could not be
	// listed, a file in it that could not be read, or a piece of evidence
	// that is not a valid record. The board shows them; the doctor fails on
	// them, since it would vouch for what it did not look at (findings
	// d0d331, a2b180). The one place they are kept: every tree reports into
	// it (tree.informar).
	fallas []string
	// vistas: the fallas already kept, so recording one is constant time
	// however many a degraded tree reports (findings 83b100, 68b1e2)
	vistas map[string]bool
	// defaults: the roles' launch values of the PROJECT's hoom.yaml (never a
	// card branch's), read once per gatherer
	defaults     map[string]manifest.RoleDefaults
	defaultsRead bool
	// proyecto: agents:, review: and spec: of the PROJECT's hoom.yaml
	// (manifest.LoadRoles), read once; nil when it does not load
	proyecto     *manifest.Manifest
	proyectoErr  error
	proyectoRead bool
	// tope: the cap on the rounds of findings of the PROJECT's hoom.yaml
	// (ciclo-lo-decide-hoom), read once per gatherer
	tope     int
	topeRead bool
	// principal: the main checkout of root when it is another tree ("" when
	// root is the main checkout or there is none), read once
	// (autonomia-entre-firmas)
	principal     string
	principalRead bool
	// clasificador: the classifier of the PROJECT's hoom.yaml (its rutas and
	// the test-writer's territory: riesgo-efectivo-y-tamano), read once; nil
	// when it does not load, which the board reports
	clasificador     *riesgo.Clasificador
	clasificadorRead bool
	// localReview: machine-local reviewer preferences from .hoom/local.yaml
	localReview     *entorno.ReviewLocal
	localReviewRead bool
}

// clasificadorDelProyecto is the classifier of the project's hoom.yaml
// (finding.ClasificadorDelProyecto), read once per gatherer. One that does
// not load is a falla of the board, and the cards are measured with the
// classifier of a project without hoom.yaml (nil).
func (g *gatherer) clasificadorDelProyecto() *riesgo.Clasificador {
	if g.clasificadorRead {
		return g.clasificador
	}
	g.clasificadorRead = true
	cl, err := finding.ClasificadorDelProyecto(g.root)
	if err != nil {
		g.fallar(fmt.Sprintf("no pude leer las rutas de %s: %v", manifest.FileName, err))
		return nil
	}
	g.clasificador = &cl
	return g.clasificador
}

// principalDe is the main checkout of g.root when root is another tree (a
// task's worktree), "" otherwise. Read once per gatherer.
func (g *gatherer) principalDe() string {
	if g.principalRead {
		return g.principal
	}
	g.principalRead = true
	p, ok := gitx.CheckoutPrincipal(g.root)
	if !ok {
		return ""
	}
	ra, errA := filepath.EvalSymlinks(p)
	rb, errB := filepath.EvalSymlinks(g.root)
	if errA == nil && errB == nil && ra == rb || filepath.Clean(p) == filepath.Clean(g.root) {
		return ""
	}
	g.principal = p
	return p
}

// pilotoDelPrincipal takes auto and presupuesto_usd of the card from the
// main checkout's item when it has one, like the riesgo
// (autonomia-entre-firmas): a `hoom item set` there counts at once from a
// task's worktree. One that is there and cannot be read turns the pilot
// off: what hoom cannot read does not run alone.
func (g *gatherer) pilotoDelPrincipal(it *item.Item) {
	p := g.principalDe()
	if p == "" {
		return
	}
	if _, err := os.Lstat(item.Path(p, it.Slug)); os.IsNotExist(err) {
		return
	}
	pi, err := item.Load(p, it.Slug)
	if err != nil {
		it.Auto = ""
		it.ReviewerProvider, it.ReviewerModel = "", ""
		return
	}
	it.Auto, it.PresupuestoUSD = pi.Auto, pi.PresupuestoUSD
	it.ReviewerProvider, it.ReviewerModel = pi.ReviewerProvider, pi.ReviewerModel
}

func (g *gatherer) localReviewPref() *entorno.ReviewLocal {
	if !g.localReviewRead {
		g.localReviewRead = true
		g.localReview, _ = entorno.LeerReview(g.root)
	}
	return g.localReview
}

// reviewSameProviderAllowed reports whether project hoom.yaml or machine-local
// .hoom/local.yaml explicitly authorizes isolated same-provider review.
func (g *gatherer) reviewSameProviderAllowed() bool {
	m, err := g.delProyecto()
	if err == nil && m != nil && m.Review != nil && m.Review.SameProvider != nil {
		return *m.Review.SameProvider
	}
	if loc := g.localReviewPref(); loc != nil && loc.SameProvider != nil {
		return *loc.SameProvider
	}
	return false
}

// roleDefaults reads agents: and review: of the project's hoom.yaml once.
// One it cannot read is said once, and the cards propose today's values.
func (g *gatherer) roleDefaults() map[string]manifest.RoleDefaults {
	if g.defaultsRead {
		return g.defaults
	}
	g.defaultsRead = true
	m, err := g.delProyecto()
	if err != nil {
		g.fallar("no se pudieron leer los valores por rol de " + manifest.FileName + ": " + err.Error())
		return nil
	}
	out := map[string]manifest.RoleDefaults{}
	for role := range m.Agents {
		out[role] = m.RoleDefaults(role)
	}
	if m.Review != nil {
		out["reviewer"] = m.RoleDefaults("reviewer")
	}
	if loc := g.localReviewPref(); loc != nil {
		rd := out["reviewer"]
		if rd.Provider == "" && loc.Provider != "" {
			rd.Provider = loc.Provider
		}
		if rd.Model == "" && loc.Model != "" {
			rd.Model = loc.Model
		}
		if rd.Provider != "" || rd.Model != "" || rd.Effort != "" || rd.Timeout > 0 {
			out["reviewer"] = rd
		}
	}
	g.defaults = out
	return out
}

// delProyecto is manifest.LoadRoles of g.root, read once per gatherer: the
// launch values and the topes of the spec of the PROJECT, never a card
// branch's.
func (g *gatherer) delProyecto() (*manifest.Manifest, error) {
	if !g.proyectoRead {
		g.proyectoRead = true
		g.proyecto, g.proyectoErr = manifest.LoadRoles(g.root)
	}
	return g.proyecto, g.proyectoErr
}

// lineasDelTope are the lines of spec_lint for a spec without a current
// approval that passes its tope (proporcion-por-riesgo): the card's riesgo
// and tope as approval.CalibreDe reads them (the main checkout's item
// first), the topes of the project's hoom.yaml. nil when it is within its
// tope, approved, or cannot be measured.
func (g *gatherer) lineasDelTope(dir, specAbs string) []string {
	m, err := g.delProyecto()
	if err != nil {
		m = nil // the defaults; roleDefaults already says it does not load
	}
	cal := approval.CalibreDe(m, dir, specAbs)
	med, err := spec.Medir(specAbs)
	if err != nil {
		return nil
	}
	return spec.LineasDelTope(med, cal)
}

// topeDeRondas is manifest.Manifest.FindingsMaxRondas of the hoom.yaml of
// g.root, the one block_on comes from: findings.max_rondas, or the default
// with autonomia.rondas_de_hallazgos (ciclo-lo-decide-hoom). Read once. A
// file it cannot read gives 0, the default: whoever built the board already
// loaded that hoom.yaml and said what is wrong with it.
func (g *gatherer) topeDeRondas() int {
	if g.topeRead {
		return g.tope
	}
	g.topeRead = true
	raw, err := os.ReadFile(filepath.Join(g.root, manifest.FileName))
	if err != nil {
		return 0
	}
	pol, err := manifest.ParseFindings(raw)
	if err != nil {
		return 0
	}
	roles, err := manifest.LoadRoles(g.root)
	if err != nil {
		return 0
	}
	g.tope = (&manifest.Manifest{Findings: pol, Autonomia: roles.Autonomia}).FindingsMaxRondas()
	return g.tope
}

// fallar records a source the gatherer could not read, once. The message
// names files of the evidence, which git lets carry control and direction
// characters: it is kept escaped (textoSeguro), as the board and the doctor print
// it (finding feeb49).
func (g *gatherer) fallar(msg string) {
	msg = textoSeguro(msg)
	if g.vistas[msg] {
		return
	}
	if g.vistas == nil {
		g.vistas = map[string]bool{}
	}
	g.vistas[msg] = true
	g.fallas = append(g.fallas, msg)
}

// prefijo names an evidence tree in a message: nothing for the project, its
// relative path for a task's worktree.
func (g *gatherer) prefijo(dir string) string {
	if rel, err := filepath.Rel(g.root, dir); err == nil && rel != "." {
		return filepath.ToSlash(rel) + ": "
	}
	return ""
}

// sondearFuentes reads every evidence source of dir once (envelopes, runs,
// verdicts, findings, reviews), so a source that cannot be listed is known
// whether or not a card needed it.
func (g *gatherer) sondearFuentes(dir string) {
	g.envelopesOf(dir)
	g.metasOf(dir)
	t := g.tree(dir)
	t.allVerdicts()
	t.allFindings(g.base)
	t.allReviews()
}

// tree is what one evidence directory holds, read lazily.
type tree struct {
	dir      string
	verdicts []*verdict.Verdict
	findings []finding.Item
	// findingWarnings: what finding.List could not read; unreadable are the
	// findings among them whose state nobody knows (see UnreadableFindings)
	findingWarnings []string
	unreadable      []string
	subidas         map[string]finding.Subida // the valid raises of the tree
	archivados      map[string]string         // Evidence.Archivados of the tree
	reviews         []reviewcmd.Record
	head            string   // HEAD's sha, resolved once; "" = git could not
	base            string   // the base's sha, resolved once; "" = git could not
	status          []string // uncommitted paths, relative to dir
	sinComm         []string // uncommitted with task files expanded, computed once
	fingerprint     string
	changed         []string // the candidate's files (gitx.Snapshot)
	archivos        []string // changed plus the committed deletions (archivosConBorrados)
	archivosErr     error    // why git could not say archivos
	tokens          spec.TokenIndex
	tokensErr       error
	signer          string
	read            map[string]bool
	// informar reports what this tree could not read to its gatherer, named
	// with the tree's prefix
	informar func(string)
}

func newGatherer(root, base, blockOn string, now time.Time) *gatherer {
	return &gatherer{root: root, base: base, blockOn: blockOn, now: now,
		trees: map[string]*tree{}, envelopes: map[string][]envelope.Record{}, metas: map[string][]runcmd.Meta{}}
}

func (g *gatherer) tree(dir string) *tree {
	t, ok := g.trees[dir]
	if !ok {
		t = &tree{dir: dir, read: map[string]bool{}}
		t.informar = func(msg string) { g.fallar(g.prefijo(dir) + msg) }
		g.trees[dir] = t
	}
	return t
}

func (t *tree) once(what string, f func()) {
	if !t.read[what] {
		t.read[what] = true
		f()
	}
}

// veredictoDelSobre is the verdict the newest closed envelope of es emitted
// (in the pilot's order: by StartedAt, then by ID), read from the evidence
// tree t and then from the root's, partial ones included; nil when that
// envelope emitted none, it cannot be read, or none is closed.
func (g *gatherer) veredictoDelSobre(es []EnvelopeState, t *tree) *verdict.Verdict {
	last := ultimoCerrado(es)
	if last == nil || last.VerdictID == "" {
		return nil
	}
	for _, tr := range []*tree{t, g.tree(g.root)} {
		for _, v := range tr.allVerdicts() {
			if v.ID == last.VerdictID {
				return v
			}
		}
	}
	return nil
}

func (t *tree) allVerdicts() []*verdict.Verdict {
	t.once("verdicts", func() {
		var warnings []string
		var err error
		t.verdicts, warnings, err = verdict.LoadAllWithWarnings(t.dir)
		if err != nil {
			t.informar("no se pudieron leer los veredictos: " + err.Error())
		}
		// a verdict is evidence: one it could not read or parse is one it
		// cannot vouch for
		for _, w := range warnings {
			t.informar(w)
		}
	})
	return t.verdicts
}

func (t *tree) allFindings(base string) []finding.Item {
	t.once("findings", func() {
		items, ilegibles, warnings, subidas, err := finding.ListConSubidas(t.dir, base, false)
		t.findings, t.findingWarnings, t.unreadable, t.subidas = items, warnings, ilegibles, subidas
		if err != nil {
			t.findingWarnings = append(t.findingWarnings, "no se pudieron leer los hallazgos: "+err.Error())
			t.unreadable = append(t.unreadable, err.Error())
			t.informar("no se pudieron leer los hallazgos: " + err.Error())
		}
		for _, b := range ilegibles {
			t.informar("hallazgo ilegible " + b)
		}
	})
	return t.findings
}

func (t *tree) allReviews() []reviewcmd.Record {
	t.once("reviews", func() {
		var warnings []string
		var err error
		t.reviews, warnings, err = reviewcmd.RecordsErr(t.dir)
		if err != nil {
			t.informar("no se pudieron leer las reviews: " + err.Error())
		}
		for _, w := range warnings {
			t.informar(w)
		}
	})
	return t.reviews
}

func (t *tree) headSHA() string {
	t.once("head", func() { t.head, _ = gitx.Head(t.dir) })
	return t.head
}

// baseSHA is the sha the base names in this tree, resolved once per board.
func (t *tree) baseSHA(base string) string {
	t.once("base", func() { t.base, _, _ = gitx.ResolverCommit(t.dir, base) })
	return t.base
}

// colas caches review tails for the whole process by (tree, base, hasta,
// HEAD), all four resolved shas: commits never change, so neither does the
// answer, and the Studio asks for the board every second. The base goes by
// its sha, not its name: a base that moves can change the merge-base the
// tail takes out (or come to contain HEAD), so it is another key (finding
// 791394). Failures are not cached: git may be fine next time.
var colas = struct {
	sync.Mutex
	m map[[4]string]ReviewTail
}{m: map[[4]string]ReviewTail{}}

// colasMax bounds the cache; past it, it starts over.
const colasMax = 4096

// tail is what changed in the tree after hasta, without what the base
// brought when the branch integrated it afterwards, or nil when git cannot
// place it (the review then does not cover anything).
func (t *tree) tail(base, hasta string) *ReviewTail {
	head, baseSHA := t.headSHA(), t.baseSHA(base)
	if head == "" || baseSHA == "" {
		return nil
	}
	key := [4]string{t.dir, baseSHA, hasta, head}
	colas.Lock()
	rt, ok := colas.m[key]
	colas.Unlock()
	if ok {
		return &rt
	}
	anc, cod, err := reviewcmd.CambioDespues(t.dir, baseSHA, hasta, head)
	if err != nil {
		return nil
	}
	rt = ReviewTail{Ancestro: anc, Codigo: cod}
	colas.Lock()
	if len(colas.m) >= colasMax {
		colas.m = map[[4]string]ReviewTail{}
	}
	colas.m[key] = rt
	colas.Unlock()
	return &rt
}

// cerrada says whether the card is closed: it has hecho_en, or it is a card
// from before the cabin that its evidence holds. A closed card computes no
// review tails, so it launches no git for its reviews and its review_id is ""
// (lo-cerrado-no-cuesta, P2).
func cerrada(ev Evidence) bool {
	return ev.Item.HechoEn != nil || (ev.Item.Historico != "" && ev.HistoricaSostenida)
}

// colasDe reads the tails the board needs, newest first: those of the
// records a delta could continue (reviewcmd.Encadenable), which include every
// record that could cover the card, stopping at the first that covers it.
// The newest one still in HEAD's history is the one --delta would continue.
// Records that could never count cost no git.
func colasDe(t *tree, base string, ev Evidence) map[string]ReviewTail {
	green := map[string]bool{}
	for _, id := range ev.GreenVerdicts {
		green[id] = true
	}
	byID := map[string]reviewcmd.Record{}
	for _, r := range ev.Reviews {
		byID[r.ID] = r
	}
	var out map[string]ReviewTail
	for i := len(ev.Reviews) - 1; i >= 0; i-- {
		r := ev.Reviews[i]
		if !reviewcmd.Encadenable(r) {
			continue
		}
		rt := t.tail(base, r.Hasta)
		if rt == nil {
			continue
		}
		if out == nil {
			out = map[string]ReviewTail{}
		}
		out[r.ID] = *rt
		if rt.Ancestro && !rt.Codigo && green[r.VerdictID] && cadenaValida(ev, r, byID, ev.Item.Slug, efectivoEv(ev)) {
			break
		}
	}
	return out
}

func (t *tree) uncommitted() []string {
	t.once("status", func() { t.status = porcelain(t.dir) })
	return t.status
}

// tokenIndex is ONE pass over the tree's test files, shared by every card of
// the tree: the board is recomputed every second while the Studio shows it.
func (t *tree) tokenIndex() (spec.TokenIndex, error) {
	t.once("tokens", func() { t.tokens, t.tokensErr = spec.IndexTokens(t.dir) })
	return t.tokens, t.tokensErr
}

// identity is who an approval signed in this tree would name.
func (t *tree) identity() string {
	t.once("signer", func() { t.signer = gitx.Identity(t.dir) })
	return t.signer
}

// installed is what the providers of this machine can do, detected once.
func (g *gatherer) installed() []providers.Info {
	if !g.detected {
		g.detected = true
		g.providers = providers.Detect()
	}
	return g.providers
}

func (t *tree) currentFingerprint(base string) string {
	t.snapshot(base)
	return t.fingerprint
}

// candidate is the tree's change candidate: the files the fingerprint covers.
func (t *tree) candidate(base string) []string {
	t.snapshot(base)
	return t.changed
}

// archivosConBorrados are the files of the tree's change, deletions
// included (gitx.ArchivosConBorrados), read once; the error of
// gitx.LineasDelCambio when git cannot say them, which the card reads as
// files it does not know, never as an empty change (finding a4379f).
func (t *tree) archivosConBorrados(base string) ([]string, error) {
	t.once("archivos", func() {
		lineas, err := gitx.LineasDelCambio(t.dir, base)
		if err != nil {
			t.archivosErr = err
			return
		}
		t.archivos = gitx.ArchivosConBorrados(t.candidate(base), lineas)
	})
	return t.archivos, t.archivosErr
}

func (t *tree) snapshot(base string) {
	t.once("fingerprint", func() {
		info := gitx.Snapshot(t.dir, base)
		t.fingerprint, t.changed = info.ChangeFingerprint, info.ChangedFiles
	})
}

// certifies reports whether some complete verdict of the tree has fp.
func (t *tree) certifies(fp string) bool {
	if fp == "" {
		return false
	}
	for _, v := range t.allVerdicts() {
		if !v.IsPartial() && v.Git.ChangeFingerprint == fp {
			return true
		}
	}
	return false
}

func (g *gatherer) gather(it item.Item) Evidence {
	ev, _, _ := g.gatherIn(it)
	return ev
}

// gatherIn is gather plus where it read: the evidence directory and its tree,
// which the detail needs to read the rest of the card.
func (g *gatherer) gatherIn(it item.Item) (Evidence, string, *tree) {
	s := it.Slug
	// the riesgo the card declares is the main checkout's item, when it
	// has one (item.RiesgoDe): the same the gate and the review read
	if r, ok := g.riesgosDe()[s]; ok {
		it.Riesgo = r
	}
	g.pilotoDelPrincipal(&it)
	ilegible := g.ilegibles[s]
	if ilegible == "" {
		ilegible = g.ilegibles["*"]
	}
	if ilegible != "" {
		// the main checkout's item cannot be read: the card does not take
		// the tree's riesgo, it fails closed to the strictest (finding 3e88e6)
		it.Riesgo = riesgo.Alto
	}
	umbral := reviewcmd.UmbralLineas
	if m, err := g.delProyecto(); err == nil && m != nil {
		umbral = m.Review.UmbralProductoOrDefault()
	}
	ev := Evidence{Item: it, Now: g.now, Source: SourceArbol, Dir: ".",
		SpecPath: ".hoom/specs/" + s + ".md", BlockOn: g.blockOn, RiesgoIlegible: ilegible,
		Clasificador:   g.clasificadorDelProyecto(),
		TopeDeRondas:   g.topeDeRondas(),
		UmbralProducto: umbral}
	if ev.BlockOn == "" {
		ev.BlockOn = "high"
	}
	dir := g.root
	if wt, err := runcmd.TaskDir(g.root, s); err == nil && s != "" {
		dir, ev.Source, ev.Worktree = wt, SourceWorktree, true
		ev.Dir = ".hoom/worktrees/" + s
	} else if errors.Is(err, gitx.ErrSinComprobar) || errors.Is(err, runcmd.ErrOtraRama) {
		ev.WorktreeInusable = err.Error()
	}
	t := g.tree(dir)
	specAbs := filepath.Join(dir, filepath.FromSlash(ev.SpecPath))

	// spec, lint, trace by token (verifica commands never run here) and the
	// approval of its current content
	if st, err := os.Stat(specAbs); err == nil && !st.IsDir() {
		ev.SpecExists = true
		ids, cmds, issues, err := spec.Lint(specAbs)
		switch {
		case err != nil:
			ev.LintIssues = []string{"no se pudo leer el spec: " + err.Error()}
		case len(issues) > 0:
			ev.LintIssues = issues
			ev.Criteria = ids
		default:
			ev.Criteria = ids
			var needTest []string
			for _, id := range ids {
				if len(cmds[id]) == 0 {
					needTest = append(needTest, id)
				} else {
					ev.ByCommand = append(ev.ByCommand, id)
				}
			}
			missing := needTest // sin poder leer los tests, nada esta trazado
			if len(needTest) > 0 {
				if idx, terr := t.tokenIndex(); terr == nil {
					missing = idx.Missing(needTest)
				}
			}
			ev.Untraced = missing
		}
		if state, _, err := approval.Status(dir, specAbs); err == nil {
			ev.Approval = state
		} else {
			ev.Approval = approval.StatusNotApproved
		}
		// proporcion-por-riesgo: a spec without a current approval that
		// passes its tope goes to the arquitecto like a lint issue, after
		// today's issues
		if err == nil && ev.Approval != approval.StatusApproved {
			ev.LintIssues = append(ev.LintIssues, g.lineasDelTope(dir, specAbs)...)
		}
	}
	if doc, ok, perr := preguntas.Load(dir, s); ok && perr == nil {
		d := doc
		ev.Preguntas = &d
	}

	// the card's verdicts: complete, bound to its spec
	var cardVerdicts []*verdict.Verdict
	for _, v := range t.allVerdicts() {
		if specMatches(v.Spec, dir, ev.SpecPath) {
			cardVerdicts = append(cardVerdicts, v)
		}
	}
	for _, v := range cardVerdicts {
		if v.IsPartial() {
			continue
		}
		ev.Verdict = v // oldest first: the last one is the newest
		if v.Verdict == "green" {
			ev.GreenVerdicts = append(ev.GreenVerdicts, v.ID)
		}
	}
	if ev.Verdict != nil || ev.Worktree {
		// el doctor necesita la huella del espacio de trabajo aunque no haya
		// veredicto; Fingerprint (C1) sigue vacio sin veredicto
		ev.TreeFingerprint = t.currentFingerprint(g.base)
		ev.Certified = t.certifies(ev.TreeFingerprint)
	}
	if ev.Verdict != nil {
		ev.Fingerprint = ev.TreeFingerprint
	}
	if v := ev.Verdict; v != nil && ev.Fingerprint != "" && v.Git.ChangeFingerprint == ev.Fingerprint &&
		reviewcmd.SoloDocs(v.Git.ChangedFiles) {
		// the verdict's changed_files leave out what the branch deleted in a
		// commit: a change that only deletes a risk path is not empty
		archivos, err := t.archivosConBorrados(g.base)
		ev.ArchivosDelCambio, ev.ArchivosDesconocidos = archivos, err != nil
	}
	if ev.Worktree {
		ev.TreeChanges = nonNil(t.candidate(g.base))
	}

	for _, r := range t.allReviews() {
		if r.Task == s {
			ev.Reviews = append(ev.Reviews, r)
		}
	}
	// a card from before the cabin: whether its historico still holds it,
	// known before its tails, which a closed card does not read
	g.sostenHistorica(&ev, dir)
	if !cerrada(ev) {
		ev.ReviewTails = colasDe(t, g.base, ev)
	}
	var cardFindings []finding.Item
	for _, f := range t.allFindings(g.base) {
		if f.Task != s {
			continue
		}
		cardFindings = append(cardFindings, f)
		if f.Status == finding.StatusOpen {
			ev.Findings = append(ev.Findings, f)
		}
	}
	ev.UnreadableFindings = t.unreadable
	ev.Subidas = t.subidas

	if ev.Worktree {
		if err := taskcmd.Ready(g.root, s, g.base); err != nil {
			ev.ReadyErr = err.Error()
			var re *taskcmd.ReadyError
			if errors.As(err, &re) {
				ev.ReadyKind = re.Kind
			}
		}
	}
	ev.Uncommitted = g.uncommitted(ev, t, dir, cardVerdicts, cardFindings)
	ev.Archivados = t.soloArchivados()
	ev.Envelopes, ev.Runs = g.telemetry(s, dir)
	ev.VeredictoDelSobre = g.veredictoDelSobre(ev.Envelopes, t)
	ev.Providers = g.installed()
	ev.Defaults = g.roleDefaults()
	ev.ReviewSameProvider = g.reviewSameProviderAllowed()
	ev.Signer = t.identity()
	return ev, dir, t
}

// uncommitted lists the card's evidence that is not in Git yet, relative to
// root. In the task's worktree everything counts (it is the card's tree, and
// it is what `task done` demands); in the shared tree only the card's own
// paths do.
func (g *gatherer) uncommitted(ev Evidence, t *tree, dir string, verdicts []*verdict.Verdict, findings []finding.Item) []string {
	out := []string{}
	s := ev.Item.Slug
	rootItem := item.RelPath(s)
	if ev.Worktree {
		for _, p := range t.sinCommitear() {
			out = append(out, archivo.EnDir(ev.Dir, p))
		}
		for _, p := range g.tree(g.root).uncommitted() {
			if p == rootItem {
				out = append(out, p)
			}
		}
		ordenarPorRuta(out)
		return out
	}
	own := map[string]bool{rootItem: true, ev.SpecPath: true}
	for _, v := range verdicts {
		own[".hoom/verdicts/"+v.ID+".json"] = true
	}
	for _, f := range findings {
		own[".hoom/findings/"+f.ID+".json"] = true
		own[".hoom/findings/"+f.ID+".res.json"] = true
	}
	for _, r := range ev.Reviews {
		own[".hoom/"+reviewcmd.RecordsDir+"/"+r.ID+".json"] = true
	}
	for _, p := range t.sinCommitear() {
		if r := archivo.RutaMostrada(p); own[r] || strings.HasPrefix(r, ".hoom/approvals/"+s+"_") {
			out = append(out, p)
		}
	}
	ordenarPorRuta(out)
	return out
}

// sinCommitear is uncommitted with the task files read as their records
// (lo-archivado-se-lee): a task file not in Git yet stands for each record
// it holds that only exists archived, shown `<archivo>:<linea> (<ruta>)`,
// and a loose record deleted because a task file holds it was moved, not
// lost: it is not listed. Computed once per evidence tree, with HEAD checks
// batched in one git cat-file --batch (lo-archivado-se-lee-una-vez).
func (t *tree) sinCommitear() []string {
	t.once("sinCommitear", func() {
		t.sinComm = t.calcularSinCommitear()
	})
	return t.sinComm
}

func (t *tree) calcularSinCommitear() []string {
	var arch *archivo.Archivados
	type candidato struct {
		arch      string
		ruta      string
		mostrado  string
		contenido []byte
		sano      bool
	}
	type itemSalida struct {
		directo string
		cand    *candidato
	}
	var items []itemSalida
	var pedir []string
	pedido := map[string]bool{}
	pedirUnaVez := func(p string) {
		if !pedido[p] {
			pedido[p] = true
			pedir = append(pedir, p)
		}
	}

	for _, p := range t.uncommitted() {
		if arch == nil && (archivo.EsDeArchivo(p) || esRegistro(p)) {
			arch = archivo.Leer(t.dir)
		}
		switch {
		case archivo.EsDeArchivo(p):
			for _, u := range arch.DeArchivo(p) {
				m := arch.Mostrar(t.dir, u.Ruta)
				if m == u.Ruta || !strings.HasPrefix(m, u.Ref+" ") {
					continue
				}
				c := &candidato{arch: p, ruta: u.Ruta, mostrado: m}
				if carpeta, nombre, ok := archivo.RutaValida(u.Ruta); ok && arch.Tiene(carpeta, nombre) {
					if e, _ := arch.Resolver(carpeta, nombre, nil, 256<<20); e.Err == nil {
						c.contenido = e.Contenido
						c.sano = true
						pedirUnaVez(u.Ruta)
						pedirUnaVez(p)
					}
				}
				items = append(items, itemSalida{cand: c})
			}
		case esRegistro(p) && arch.Mostrar(t.dir, p) != p:
			// moved to a task file
		default:
			items = append(items, itemSalida{directo: p})
		}
	}

	var headBlobs map[string][]byte
	if len(pedir) > 0 {
		if blobs, err := gitx.BytesEnHead(t.dir, pedir); err == nil {
			headBlobs = blobs
		}
	}

	lineasHead := map[string]map[string][][]byte{}
	enArchivoHead := func(archPath, ruta string, contenido []byte) bool {
		porRuta, ok := lineasHead[archPath]
		if !ok {
			porRuta = map[string][][]byte{}
			if blob, existe := headBlobs[archPath]; existe {
				regs, _ := archivo.LeerLineas(blob)
				for _, l := range regs {
					if l.Sano {
						porRuta[l.Ruta] = append(porRuta[l.Ruta], l.Texto)
					}
				}
			}
			lineasHead[archPath] = porRuta
		}
		for _, txt := range porRuta[ruta] {
			if bytes.Equal(txt, contenido) {
				return true
			}
		}
		return false
	}

	out := make([]string, 0, len(items))
	for _, it := range items {
		if it.cand == nil {
			out = append(out, it.directo)
			continue
		}
		c := it.cand
		if c.sano && headBlobs != nil {
			if loose, ok := headBlobs[c.ruta]; ok && bytes.Equal(loose, c.contenido) {
				continue
			}
			if enArchivoHead(c.arch, c.ruta, c.contenido) {
				continue
			}
		}
		out = append(out, c.mostrado)
	}
	return out
}

// soloArchivados is Evidence.Archivados of the tree, read once.
func (t *tree) soloArchivados() map[string]string {
	t.once("archivados", func() {
		t.archivados = map[string]string{}
		a := archivo.Leer(t.dir)
		for _, c := range archivo.Carpetas {
			for _, n := range a.Nombres(c) {
				rel := ".hoom/" + c + "/" + n
				if m := a.Mostrar(t.dir, rel); m != rel {
					t.archivados[rel] = m
				}
			}
		}
	})
	return t.archivados
}

// esRegistro says whether p is a record a task file can hold.
func esRegistro(p string) bool {
	_, _, ok := archivo.RutaValida(p)
	return ok
}

// ordenarPorRuta sorts paths by the ruta each one shows
// (archivo.RutaMostrada): an archived record sorts where its loose file
// would.
func ordenarPorRuta(ps []string) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := archivo.RutaMostrada(ps[i]), archivo.RutaMostrada(ps[j])
		if a != b {
			return a < b
		}
		return ps[i] < ps[j]
	})
}

// telemetry reads the card's envelopes and runs (local, never in Git) from
// the project root and, when the evidence lives in a worktree, from there
// too — and resolves whether each owner is alive, which Derive cannot do.
func (g *gatherer) telemetry(slug, dir string) ([]EnvelopeState, []RunState) {
	places := []string{g.root}
	if dir != g.root {
		places = append(places, dir)
	}
	seenEnv, seenRun := map[string]bool{}, map[string]bool{}
	var envs []EnvelopeState
	var runs []RunState
	metaOf := map[string]runcmd.Meta{}
	placeOf := map[string]string{} // where each run's sidecar (and narration) is
	for _, place := range places {
		for _, m := range g.metasOf(place) {
			if !seenRun[m.ID] {
				metaOf[m.ID], placeOf[m.ID] = m, place
			}
			if m.Task != slug || seenRun[m.ID] {
				continue
			}
			seenRun[m.ID] = true
			r := RunState{Meta: m, Alive: m.Status == runcmd.StatusRunning && m.PID > 0 && runcmd.Alive(m.PID)}
			if r.Alive {
				r.LastEventAt = ultimoEvento(place, m.ID)
			}
			runs = append(runs, r)
		}
	}
	for _, place := range places {
		for _, rec := range g.envelopesOf(place) {
			if rec.Task != slug || seenEnv[rec.ID] {
				continue
			}
			seenEnv[rec.ID] = true
			e := EnvelopeState{Record: rec, Alive: g.envelopeAlive(rec, metaOf)}
			if m, ok := metaOf[rec.RunID]; ok && e.Alive && rec.RunID != "" {
				e.TimeoutS = m.TimeoutS
				e.LastEventAt = ultimoEvento(placeOf[rec.RunID], rec.RunID)
			}
			envs = append(envs, e)
		}
	}
	sort.SliceStable(envs, func(i, j int) bool { return envs[i].Record.StartedAt.After(envs[j].Record.StartedAt) })
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Meta.CreatedAt.After(runs[j].Meta.CreatedAt) })
	return envs, runs
}

// ultimaVentana is how much of a live run's narration the board reads to
// find its last event: the same window as the Sobre tab of hoom tablero.
const ultimaVentana = 64 << 10

// ultimoEvento is the time of the last event of run id's narration in dir,
// nil when it has none (or it cannot be read: the card still shows the run).
func ultimoEvento(dir, id string) *time.Time {
	evs, err := runcmd.UltimosEventos(dir, id, ultimaVentana)
	if err != nil || len(evs) == 0 {
		return nil
	}
	t := evs[len(evs)-1].TS
	return &t
}

// envelopeAlive: the owner of an open envelope is alive when the sidecar of
// its run says running with a live PID; before the run, after it, or with a
// sidecar without PID, only a fresh heartbeat says so.
func (g *gatherer) envelopeAlive(rec envelope.Record, metas map[string]runcmd.Meta) bool {
	if rec.Done() {
		return false
	}
	// brecha 4: con el PID del dueno, vivir es un hecho y no una inferencia
	// por silencio
	if rec.PID > 0 {
		return runcmd.Alive(rec.PID)
	}
	if m, ok := metas[rec.RunID]; ok && rec.RunID != "" && m.Status == runcmd.StatusRunning && m.PID > 0 {
		return runcmd.Alive(m.PID)
	}
	return g.now.Sub(rec.UpdatedAt) <= live.OrphanAfter
}

func (g *gatherer) envelopesOf(dir string) []envelope.Record {
	if _, ok := g.envelopes[dir]; !ok {
		recs, err := envelope.ListErr(dir)
		if err != nil {
			g.fallar(g.prefijo(dir) + "no se pudieron leer los sobres: " + err.Error())
		}
		g.envelopes[dir] = recs
	}
	return g.envelopes[dir]
}

func (g *gatherer) metasOf(dir string) []runcmd.Meta {
	if _, ok := g.metas[dir]; !ok {
		metas, err := runcmd.MetasErr(dir)
		if err != nil {
			g.fallar(g.prefijo(dir) + "no se pudieron leer los runs: " + err.Error())
		}
		g.metas[dir] = metas
	}
	return g.metas[dir]
}

// specMatches reports whether a verdict's spec field names the card's spec:
// cleaned, and relative to the evidence tree when it was written absolute.
func specMatches(vspec, dir, want string) bool {
	vspec = strings.TrimSpace(vspec)
	if vspec == "" {
		return false
	}
	if filepath.IsAbs(vspec) {
		rel, err := filepath.Rel(dir, vspec)
		if err != nil {
			return false
		}
		vspec = rel
	}
	return filepath.ToSlash(filepath.Clean(vspec)) == want
}

// porcelain lists every uncommitted path of dir, file by file (untracked
// directories expanded). The origin of a rename is a path of its own: its
// deletion is part of what saving has to commit (finding 186524).
func porcelain(dir string) []string {
	cambios, err := gitx.Cambios(dir)
	if err != nil {
		return nil
	}
	return gitx.Rutas(cambios)
}
