// Tests adversariales del spec .hoom/specs/lo-cerrado-no-cuesta.md en el
// tablero: las colas de las tarjetas cerradas (CA-832, CA-833). Escritos
// desde el spec, sin leer la implementacion.
//
// Una tarjeta esta cerrada si tiene hecho_en, o si es historica y su
// evidencia la sostiene. El tablero no calcula colas de review de una
// tarjeta cerrada: no lanza git por sus reviews, y su review_id es "" (P2).
// Una tarjeta abierta, o una historica que su evidencia ya no sostiene,
// calcula sus colas como hoy.
//
// CA-832 mira las llamadas con un git de prueba puesto primero en el PATH
// del binario real: registra cada llamada y ejecuta el git de verdad. El
// "commit de una review" es su hasta: un commit que solo esa review nombra
// (ni el veredicto que sostiene a la historica, ni el commit_final del item
// lo son). Ademas de la tarjeta abierta y la historica no sostenida, las dos
// cerradas se reabren al final (sin hecho_en; con un historico que ya no se
// sostiene) y entonces si nombran el commit de su review: el fixture
// distingue.
//
// Todo identificador de este archivo lleva el prefijo lcn.
package boardcmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// lcnFantasma es un id de veredicto con la forma de hoom que no existe.
const lcnFantasma = "2026-09-22T15-30-00Z_aaaa1111"

// lcnTarea es una tarjeta del fixture con una review cuyo hasta es un commit
// que solo ella nombra, y codigo despues de la review.
type lcnTarea struct {
	slug, dir, spec string
	rec             reviewcmd.Record
	v               *verdict.Verdict // el veredicto sobre el que se hizo la review
	ultimo          *verdict.Verdict // el verde nuevo, despues del codigo
	final           string           // el HEAD de la tarea al final
}

func lcnSpecTexto(slug string) string {
	return strings.Replace(bdSpecTexto("- CA-1: algo. [verifica: true]", true), "# Spec: precios", "# Spec: "+slug, 1)
}

func lcnMarca(slug string) string { return strings.ToUpper(slug[:1]) + slug[1:] }

// lcnTrabajo hace en dir (el worktree de la tarea o la raiz en main) el
// trabajo de la tarea: spec aprobado y 450 lineas de codigo (la review se
// exige por tamano), un verde, una review completa de 4 lentes hasta el HEAD
// de ese momento, codigo despues de la review y un verde nuevo. desde es el
// commit desde el que se revisa. Todo commiteado.
func lcnTrabajo(t *testing.T, dir, slug, desde, idRev string, at time.Duration) *lcnTarea {
	t.Helper()
	tr := &lcnTarea{slug: slug, dir: dir, spec: ".hoom/specs/" + slug + ".md"}
	bdEscribir(t, dir, tr.spec, lcnSpecTexto(slug))
	bdEscribir(t, dir, slug+".go", rdCodigo(450, lcnMarca(slug)))
	bdAprobar(t, dir, slug)
	bdCommitear(t, dir, "spec y codigo de "+slug)
	tr.v = bdVeredictoDisco(t, dir, tr.spec, bdT0.Add(at), false, bdGatesVerdes())
	bdCommitear(t, dir, "veredicto "+tr.v.ID)
	hasta := bdGit(t, dir, "rev-parse", "HEAD")
	tr.rec = reviewcmd.Record{ID: idRev, CreatedAt: bdT0.Add(at + time.Minute), Task: slug, Spec: tr.spec,
		Fingerprint: tr.v.Git.ChangeFingerprint, VerdictID: tr.v.ID, Verdict: "green", Lenses: reviewcmd.Lentes,
		Provider: "codex", Writer: "claude", Cross: reviewcmd.CrossYes, WritersDeclared: []string{}, Findings: []string{},
		Usage: []reviewcmd.LensUsage{}, Isolated: true,
		Desde: desde, Hasta: hasta, Cobertura: reviewcmd.CoberturaCompleta}
	bdReviewDisco(t, dir, tr.rec)
	bdCommitear(t, dir, "review de "+slug)
	bdEscribir(t, dir, "extra_"+slug+".go", "package app\n\n// "+slug+"\nfunc Extra"+lcnMarca(slug)+"() {}\n")
	bdCommitear(t, dir, "codigo despues de la review de "+slug)
	tr.ultimo = bdVeredictoDisco(t, dir, tr.spec, bdT0.Add(at+2*time.Minute), false, bdGatesVerdes())
	bdCommitear(t, dir, "veredicto nuevo de "+slug)
	tr.final = bdGit(t, dir, "rev-parse", "HEAD")
	return tr
}

// lcnProyecto arma las cuatro tarjetas de CA-832:
//   - cerrada: worktree de tarea, con hecho_en (commit_final = su HEAD final);
//   - abierta: worktree de tarea, sin hecho_en;
//   - historica: en main, con historico "veredicto <id>" que se sostiene (el
//     verde mas nuevo de su spec, integrado en main);
//   - caida: en main, con historico de un veredicto que no existe.
func lcnProyecto(t *testing.T) (root string, ts map[string]*lcnTarea) {
	t.Helper()
	root = bdRepo(t, "findings:\n  block_on: high\n")
	ts = map[string]*lcnTarea{}
	// los worktrees salen de main antes de que main tenga el trabajo de las
	// tarjetas de la raiz
	wts := map[string]string{}
	for _, s := range []string{"cerrada", "abierta"} {
		wts[s] = bdWorktree(t, root, s)
	}
	at := time.Minute
	for i, s := range []string{"historica", "caida"} {
		desde := bdGit(t, root, "rev-parse", "HEAD")
		ts[s] = lcnTrabajo(t, root, s, desde, fmt.Sprintf("20260922T16%02d00_bbb%03d", i, i), at)
		at += 10 * time.Minute
	}
	bdEscribir(t, root, ".hoom/items/historica.yaml", htItemYAML("Historica", "feature", item.HistoricoVeredicto(ts["historica"].ultimo.ID)))
	bdEscribir(t, root, ".hoom/items/caida.yaml", htItemYAML("Caida", "feature", item.HistoricoVeredicto(lcnFantasma)))
	bdItemArchivo(t, root, "cerrada", "Cerrada", "")
	bdItemArchivo(t, root, "abierta", "Abierta", "")
	bdCommitear(t, root, "items")
	for i, s := range []string{"cerrada", "abierta"} {
		mb := bdGit(t, wts[s], "merge-base", "main", "HEAD")
		ts[s] = lcnTrabajo(t, wts[s], s, mb, fmt.Sprintf("20260922T17%02d00_ccc%03d", i, i), at)
		at += 10 * time.Minute
	}
	if ok, err := item.MarkDone(root, "cerrada", ts["cerrada"].final, bdT0.Add(at)); err != nil || !ok {
		t.Fatalf("fixture: MarkDone de cerrada: %v %v", ok, err)
	}
	// precondiciones: cada hasta es distinto y no es el commit del veredicto
	// que sostiene a la historica ni el commit_final de la cerrada
	vistos := map[string]string{}
	for s, tr := range ts {
		if otro, ok := vistos[tr.rec.Hasta]; ok {
			t.Fatalf("fixture: %s y %s comparten el hasta %s", s, otro, tr.rec.Hasta)
		}
		vistos[tr.rec.Hasta] = s
		if len(tr.rec.Hasta) != 40 || tr.rec.Hasta == tr.v.Git.Commit || tr.rec.Hasta == tr.ultimo.Git.Commit || tr.rec.Hasta == tr.final {
			t.Fatalf("fixture: el hasta de %s (%s) solo lo nombra su review", s, tr.rec.Hasta)
		}
	}
	return root, ts
}

// lcnGitFalso pone un git de prueba en un directorio nuevo: registra cada
// llamada (una linea con sus argumentos) en el log y ejecuta el git de
// verdad.
func lcnGitFalso(t *testing.T) (dir, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("el git de prueba es un script de sh")
	}
	gitReal, err := exec.LookPath("git")
	if err != nil {
		t.Skip("sin git en el PATH")
	}
	if gitReal, err = filepath.Abs(gitReal); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	log = filepath.Join(dir, "llamadas.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + log + "'\nexec '" + gitReal + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, log
}

// lcnCorrer corre el binario con el git de prueba primero en el PATH y
// devuelve la salida y las llamadas a git de esa corrida.
func lcnCorrer(t *testing.T, bin, dir, gitDir, log string, args ...string) (bxSalida, []string) {
	t.Helper()
	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HOOM_TASK=") || strings.HasPrefix(kv, "PATH=") {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	cmd.Env = append(cmd.Env, "PATH="+gitDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if cmd.ProcessState == nil {
		t.Fatalf("no pude ejecutar hoom %v: %v", args, err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var ll []string
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) != "" {
			ll = append(ll, l)
		}
	}
	return bxSalida{exit: cmd.ProcessState.ExitCode(), stdout: out.String(), stderr: errb.String()}, ll
}

// lcnNombran son las llamadas que nombran el commit sha (entero o sus
// primeros 12).
func lcnNombran(ll []string, sha string) []string {
	var out []string
	for _, l := range ll {
		if strings.Contains(l, sha) || strings.Contains(l, sha[:12]) {
			out = append(out, l)
		}
	}
	return out
}

func lcnTarjetas(t *testing.T, ca string, r bxSalida) map[string]Card {
	t.Helper()
	if r.exit != 0 {
		t.Fatalf("%s: hoom board --json sale con 0: %d\n%s\n%s", ca, r.exit, r.stdout, r.stderr)
	}
	var b bxTablero
	if err := json.Unmarshal([]byte(r.stdout), &b); err != nil {
		t.Fatalf("%s: hoom board --json es JSON: %v\n%s", ca, err, r.stdout)
	}
	out := map[string]Card{}
	for _, col := range b.Columns {
		for _, c := range col.Cards {
			out[c.Slug] = c
		}
	}
	return out
}

// CA-832: con una tarjeta con hecho_en y una historica sostenida, las dos con
// reviews y con commits de codigo despues de ellas, el tablero (hoom board
// --json y la tarjeta con hoom item show) no lanza ningun git que nombre el
// commit de esas reviews; las dos estan en Hecho con review_id "". La
// tarjeta abierta y la historica no sostenida, con reviews, si calculan sus
// colas. Reabiertas, la de hecho_en y la historica tambien.
func TestCA832_ElTableroNoCalculaColasDeLasTarjetasCerradas(t *testing.T) {
	bin := bxBinario(t)
	gitDir, log := lcnGitFalso(t)
	root, ts := lcnProyecto(t)

	r, ll := lcnCorrer(t, bin, root, gitDir, log, "board", "--json")
	cards := lcnTarjetas(t, "CA-832", r)
	if len(ll) == 0 {
		t.Fatalf("CA-832: el tablero lanza git por el PATH: el git de prueba no registro ninguna llamada")
	}
	for _, s := range []string{"cerrada", "historica"} {
		if n := lcnNombran(ll, ts[s].rec.Hasta); len(n) != 0 {
			t.Fatalf("CA-832: el tablero no lanza git por las reviews de la tarjeta cerrada %s (commit %s):\n%s",
				s, ts[s].rec.Hasta, strings.Join(n, "\n"))
		}
		c, ok := cards[s]
		if !ok {
			t.Fatalf("CA-832: el tablero trae la tarjeta %s:\n%s", s, r.stdout)
		}
		if c.Column != ColHecho || c.Evidence.ReviewID != "" {
			t.Fatalf("CA-832: la tarjeta cerrada %s esta en Hecho con review_id \"\": columna %s, review_id %q (missing %q)",
				s, c.Column, c.Evidence.ReviewID, c.Missing)
		}
	}
	if !cards["historica"].Historica {
		t.Fatalf("CA-832: fixture: la historica se sostiene (Hecho con la marca historica): %+v", cards["historica"])
	}
	for _, s := range []string{"abierta", "caida"} {
		if n := lcnNombran(ll, ts[s].rec.Hasta); len(n) == 0 {
			t.Fatalf("CA-832: la tarjeta %s (abierta o historica no sostenida) calcula sus colas como hoy: ningun git nombra el commit %s de su review:\n%s",
				s, ts[s].rec.Hasta, strings.Join(ll, "\n"))
		}
		if c := cards[s]; c.Column == ColHecho {
			t.Fatalf("CA-832: fixture: la tarjeta %s no esta en Hecho: %+v", s, c)
		}
	}

	// la tarjeta de una cerrada tampoco
	for _, s := range []string{"cerrada", "historica"} {
		r, ll := lcnCorrer(t, bin, root, gitDir, log, "item", "show", s, "--json")
		if r.exit != 0 {
			t.Fatalf("CA-832: hoom item show %s --json sale con 0: %d\n%s\n%s", s, r.exit, r.stdout, r.stderr)
		}
		if n := lcnNombran(ll, ts[s].rec.Hasta); len(n) != 0 {
			t.Fatalf("CA-832: la tarjeta de %s (hoom item show) no lanza git por sus reviews:\n%s", s, strings.Join(n, "\n"))
		}
		var show struct {
			Card map[string]any `json:"card"`
		}
		if err := json.Unmarshal([]byte(r.stdout), &show); err != nil || show.Card == nil {
			t.Fatalf("CA-832: hoom item show %s --json trae la tarjeta: %v\n%s", s, err, r.stdout)
		}
		if ev, _ := show.Card["evidence"].(map[string]any); ev == nil || ev["review_id"] != "" {
			t.Fatalf("CA-832: la tarjeta cerrada %s trae review_id \"\": %v", s, show.Card["evidence"])
		}
	}

	// reabiertas: sin hecho_en, y con un historico que ya no se sostiene
	bdItemArchivo(t, root, "cerrada", "Cerrada", "")
	bdEscribir(t, root, ".hoom/items/historica.yaml", htItemYAML("Historica", "feature", item.HistoricoVeredicto(lcnFantasma)))
	r, ll = lcnCorrer(t, bin, root, gitDir, log, "board", "--json")
	cards = lcnTarjetas(t, "CA-832", r)
	for _, s := range []string{"cerrada", "historica"} {
		if cards[s].Column == ColHecho {
			t.Fatalf("CA-832: fixture: reabierta, %s deja Hecho: %+v", s, cards[s])
		}
		if n := lcnNombran(ll, ts[s].rec.Hasta); len(n) == 0 {
			t.Fatalf("CA-832: reabierta, la tarjeta %s calcula sus colas: algun git nombra el commit %s de su review:\n%s",
				s, ts[s].rec.Hasta, strings.Join(ll, "\n"))
		}
	}
}

// CA-833: el review_id de una tarjeta con hecho_en es "" aunque su ultima
// review cubra HEAD (CardFor, Build y su JSON); el de la misma tarjeta
// abierta, en el mismo caso, es el id de esa review.
func TestCA833_ReviewIDDeUnaTarjetaConHechoEnEsVacio(t *testing.T) {
	tj := rdGrande(t)
	r := tj.completa(t, "20260922T160000_c833aa")
	rdCuenta(t, "CA-833 (abierta)", "review completa hasta el HEAD", tj.card(t), r.ID)
	b, err := Build(tj.root, "main", "high", time.Now().UTC())
	if err != nil {
		t.Fatalf("CA-833: Build: %v", err)
	}
	if c := bdCard(t, b, bdSlug); c.Evidence.ReviewID != r.ID {
		t.Fatalf("CA-833: abierta, Build da el review_id %s: %+v", r.ID, c.Evidence)
	}

	if ok, err := item.MarkDone(tj.root, bdSlug, tj.head(t), time.Now().UTC()); err != nil || !ok {
		t.Fatalf("fixture: MarkDone: %v %v", ok, err)
	}
	c := tj.card(t)
	if c.Column != ColHecho {
		t.Fatalf("CA-833: con hecho_en la tarjeta esta en Hecho: %s", c.Column)
	}
	if c.Evidence.ReviewID != "" {
		t.Fatalf("CA-833: el review_id de una tarjeta con hecho_en es \"\" aunque su ultima review (%s) cubra HEAD: %q", r.ID, c.Evidence.ReviewID)
	}
	b, err = Build(tj.root, "main", "high", time.Now().UTC())
	if err != nil {
		t.Fatalf("CA-833: Build: %v", err)
	}
	if c := bdCard(t, b, bdSlug); c.Column != ColHecho || c.Evidence.ReviewID != "" {
		t.Fatalf("CA-833: Build: la tarjeta con hecho_en esta en Hecho con review_id \"\": %s %q", c.Column, c.Evidence.ReviewID)
	}
	raw, err := JSONBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	var js struct {
		Columns []struct {
			Cards []struct {
				Slug     string         `json:"slug"`
				Evidence map[string]any `json:"evidence"`
			} `json:"cards"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(raw, &js); err != nil {
		t.Fatal(err)
	}
	hallada := false
	for _, col := range js.Columns {
		for _, card := range col.Cards {
			if card.Slug == bdSlug {
				hallada = true
				if v, ok := card.Evidence["review_id"]; !ok || v != "" {
					t.Fatalf("CA-833: el JSON de la tarjeta con hecho_en trae \"review_id\": \"\": %v", card.Evidence)
				}
			}
		}
	}
	if !hallada {
		t.Fatalf("CA-833: el JSON trae la tarjeta %s:\n%s", bdSlug, raw)
	}
}
