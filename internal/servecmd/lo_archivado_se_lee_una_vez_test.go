// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee-una-vez.md en
// internal/servecmd:
//
//   - CA-886: un mismo servidor del Studio da en GET /api/board los mismos
//     bytes que `hoom board --json` antes de sellar una tarea en Hecho,
//     despues de sellarla sin commitear (sellado.Sellar) y despues del commit
//     (asi como tras un segundo sellado que modifica el archivo de tarea ya
//     cacheado).
//
// Escritos desde el spec y los helpers de tablero_test.go y servecmd_v2_test.go,
// sin leer la implementacion. Todo identificador privado lleva el prefijo luv.
package servecmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/sellado"
)

func luvHoomBin(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		return ""
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return ""
	}
	bin := filepath.Join(t.TempDir(), "hoom")
	cmd := exec.Command(goBin, "build", "-o", bin, "github.com/hoomdev/hoomai/cmd/hoom")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("no pude compilar hoom para CA-886: %v\n%s", err, out)
	}
	return bin
}

// luvCLIBoard obtiene los bytes de `hoom board --json` desde un proceso nuevo
// del binario real (o, con -short, desde boardcmd.Build con
// HOOM_ARCHIVO_SIN_CACHE=1 para no compartir cache en memoria con el Server).
func luvCLIBoard(t *testing.T, bin, dir string) []byte {
	t.Helper()
	if bin != "" {
		cmd := exec.Command(bin, "board", "--json")
		cmd.Dir = dir
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "HOOM_ROLE=") || strings.HasPrefix(kv, "HOOM_RUN=") ||
				strings.HasPrefix(kv, "HOOM_PROVIDER=") || strings.HasPrefix(kv, "HOOM_TASK=") ||
				strings.HasPrefix(kv, "HOOM_ARCHIVO_SIN_CACHE=") {
				continue
			}
			cmd.Env = append(cmd.Env, kv)
		}
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			t.Fatalf("CA-886: hoom board --json fallo: %v\nstdout: %s\nstderr: %s", err, out.String(), errb.String())
		}
		return out.Bytes()
	}

	prev, had := os.LookupEnv("HOOM_ARCHIVO_SIN_CACHE")
	_ = os.Setenv("HOOM_ARCHIVO_SIN_CACHE", "1")
	defer func() {
		if had {
			_ = os.Setenv("HOOM_ARCHIVO_SIN_CACHE", prev)
		} else {
			_ = os.Unsetenv("HOOM_ARCHIVO_SIN_CACHE")
		}
	}()
	b, err := boardcmd.Build(dir, "main", tbBlockOn, time.Now().UTC())
	if err != nil {
		t.Fatalf("CA-886: boardcmd.Build: %v", err)
	}
	raw, err := boardcmd.JSONBytes(b)
	if err != nil {
		t.Fatalf("CA-886: boardcmd.JSONBytes: %v", err)
	}
	return raw
}

type luvDetallePaths struct {
	Paths struct {
		Verdict  string   `json:"verdict"`
		Findings []string `json:"findings"`
		Reviews  []string `json:"reviews"`
	} `json:"paths"`
}

func luvDetalle(t *testing.T, s *Server, slug string) luvDetallePaths {
	t.Helper()
	rec := tbGET(t, s, "/api/board/"+slug)
	if rec.Code != http.StatusOK {
		t.Fatalf("CA-886: GET /api/board/%s respondio %d: %s", slug, rec.Code, rec.Body.String())
	}
	var d luvDetallePaths
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatalf("CA-886: detalle JSON de %s: %v\n%s", slug, err, rec.Body.String())
	}
	return d
}

func luvExigirParidadBoard(t *testing.T, momento, bin, dir string, s *Server) []byte {
	t.Helper()
	rec := tbGET(t, s, "/api/board")
	if rec.Code != http.StatusOK {
		t.Fatalf("CA-886 (%s): GET /api/board respondio %d: %s", momento, rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("CA-886 (%s): Content-Type JSON: %q", momento, rec.Header().Get("Content-Type"))
	}
	cli := luvCLIBoard(t, bin, dir)
	got := bytes.TrimSpace(rec.Body.Bytes())
	want := bytes.TrimSpace(cli)
	if !bytes.Equal(got, want) {
		t.Fatalf("CA-886 (%s): GET /api/board difiere de hoom board --json:\napi: %s\ncli: %s", momento, got, want)
	}
	return got
}

// CA-886: un mismo servidor del Studio da en GET /api/board los mismos bytes
// que hoom board --json (a) antes de sellar una tarea en Hecho, (b) despues
// de sellarla sin commitear (sellado.Sellar) y (c) despues de commitear el
// sellado; y tambien tras un segundo sellado sobre el mismo archivo ya
// cacheado.
func TestCA886_StudioBoardVeSelladoSinCommitearYCommiteado(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	bin := luvHoomBin(t)
	dir := tbProyecto(t)

	// Tarjeta en Hecho lista para sellar, con spec, aprobacion, veredicto,
	// hallazgo cerrado y review, mas otra tarjeta abierta. Todo commiteado.
	const slug = "cerrada"
	tbItem(t, dir, slug, "hecho_en: 2026-11-30T10:00:00Z\ncommit_final: 3f2a1b4c5d6e7f8091a2b3c4d5e6f708192a3b4c\n")
	tbEscribir(t, dir, ".hoom/specs/"+slug+".md", tbSpecTexto("- CA-1: algo. [verifica: true]", true))
	tbItem(t, dir, "abierta", "")
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "items y spec")

	tbAprobar(t, dir, slug)
	v := tbVeredicto(t, dir, slug)
	f1, err := finding.Register(dir, "main", finding.Draft{
		Severity:    "high",
		Lens:        "risk",
		File:        "app.go",
		Description: "hallazgo inicial de cerrada",
		Author:      "reviewer@codex",
		Task:        slug,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := finding.Resolve(dir, f1.ID, finding.StatusRefuted, "TestCA886 lo tumba", "writer"); err != nil {
		t.Fatal(err)
	}
	rvID := "20261121T101500_a00886"
	if _, err := reviewcmd.WriteRecord(dir, reviewcmd.Record{
		ID:          rvID,
		CreatedAt:   time.Date(2026, 11, 21, 10, 15, 0, 0, time.UTC),
		Task:        slug,
		Spec:        ".hoom/specs/" + slug + ".md",
		Fingerprint: "h",
		VerdictID:   v.ID,
		Verdict:     "green",
		Lenses:      []string{"risk"},
		Provider:    "codex",
		Writer:      "claude",
		Cross:       reviewcmd.CrossYes,
		Findings:    []string{},
		Usage:       []reviewcmd.LensUsage{},
		Runs:        []reviewcmd.LensRun{},
		Cobertura:   reviewcmd.CoberturaCompleta,
		Base:        "main",
	}); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "evidencia lista para sellar")

	// UN mismo servidor del Studio para todos los momentos.
	s := newServer(t, dir)

	// (a) Antes de sellar.
	luvExigirParidadBoard(t, "antes de sellar", bin, dir, s)
	detAntes := luvDetalle(t, s, slug)
	if detAntes.Paths.Verdict != ".hoom/verdicts/"+v.ID+".json" {
		t.Fatalf("CA-886 (antes de sellar): fixture: paths.verdict suelto esperado, fue %q", detAntes.Paths.Verdict)
	}

	// Sellar sin commitear en el mismo proceso.
	selloAt := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	if _, err := sellado.Sellar(dir, slug, selloAt); err != nil {
		t.Fatalf("CA-886: sellado.Sellar(%s): %v", slug, err)
	}
	const relArchivo = ".hoom/archivo/2026/" + slug + ".jsonl"
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(relArchivo))); err != nil {
		t.Fatalf("CA-886: fixture: sellado.Sellar debio crear %s: %v", relArchivo, err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".hoom", "verdicts", v.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("CA-886: fixture: el veredicto suelto debio moverse al archivo de tarea: %v", err)
	}

	// (b) Despues de sellar sin commitear, sobre el MISMO servidor.
	luvExigirParidadBoard(t, "despues de sellar sin commitear", bin, dir, s)
	detSinCommit := luvDetalle(t, s, slug)
	if !strings.HasPrefix(detSinCommit.Paths.Verdict, relArchivo+":") ||
		!strings.Contains(detSinCommit.Paths.Verdict, "(.hoom/verdicts/"+v.ID+".json)") {
		t.Fatalf("CA-886 (sin commitear): el mismo servidor debe ver el veredicto ya archivado en %s, dio %q",
			relArchivo, detSinCommit.Paths.Verdict)
	}

	// Commitear el sellado.
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "sella cerrada")

	// (c) Despues de commitear el sellado, sobre el MISMO servidor.
	bodyC := luvExigirParidadBoard(t, "despues de commitear el sellado", bin, dir, s)
	var tab struct {
		Columns []struct {
			ID    string `json:"id"`
			Cards []struct {
				Slug     string   `json:"slug"`
				Unsynced []string `json:"unsynced"`
			} `json:"cards"`
		} `json:"columns"`
	}
	if err := json.Unmarshal(bodyC, &tab); err != nil {
		t.Fatal(err)
	}
	hallada := false
	for _, col := range tab.Columns {
		for _, c := range col.Cards {
			if c.Slug == slug {
				hallada = true
				if col.ID != boardcmd.ColHecho || len(c.Unsynced) != 0 {
					t.Fatalf("CA-886 (commiteado): %s debe estar en hecho con unsynced vacio: col=%s unsynced=%q",
						slug, col.ID, c.Unsynced)
				}
			}
		}
	}
	if !hallada {
		t.Fatalf("CA-886 (commiteado): falta la tarjeta %s en /api/board:\n%s", slug, bodyC)
	}

	// (d) Caso limite: segundo sellado sobre el mismo archivo ya cacheado
	// (anexar un nuevo hallazgo cerrado), sin commitear y luego commiteado.
	f2, err := finding.Register(dir, "main", finding.Draft{
		Severity:    "low",
		Lens:        "risk",
		File:        "app.go",
		Description: "segundo hallazgo de cerrada",
		Author:      "reviewer@codex",
		Task:        slug,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := finding.Resolve(dir, f2.ID, finding.StatusRefuted, "TestCA886 segundo cierre", "writer"); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "segundo hallazgo cerrado")

	if _, err := sellado.Sellar(dir, slug, selloAt); err != nil {
		t.Fatalf("CA-886 (segundo sellado): sellado.Sellar(%s): %v", slug, err)
	}
	luvExigirParidadBoard(t, "segundo sellado sin commitear", bin, dir, s)
	det2 := luvDetalle(t, s, slug)
	vioF2 := false
	for _, p := range det2.Paths.Findings {
		if strings.HasPrefix(p, relArchivo+":") && strings.Contains(p, "(.hoom/findings/"+f2.ID+".json)") {
			vioF2 = true
			break
		}
	}
	if !vioF2 {
		t.Fatalf("CA-886 (segundo sellado): el mismo servidor debe ver el segundo hallazgo archivado en %s: %q",
			relArchivo, det2.Paths.Findings)
	}

	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "commit", "-q", "-m", "commitea segundo sellado")
	luvExigirParidadBoard(t, "segundo sellado commiteado", bin, dir, s)
}
