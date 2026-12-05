package boardcmd

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/spec"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// Timeline sources: where an entry was read. The page labels them, so a
// person on another machine knows why the agents' work is missing.
const (
	SourceGit        = "git"
	SourceTelemetria = "telemetria"
)

// Timeline entry kinds, in their tie-break order.
const (
	KindItem         = "item"
	KindSpec         = "spec"
	KindAprobacion   = "aprobacion"
	KindCommit       = "commit"
	KindVeredicto    = "veredicto"
	KindHallazgo     = "hallazgo"
	KindResolucion   = "resolucion"
	KindReview       = "review"
	KindSobre        = "sobre"
	KindRun          = "run"
	KindSubagente    = "subagente"
	KindSubagenteFin = "subagente-fin"
)

var kindOrder = []string{KindItem, KindSpec, KindAprobacion, KindCommit, KindVeredicto, KindHallazgo,
	KindResolucion, KindReview, KindSobre, KindRun, KindSubagente, KindSubagenteFin}

// TimelinePatchMax caps the patch of the task's commits read to light the
// criteria.
const TimelinePatchMax = 8 << 20

// The notes of a timeline, verbatim.
const (
	NoteSinTelemetria = "sin telemetria en esta computadora: el trabajo de los agentes solo se ve donde corrio"
	NoteFastForward   = "no se pueden separar los commits de la tarea: se integro sin commit de merge"
	NoteSinEspacio    = "la tarjeta no tiene espacio de trabajo propio: la historia muestra solo su evidencia"
	NoteTestsCortados = "la historia de los tests se corto en 8 MiB: los criterios se encienden con el veredicto"
	NoteSinGitPrefijo = "sin historial de git: "
)

// Timeline is the story of one card: how it got where it is.
type Timeline struct {
	Slug      string          `json:"slug"`
	Card      Card            `json:"card"`  // the card now: the replay's last frame
	Meter     []MeterSlot     `json:"meter"` // the replay's meter skeleton (card.meter's ids and labels)
	Entries   []TimelineEntry `json:"entries"`
	Telemetry TelemetryCount  `json:"telemetry"`
	Notes     []string        `json:"notes"`
}

// MeterSlot is one segment of the replay's meter.
type MeterSlot struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// MeterEffect is what one entry does to one segment of the replay's meter.
type MeterEffect struct {
	ID    string `json:"id"`
	State string `json:"state"` // SegHecho | SegFalta | SegNoAplica
}

// TimelineEntry is one moment of the card's story.
type TimelineEntry struct {
	At       time.Time     `json:"at"`
	EndedAt  *time.Time    `json:"ended_at"`
	Source   string        `json:"source"` // SourceGit | SourceTelemetria
	Kind     string        `json:"kind"`
	Who      string        `json:"who"` // git identity, or "<rol> (<provider>)"
	Role     string        `json:"role"`
	Provider string        `json:"provider"`
	Artifact string        `json:"artifact"` // relative to root; "" for a code commit
	Ref      string        `json:"ref"`      // sha, envelope id, run id
	Summary  string        `json:"summary"`  // expert mode
	Plain    string        `json:"plain"`    // normal mode
	CostUSD  *float64      `json:"cost_usd"`
	Tokens   int           `json:"tokens"`
	Piloto   bool          `json:"piloto"`
	Meter    []MeterEffect `json:"meter"`
}

// TelemetryCount is how many envelopes and runs of the card this machine has.
type TelemetryCount struct {
	Sobres int `json:"sobres"`
	Runs   int `json:"runs"`
}

// TimelineFor reads the story of one card. It fails like CardFor and, like
// Gather, creates and modifies nothing: it only runs git reads.
func TimelineFor(root, base, blockOn, slug string, now time.Time) (Timeline, error) {
	it, err := loadItem(root, slug)
	if err != nil {
		return Timeline{}, err
	}
	g := newGatherer(root, base, blockOn, now)
	ev, dir, t := g.gatherIn(it)
	c := Derive(ev)
	tl := Timeline{Slug: slug, Card: c, Meter: []MeterSlot{}, Entries: []TimelineEntry{}, Notes: []string{},
		Telemetry: TelemetryCount{Sobres: len(ev.Envelopes), Runs: len(ev.Runs)}}
	for _, s := range c.Meter {
		tl.Meter = append(tl.Meter, MeterSlot{ID: s.ID, Label: s.Label})
	}

	h := &history{root: root, base: base, dir: dir, ev: ev, t: t}
	if err := h.gitEntries(); err != nil {
		tl.Notes = append(tl.Notes, NoteSinGitPrefijo+err.Error())
	}
	h.telemetry()
	tl.Notes = append(tl.Notes, h.notes...)
	if len(ev.Envelopes) == 0 && len(ev.Runs) == 0 {
		tl.Notes = append(tl.Notes, NoteSinTelemetria)
	}
	tl.Entries = h.ordered()
	return tl, nil
}

// entryData is what the meter pass needs about a git entry, kept out of
// the JSON.
type entryData struct {
	letter       string
	specHash     string   // spec entries: SHA-256 of the spec at that commit
	approvalHash string   // aprobacion entries: the hash it signs
	criteria     []string // commit entries: CA tokens its test lines add
	verdict      *verdict.Verdict
	lenses       []string
	cobertura    string // the review record's, with lenses
	reviewOK     bool   // true when the review satisfies lentesPedidasPara
}

type history struct {
	root, base, dir string
	ev              Evidence
	t               *tree
	items           []timelineItem
	notes           []string
	approvalsAt     map[string][]string // sha -> hashes approved in that commit
	// archivoEn are, by commit, the records the task files of its tree
	// hold (archivadosEn): a loose file deleted in a commit whose tree
	// holds it archived with the same bytes was moved, and its deletion is
	// no entry (lo-cerrado-se-archiva, finding d0bcab)
	archivoEn map[string]map[string]map[string]bool
}

// timelineItem is an entry with the private data its meter effect needs:
// one value, so sorting the entries can never separate them.
type timelineItem struct {
	entry TimelineEntry
	data  *entryData // nil = no meter effect
}

func (h *history) add(e TimelineEntry, d *entryData) {
	if e.Meter == nil {
		e.Meter = []MeterEffect{}
	}
	h.items = append(h.items, timelineItem{entry: e, data: d})
}

// rel is a path of the evidence tree, relative to root.
func (h *history) rel(p string) string { return path.Join(h.ev.Dir, p) }

// --- git ---

type gitCommit struct {
	sha, who, subject string
	at                time.Time
	files             []gitFile
}

type gitFile struct{ letter, path string }

// gitEntries adds the card's git entries, all or none: a git that fails
// leaves none of them, not even the ones read before it failed (findings
// cc4f5b and 0ce3dc).
func (h *history) gitEntries() (err error) {
	before := len(h.items)
	defer func() {
		if err != nil {
			h.items = h.items[:before]
		}
	}()
	s := h.ev.Item.Slug
	h.approvalsAt = map[string][]string{}
	h.archivoEn = map[string]map[string]map[string]bool{}
	specPath := specOf(h.ev)

	// the card's evidence files in its evidence tree
	byVerdict := map[string]*verdict.Verdict{}
	for _, v := range h.t.allVerdicts() {
		if specMatches(v.Spec, h.dir, h.ev.SpecPath) {
			byVerdict[".hoom/verdicts/"+v.ID+".json"] = v
		}
	}
	findings := map[string]finding.Item{}
	resolutions := map[string]finding.Item{}
	for _, f := range h.t.allFindings(h.base) {
		if f.Task == s {
			findings[".hoom/findings/"+f.ID+".json"] = f
			resolutions[".hoom/findings/"+f.ID+".res.json"] = f
		}
	}
	reviews := map[string]reviewcmd.Record{}
	for _, r := range h.ev.Reviews {
		reviews[".hoom/"+reviewcmd.RecordsDir+"/"+r.ID+".json"] = r
	}
	approvalsGlob := ".hoom/approvals/" + s + "_*.json"
	specs := []string{specPath, ":(glob)" + approvalsGlob}
	for p := range byVerdict {
		specs = append(specs, p)
	}
	for p := range findings {
		specs = append(specs, p)
	}
	for p := range resolutions {
		specs = append(specs, p)
	}
	for p := range reviews {
		specs = append(specs, p)
	}
	// the task files too: a commit that moves a record to one lists both,
	// and only that deletion is no entry (movidoAlArchivo)
	specs = append(specs, ".hoom/"+archivo.Dir)
	itemPath := ".hoom/items/" + s + ".yaml"
	sameTree := filepath.Clean(h.dir) == filepath.Clean(h.root)
	if sameTree {
		specs = append(specs, itemPath)
	}
	commits, err := logFiles(h.dir, specs)
	if err != nil {
		return err
	}
	if !sameTree {
		itemCommits, err := logFiles(h.root, []string{itemPath})
		if err != nil {
			return err
		}
		for _, c := range itemCommits {
			if err := h.fileEntries(c, "", func(string) string { return KindItem }, byVerdict, findings, resolutions, reviews); err != nil {
				return err
			}
		}
	}
	kindOf := func(p string) string {
		switch {
		case p == itemPath && sameTree:
			return KindItem
		case p == specPath:
			return KindSpec
		case strings.HasPrefix(p, ".hoom/approvals/"):
			return KindAprobacion
		case byVerdict[p] != nil:
			return KindVeredicto
		case strings.HasSuffix(p, ".res.json"):
			if _, ok := resolutions[p]; ok {
				return KindResolucion
			}
		case strings.HasPrefix(p, ".hoom/findings/"):
			if _, ok := findings[p]; ok {
				return KindHallazgo
			}
		case strings.HasPrefix(p, ".hoom/"+reviewcmd.RecordsDir+"/"):
			return KindReview
		}
		return ""
	}
	for _, c := range commits {
		if err := h.fileEntries(c, h.ev.Dir, kindOf, byVerdict, findings, resolutions, reviews); err != nil {
			return err
		}
	}
	return h.taskCommits()
}

// fileEntries turns one commit into one entry per card file it touched. A
// spec or an approval git cannot read at its commit is an error, never an
// entry without its hash: the replay's meter would be lit from nothing
// (finding c84aa8).
func (h *history) fileEntries(c gitCommit, prefix string, kindOf func(string) string,
	verdicts map[string]*verdict.Verdict, findings, resolutions map[string]finding.Item, reviews map[string]reviewcmd.Record) error {
	gitDir := h.dir
	if prefix == "" && filepath.Clean(h.dir) != filepath.Clean(h.root) {
		gitDir = h.root
	}
	var antesDe map[string][]byte
	var antesLeido bool
	for _, f := range c.files {
		kind := kindOf(f.path)
		if kind == "" {
			continue
		}
		if f.letter == "D" && esRegistro(f.path) {
			if textos := h.archivadosEn(c.sha)[f.path]; len(textos) > 0 {
				if !antesLeido {
					antesLeido = true
					antesDe = h.borradosAntes(c, kindOf)
				}
				if antes, ok := antesDe[f.path]; ok {
					sum := sha256.Sum256(antes)
					if textos[hex.EncodeToString(sum[:])] {
						continue
					}
				}
			}
		}
		d := &entryData{letter: f.letter}
		e := TimelineEntry{At: c.at, Source: SourceGit, Kind: kind, Who: c.who, Ref: c.sha,
			Artifact: path.Join(orDot(prefix), f.path)}
		e.Summary = fmt.Sprintf("%s %s %s: %s", short(c.sha), f.letter, f.path, c.subject)
		deleted := f.letter == "D"
		switch kind {
		case KindItem:
			e.Plain = pick(f.letter, "se creo la tarjeta", "cambio la tarjeta", "se borro la tarjeta")
		case KindSpec:
			e.Plain = pick(f.letter, "se escribio el spec", "cambio el spec", "se borro el spec")
			if !deleted {
				raw, err := blob(gitDir, c.sha, f.path)
				if err != nil {
					return fmt.Errorf("git cat-file %s:%s: %w", short(c.sha), f.path, err)
				}
				sum := sha256.Sum256(raw)
				d.specHash = hex.EncodeToString(sum[:])
			}
		case KindAprobacion:
			e.Plain = "se aprobo el spec"
			if deleted {
				e.Plain = "se borro una aprobacion del spec"
				break
			}
			raw, err := blob(gitDir, c.sha, f.path)
			if err != nil {
				return fmt.Errorf("git cat-file %s:%s: %w", short(c.sha), f.path, err)
			}
			var rec approval.Record
			if json.Unmarshal(raw, &rec) == nil && rec.SHA256 != "" {
				d.approvalHash = rec.SHA256
				h.approvalsAt[c.sha] = append(h.approvalsAt[c.sha], rec.SHA256)
				if rec.ApprovedBy != "" {
					e.Summary += " (firmada por " + rec.ApprovedBy + ")"
				}
			}
		case KindVeredicto:
			v := verdicts[f.path]
			d.verdict = v
			switch {
			case deleted || v == nil:
				e.Plain = "se borro un veredicto"
			case v.IsPartial():
				e.Plain = "una verificacion parcial dio " + color(v.Verdict)
			case v.Verdict == "green":
				e.Plain = "la verificacion dio verde"
			default:
				e.Plain = plainVerdict(v)
			}
		case KindHallazgo:
			e.Plain = "se borro un problema de la revision"
			if fi, ok := findings[f.path]; ok && !deleted {
				e.Plain = "la revision encontro un problema (" + fi.Severity + ")"
			}
		case KindResolucion:
			e.Plain = "se resolvio un problema de la revision"
			if fi, ok := resolutions[f.path]; ok && !deleted && fi.Resolution != nil && fi.Resolution.As != "" {
				e.Plain += " (" + fi.Resolution.As + ")"
			}
		case KindReview:
			e.Plain = "quedo registrada una revision"
			if r, ok := reviews[f.path]; ok {
				d.lenses, d.cobertura = r.Lenses, r.Cobertura
				var prev *reviewcmd.Record
				if r.DesdeReview != "" {
					for i := range h.ev.Reviews {
						if h.ev.Reviews[i].ID == r.DesdeReview {
							prev = &h.ev.Reviews[i]
							break
						}
					}
				}
				ef := efectivoEv(h.ev)
				pedidas := lentesPedidasPara(h.ev, r, prev, ef)
				d.reviewOK = len(r.Lenses) > 0 && containsAll(r.Lenses, pedidas)
				switch {
				case containsAll(r.Lenses, reviewcmd.Lentes):
					e.Plain = "quedo registrada la revision de 4 lentes"
				case d.reviewOK:
					e.Plain = "quedo registrada la revision de " + textoLentes(ef)
				}
			}
			if deleted {
				e.Plain = "se borro un registro de revision"
				d.lenses = nil
				d.reviewOK = false
			}
		}
		h.add(e, d)
	}
	return nil
}

// taskCommits adds the commits of the card's task, in the range the spec
// fixes, with the CA tokens their test lines add.
func (h *history) taskCommits() error {
	s := h.ev.Item.Slug
	gitDir, rng := h.root, ""
	switch {
	case h.ev.Item.CommitFinal != "":
		cf := h.ev.Item.CommitFinal
		// "not an ancestor" is an answer; a git that fails is not one, and
		// it is "no git history" like every other failure (finding 56bc5e)
		ancestro, err := gitCheck(h.root, "merge-base", "--is-ancestor", gitx.EndOfOptions, cf, h.base)
		if err != nil {
			return err
		}
		if !ancestro {
			rng = h.base + ".." + cf
			break
		}
		// a git that fails is "no git history", never the fast-forward note
		// (finding c84aa8)
		out, err := gitRun(h.root, "rev-list", "--first-parent", "--ancestry-path", gitx.EndOfOptions, cf+".."+h.base)
		if err != nil {
			return err
		}
		lines := strings.Fields(out)
		if len(lines) == 0 {
			h.notes = append(h.notes, NoteFastForward)
			return nil
		}
		m := lines[len(lines)-1]
		parents, err := gitRun(h.root, "rev-list", "--parents", "-n", "1", m)
		if err != nil {
			return err
		}
		if len(strings.Fields(parents)) < 3 {
			h.notes = append(h.notes, NoteFastForward)
			return nil
		}
		rng = m + "^1.." + cf
	case h.ev.Worktree:
		gitDir, rng = h.dir, h.base+"..HEAD"
	default:
		// the task branch that does not exist is the note; a git that
		// cannot say is no git history, never that note (finding 56bc5e)
		rama, err := gitCheck(h.root, "rev-parse", "--verify", "--quiet", "refs/heads/hoom/"+s)
		if err != nil {
			return err
		}
		if !rama {
			h.notes = append(h.notes, NoteSinEspacio)
			return nil
		}
		rng = h.base + "..hoom/" + s
	}
	commits, err := logNames(gitDir, rng)
	if err != nil {
		return err
	}
	cites, truncated, err := testTokens(gitDir, rng)
	if err != nil {
		return err
	}
	if truncated {
		h.notes = append(h.notes, NoteTestsCortados)
	}
	for _, c := range commits {
		if sellado(c) {
			continue
		}
		n := len(c.files)
		e := TimelineEntry{At: c.at, Source: SourceGit, Kind: KindCommit, Who: c.who, Ref: c.sha,
			Summary: fmt.Sprintf("%s: %s (%s)", short(c.sha), c.subject, count(n, "archivo", "archivos")),
			Plain:   "se guardaron cambios en " + count(n, "archivo", "archivos")}
		h.add(e, &entryData{criteria: cites[c.sha]})
	}
	return nil
}

// borradosAntes reads in one git cat-file --batch the pre-commit bytes
// (c.sha^:<path>) of every deleted loose record of commit c that its tree
// holds archived (lo-archivado-se-lee-una-vez, finding d0bcab).
func (h *history) borradosAntes(c gitCommit, kindOf func(string) string) map[string][]byte {
	arch := h.archivadosEn(c.sha)
	var rutas []string
	var pedir []string
	visto := map[string]bool{}
	for _, f := range c.files {
		if f.letter != "D" || kindOf(f.path) == "" || !esRegistro(f.path) || visto[f.path] {
			continue
		}
		if len(arch[f.path]) == 0 || strings.ContainsAny(f.path, "\n\r") {
			continue
		}
		visto[f.path] = true
		rutas = append(rutas, f.path)
		pedir = append(pedir, c.sha+"^:"+f.path)
	}
	blobs, err := catFileBatch(h.dir, pedir, 256<<20)
	if err != nil {
		return nil
	}
	out := make(map[string][]byte, len(rutas))
	for _, r := range rutas {
		if b, ok := blobs[c.sha+"^:"+r]; ok {
			out[r] = b
		}
	}
	return out
}

// archivadosEn are the records the regular task files (100644/100755) of the
// tree of commit sha hold, by ruta: the sha256 of each texto, healthy lines
// only. Read once per commit in a single git cat-file --batch; a git that
// fails holds none.
func (h *history) archivadosEn(sha string) map[string]map[string]bool {
	if m, ok := h.archivoEn[sha]; ok {
		return m
	}
	m := map[string]map[string]bool{}
	h.archivoEn[sha] = m
	out, err := gitRun(h.dir, "ls-tree", "-r", "-z", gitx.EndOfOptions, sha, "--", ".hoom/"+archivo.Dir)
	if err != nil {
		return m
	}
	var oids []string
	for _, e := range strings.Split(out, "\x00") {
		meta, p, ok := strings.Cut(e, "\t")
		campos := strings.Fields(meta)
		// only a regular file, as archivo.Leer reads it: a symbolic link
		// (120000) holds its target, not a task file (finding 7437e8)
		if !ok || len(campos) != 3 || campos[1] != "blob" || (campos[0] != "100644" && campos[0] != "100755") {
			continue
		}
		partes := strings.Split(strings.TrimPrefix(p, ".hoom/"+archivo.Dir+"/"), "/")
		if len(partes) != 2 || !archivo.EsArchivoDeTarea(partes[0], partes[1]) {
			continue
		}
		oids = append(oids, campos[2])
	}
	blobs, err := catFileBatch(h.dir, oids, archivo.MaxArchivo)
	if err != nil {
		return m
	}
	for _, oid := range oids {
		raw, ok := blobs[oid]
		if !ok {
			continue
		}
		regs, _ := archivo.LeerLineas(raw)
		for _, l := range regs {
			if !l.Sano {
				continue
			}
			sum := sha256.Sum256(l.Texto)
			if m[l.Ruta] == nil {
				m[l.Ruta] = map[string]bool{}
			}
			m[l.Ruta][hex.EncodeToString(sum[:])] = true
		}
	}
	return m
}

// catFileBatch reads the blobs of pedir in one git cat-file --batch call;
// missing, non-blob, or oversized objects are skipped.
func catFileBatch(dir string, pedir []string, max int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	if len(pedir) == 0 {
		return out, nil
	}
	var in bytes.Buffer
	for _, p := range pedir {
		in.WriteString(p + "\n")
	}
	raw, err := gitx.SalidaConTope(dir, gitx.TopeListado, &in, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(bytes.NewReader(raw))
	for _, p := range pedir {
		cab, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file --batch: %v", err)
		}
		linea := strings.TrimRight(cab, "\r\n")
		if strings.HasSuffix(linea, " missing") || strings.HasSuffix(linea, " ambiguous") {
			continue
		}
		campos := strings.Fields(linea)
		if len(campos) != 3 {
			continue
		}
		n, err := strconv.ParseInt(campos[2], 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("git cat-file --batch: tamano %q de %s", campos[2], p)
		}
		if n > max {
			if _, err := io.CopyN(io.Discard, br, n+1); err != nil {
				return nil, fmt.Errorf("git cat-file --batch: %v", err)
			}
			continue
		}
		buf := make([]byte, n+1)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, fmt.Errorf("git cat-file --batch: %v", err)
		}
		if campos[1] == "blob" {
			out[p] = buf[:n]
		}
	}
	return out, nil
}

// sellado says whether the commit c only moves records to task files: it
// touches some file under .hoom/archivo/, and nothing but those and the
// records of the four directories. It is no entry of the task's commits.
func sellado(c gitCommit) bool {
	archivado := false
	for _, f := range c.files {
		switch _, _, registro := archivo.RutaValida(f.path); {
		case strings.HasPrefix(f.path, ".hoom/"+archivo.Dir+"/"):
			archivado = true
		case !registro:
			return false
		}
	}
	return archivado
}

// --- telemetria ---

func (h *history) telemetry() {
	ev := h.ev
	records := map[string]envelope.Record{}
	for _, e := range ev.Envelopes {
		records[e.Record.ID] = e.Record
	}
	for _, w := range workOf(ev) {
		e := TimelineEntry{At: w.StartedAt, EndedAt: w.EndedAt, Source: SourceTelemetria, Role: w.Role,
			Provider: w.Provider, Ref: w.ID, Who: whoOf(w.Role, w.Provider)}
		if w.Usage != nil {
			if w.Usage.CostUSD != nil {
				v := *w.Usage.CostUSD
				e.CostUSD = &v
			}
			e.Tokens = w.Usage.InputTokens + w.Usage.OutputTokens
		}
		role := orRol(w.Role)
		if w.Kind == WorkSobre {
			rec := records[w.ID]
			e.Kind, e.Piloto = KindSobre, rec.Pilot
			e.Artifact = h.where(".hoom/" + envelope.DirName + "/" + w.ID + ".json")
			e.Summary = fmt.Sprintf("sobre %s: %s en %s (paso %d de %d)", w.ID, w.Status, w.Stage, w.Step, w.Steps)
			if n := strings.TrimSpace(w.Note); n != "" {
				e.Summary += ": " + n
			}
			switch {
			case w.Status == envelope.StatusDeliverable:
				e.Plain = "el " + role + " entrego su trabajo"
			case w.Status == envelope.StatusNotDeliverable || w.Status == envelope.StatusNoDelivery:
				e.Plain = plainEnvelope(rec)
			case w.Alive:
				e.Plain = "el " + role + " esta trabajando"
			default:
				e.Plain = "el trabajo del " + role + " quedo interrumpido"
			}
		} else {
			who := w.Role
			if who == "" {
				who = w.Provider
			}
			e.Kind = KindRun
			e.Artifact = h.where(".hoom/runs/" + w.ID + ".jsonl")
			e.Summary = fmt.Sprintf("run %s: %s", w.ID, w.Status)
			e.Plain = "trabajo el " + who
			if w.Status == runcmd.StatusError {
				e.Plain = "el trabajo del " + who + " fallo"
			}
		}
		h.add(e, nil)
	}
	h.delegations()
}

// delegations reads the events of every run of the card: each delegation
// enters the scene, and leaves it when its agent_end arrives.
func (h *history) delegations() {
	type runInfo struct{ role, provider string }
	runs := map[string]runInfo{}
	var ids []string
	for _, r := range h.ev.Runs {
		if _, ok := runs[r.Meta.ID]; !ok {
			ids = append(ids, r.Meta.ID)
		}
		runs[r.Meta.ID] = runInfo{role: r.Meta.Role, provider: r.Meta.Provider}
	}
	for _, e := range h.ev.Envelopes {
		id := e.Record.RunID
		if id == "" {
			continue
		}
		info, ok := runs[id]
		if !ok {
			ids = append(ids, id)
		}
		if info.role == "" {
			info.role = e.Record.Role
		}
		if info.provider == "" {
			info.provider = e.Record.Provider
		}
		runs[id] = info
	}
	sort.Strings(ids)
	for _, id := range ids {
		info := runs[id]
		events, artifact := h.runEvents(id)
		open := map[string]int{} // tool id -> index of its entry
		for _, ev := range events {
			switch ev.Kind {
			case "agent":
				who := info.role
				if who == "" {
					who = info.provider
				}
				ref := ev.ToolID
				if ref == "" {
					ref = id
				}
				h.add(TimelineEntry{At: ev.TS, Source: SourceTelemetria, Kind: KindSubagente,
					Who: whoOf(ev.Agent, info.provider), Role: ev.Agent, Provider: info.provider,
					Artifact: artifact, Ref: ref,
					Summary: fmt.Sprintf("run %s: delego en %s: %s", id, ev.Agent, ev.Detail),
					Plain:   "el " + orRol(who) + " le paso trabajo a " + ev.Agent}, nil)
				if ev.ToolID != "" {
					if _, dup := open[ev.ToolID]; !dup {
						open[ev.ToolID] = len(h.items) - 1
					}
				}
			case "agent_end":
				i, ok := open[ev.ToolID]
				if !ok || ev.ToolID == "" {
					continue
				}
				delete(open, ev.ToolID)
				ts := ev.TS
				h.items[i].entry.EndedAt = &ts
				plain := ev.Agent + " termino su parte"
				if strings.Contains(ev.Detail, " fallo") {
					plain = ev.Agent + " fallo"
				}
				h.add(TimelineEntry{At: ev.TS, Source: SourceTelemetria, Kind: KindSubagenteFin,
					Who: whoOf(ev.Agent, info.provider), Role: ev.Agent, Provider: info.provider,
					Artifact: artifact, Ref: ev.ToolID,
					Summary: fmt.Sprintf("run %s: %s", id, ev.Detail), Plain: plain}, nil)
			}
		}
	}
}

// runEvents reads the delegations of a run where it ran: the root, or the
// card's worktree. Only those, streamed: a long log is never loaded whole
// (finding d3c75f).
func (h *history) runEvents(id string) ([]runcmd.Event, string) {
	if evs, err := runcmd.ReadDelegations(h.root, id); err == nil {
		return evs, ".hoom/runs/" + id + ".jsonl"
	}
	if h.dir != h.root {
		if evs, err := runcmd.ReadDelegations(h.dir, id); err == nil {
			return evs, h.rel(".hoom/runs/" + id + ".jsonl")
		}
	}
	return nil, ".hoom/runs/" + id + ".jsonl"
}

// where is a telemetry file relative to root: in root when it is there,
// in the card's worktree otherwise.
func (h *history) where(rel string) string {
	if _, err := os.Stat(filepath.Join(h.root, filepath.FromSlash(rel))); err == nil || h.dir == h.root {
		return rel
	}
	return h.rel(rel)
}

// --- orden y medidor ---

// ordered sorts the entries and computes their meter effects in that order.
func (h *history) ordered() []TimelineEntry {
	items := append([]timelineItem(nil), h.items...)
	rank := func(kind string) int {
		for i, k := range kindOrder {
			if k == kind {
				return i
			}
		}
		return len(kindOrder)
	}
	src := func(s string) int {
		if s == SourceGit {
			return 0
		}
		return 1
	}
	sort.SliceStable(items, func(a, b int) bool {
		x, y := items[a].entry, items[b].entry
		switch {
		case !x.At.Equal(y.At):
			return x.At.Before(y.At)
		case src(x.Source) != src(y.Source):
			return src(x.Source) < src(y.Source)
		case rank(x.Kind) != rank(y.Kind):
			return rank(x.Kind) < rank(y.Kind)
		case x.Ref != y.Ref:
			return x.Ref < y.Ref
		}
		return x.Artifact < y.Artifact
	})

	criteria := h.ev.Criteria
	isCriterion := set(criteria)
	approved := map[string]bool{}
	specHash := ""
	cited := map[string]bool{} // tokens a task commit already brought to a test
	out := make([]TimelineEntry, 0, len(items))
	for _, it := range items {
		e := it.entry
		if it.data != nil {
			e.Meter = h.effects(e, it.data, criteria, isCriterion, approved, &specHash, cited)
		}
		out = append(out, e)
	}
	return out
}

func (h *history) effects(e TimelineEntry, d *entryData, criteria []string, isCriterion, approved map[string]bool,
	specHash *string, cited map[string]bool) []MeterEffect {
	fx := []MeterEffect{}
	put := func(id, state string) { fx = append(fx, MeterEffect{ID: id, State: state}) }
	switch e.Kind {
	case KindSpec:
		for _, hsh := range h.approvalsAt[e.Ref] {
			approved[hsh] = true
		}
		if d.letter == "D" {
			*specHash = ""
			put("spec", SegFalta)
			break
		}
		*specHash = d.specHash
		if d.specHash != "" && approved[d.specHash] {
			put("spec", SegHecho)
		} else {
			put("spec", SegFalta)
		}
	case KindAprobacion:
		if d.approvalHash == "" {
			break
		}
		approved[d.approvalHash] = true
		if d.approvalHash == *specHash {
			put("spec", SegHecho)
		}
	case KindCommit:
		for _, tok := range d.criteria {
			// la primera vez que un commit de la tarea lo cita en un test,
			// aunque un veredicto ya lo haya encendido antes
			if isCriterion[tok] && !cited[tok] {
				cited[tok] = true
				put(tok, SegHecho)
			}
		}
	case KindVeredicto:
		v := d.verdict
		if v == nil || v.IsPartial() || d.letter == "D" {
			break
		}
		if gateStatus(v, "spec_trace") == verdict.StatusPass {
			for _, id := range criteria {
				put(id, SegHecho)
			}
		}
		for _, g := range meterGates {
			switch st := gateStatus(v, g); {
			case st == "":
				put(g, SegNoAplica)
			case st == verdict.StatusPass:
				put(g, SegHecho)
			default:
				put(g, SegFalta)
			}
		}
		if _, required := reviewRequired(h.ev, v, riesgoDe(h.ev, v).Efectivo); !required {
			put("review", SegNoAplica)
		}
	case KindReview:
		// a record that counts in the chain: the lenses the rule asks for
		// the card (including acotada deltas in alto), or more
		if d.reviewOK || (len(d.lenses) > 0 && containsAll(d.lenses, lentesPedidas(efectivoEv(h.ev), d.cobertura))) {
			put("review", SegHecho)
		}
	}
	return fx
}

// --- git helpers ---

const logFormat = "--format=%x1e%H%x1f%aI%x1f%an <%ae>%x1f%s"

func gitRun(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-c", "core.quotePath=false"}, args...)...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", args[0], msg)
	}
	return string(out), nil
}

// gitCheck runs a git that answers yes or no with its exit code: 0 is yes
// and 1 is no; anything else (128 for an error, a git that cannot run) is a
// failure, never a "no" (finding 56bc5e).
func gitCheck(dir string, args ...string) (bool, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return false, nil
	}
	msg := strings.TrimSpace(stderr.String())
	if msg == "" {
		msg = err.Error()
	}
	return false, fmt.Errorf("git %s: %s", args[0], msg)
}

// logFiles is `git log --name-status` over pathspecs: one commit per record.
func logFiles(dir string, pathspecs []string) ([]gitCommit, error) {
	args := append([]string{"log", "--no-renames", logFormat, "--name-status", "--"}, pathspecs...)
	out, err := gitRun(dir, args...)
	if err != nil {
		return nil, err
	}
	return parseLog(out, true), nil
}

// logNames is `git log --no-merges --name-only` over a range. The range is
// built from the project's base and the item's commit_final, so it goes
// after gitx.EndOfOptions: git never reads it as an option (finding bb986a).
func logNames(dir, rng string) ([]gitCommit, error) {
	out, err := gitRun(dir, "log", "--no-merges", "--no-renames", logFormat, "--name-only", gitx.EndOfOptions, rng, "--")
	if err != nil {
		return nil, err
	}
	return parseLog(out, false), nil
}

func parseLog(out string, status bool) []gitCommit {
	var commits []gitCommit
	for _, rec := range strings.Split(out, "\x1e") {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		lines := strings.Split(rec, "\n")
		head := strings.SplitN(lines[0], "\x1f", 4)
		if len(head) < 4 {
			continue
		}
		at, _ := time.Parse(time.RFC3339, head[1])
		c := gitCommit{sha: head[0], at: at.UTC(), who: head[2], subject: head[3]}
		for _, l := range lines[1:] {
			if strings.TrimSpace(l) == "" {
				continue
			}
			if !status {
				c.files = append(c.files, gitFile{path: l})
				continue
			}
			parts := strings.SplitN(l, "\t", 2)
			if len(parts) == 2 {
				c.files = append(c.files, gitFile{letter: parts[0][:1], path: parts[1]})
			}
		}
		commits = append(commits, c)
	}
	return commits
}

// testTokens reads the patch of a range and returns, per commit, the CA
// tokens its added lines bring to test files (spec_trace's filter). The
// patch is read up to TimelinePatchMax, and truncated says it was cut there.
// A git that fails, before or after the cut, is an error, never a shorter
// patch read as a whole one (findings d4d677 and dac517). It is a read, so
// git runs no program of the local configuration for it, as in
// gitx.BranchDiff: no external diff and no textconv driver, which would also
// make the tokens depend on the machine (findings 9fa7ac and 394505).
func testTokens(dir, rng string) (cites map[string][]string, truncated bool, err error) {
	patch, truncated, err := gitx.OutPrefix(dir, TimelinePatchMax, "-c", "core.quotePath=false", "log", "--no-merges",
		"--no-renames", "--format=%x1e%H", "-p", "--unified=0", "--no-color", "--no-ext-diff", "--no-textconv",
		gitx.EndOfOptions, rng, "--")
	if err != nil {
		return nil, false, fmt.Errorf("git log: %v", err)
	}
	cites = map[string][]string{}
	sha, file := "", ""
	seen := map[string]bool{}
	for len(patch) > 0 {
		var l string
		l, patch, _ = strings.Cut(patch, "\n")
		switch {
		case strings.HasPrefix(l, "\x1e"):
			sha, file = strings.TrimSpace(l[1:]), ""
			seen = map[string]bool{}
		case strings.HasPrefix(l, "diff --git "):
			file = ""
		case strings.HasPrefix(l, "+++ "):
			file = strings.TrimPrefix(strings.TrimPrefix(l, "+++ "), "b/")
		case strings.HasPrefix(l, "+") && file != "" && sha != "" && spec.IsTestPath(file):
			for _, tok := range spec.TokensIn(l[1:]) {
				if !seen[tok] {
					seen[tok] = true
					cites[sha] = append(cites[sha], tok)
				}
			}
		}
	}
	return cites, truncated, nil
}

// blob is a file's bytes at a commit, exactly as git stores them.
func blob(dir, sha, p string) ([]byte, error) {
	if strings.ContainsAny(p, "\n\r") {
		return nil, fmt.Errorf("ruta invalida %q", p)
	}
	spec := sha + ":" + p
	blobs, err := catFileBatch(dir, []string{spec}, 256<<20)
	if err != nil {
		return nil, err
	}
	raw, ok := blobs[spec]
	if !ok {
		return nil, fmt.Errorf("objeto %s no encontrado", spec)
	}
	return raw, nil
}

// --- small helpers ---

func pick(letter, added, modified, deleted string) string {
	switch letter {
	case "A":
		return added
	case "D":
		return deleted
	}
	return modified
}

func color(v string) string {
	if v == "green" {
		return "verde"
	}
	return "rojo"
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func orDot(p string) string {
	if p == "" {
		return "."
	}
	return p
}

func orRol(role string) string {
	if role == "" {
		return "rol"
	}
	return role
}

func whoOf(role, provider string) string {
	switch {
	case role != "" && provider != "":
		return role + " (" + provider + ")"
	case role != "":
		return role
	}
	return provider
}
