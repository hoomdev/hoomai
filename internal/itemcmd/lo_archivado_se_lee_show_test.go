// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md contra el
// BINARIO: `hoom item show <slug>` (texto y --json) con los registros de la
// tarjeta archivados (CA-848). La salida, el stderr y el exit son los de
// todo suelto, salvo la ruta de cada registro que solo existe archivado, que
// se muestra como `<archivo>:<linea> (<ruta>)` exactamente donde antes se
// mostraba `<ruta>`; y el JSON muestra al menos una. Leer no escribe nada:
// ningun suelto reaparece en una ruta archivada.
//
// Usa ixBinario/ixCorrer de e2e_test.go y icRepo/icEscribir de
// itemcmd_test.go. Escritos desde el spec, sin leer la implementacion. Todo
// identificador lleva el prefijo lam.
package itemcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/verdict"
)

type lamRegistro struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// lamArchivar mueve los registros sueltos rels de dir al archivo de tarea
// archivo (relativo a dir): una linea por registro, en ese orden, con sus
// bytes tal cual. Devuelve la linea (desde 1) de cada uno.
func lamArchivar(t *testing.T, dir, archivo string, rels ...string) map[string]int {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(archivo))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	lineas := map[string]int{}
	for i, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("fixture: el registro suelto %s existe: %v", rel, err)
		}
		sum := sha256.Sum256(raw)
		line, err := json.Marshal(lamRegistro{Ruta: rel, SHA256: hex.EncodeToString(sum[:]), Texto: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
		lineas[rel] = i + 1
	}
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	return lineas
}

const (
	lamSlug = "precios"
	lamSpec = ".hoom/specs/precios.md"
)

// lamTarjeta arma la tarjeta precios con la raiz como arbol de evidencia:
// spec aprobado, un veredicto verde viejo (y codigo commiteado despues, asi
// el veredicto queda vencido y la tarjeta lo nombra), un hallazgo resuelto,
// uno medium abierto y un registro de review, todo commiteado. Devuelve las
// rutas de los registros.
func lamTarjeta(t *testing.T) (root string, rels []string) {
	t.Helper()
	root = icRepo(t)
	icEscribir(t, root, ".hoom/items/"+lamSlug+".yaml", icItemYAML("Precios", "2026-09-22T15:04:05Z", ""))
	icEscribir(t, root, lamSpec, "# Spec: precios\n\n## Objetivo\nx\n\n## No-goals\nx\n\n## Contratos\nx\n\n## Casos limite\nx\n\n"+
		"## Criterios de aceptacion\n\n- CA-1: algo. [verifica: true]\n\n## Decisiones\nx\n\n## Riesgos\nx\n")
	if _, _, err := approval.Approve(root, filepath.Join(root, filepath.FromSlash(lamSpec))); err != nil {
		t.Fatalf("fixture: aprobar: %v", err)
	}
	v := &verdict.Verdict{Project: "demo", CreatedAt: time.Date(2026, 9, 23, 10, 0, 0, 0, time.UTC), Spec: lamSpec,
		Git: gitx.Snapshot(root, "main"), Gates: []verdict.GateResult{{Name: "test", Required: true, Status: verdict.StatusPass}}}
	v.Finalize()
	if _, err := verdict.Write(root, v); err != nil {
		t.Fatal(err)
	}
	cerrado, err := finding.Register(root, "main", finding.Draft{Severity: "low", Lens: "risk", File: "app.go",
		Description: "resuelto de precios", Author: "reviewer@test", Task: lamSlug})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := finding.Resolve(root, cerrado.ID, "refutado", "el test TestX lo tumba", "Ana"); err != nil {
		t.Fatal(err)
	}
	abierto, err := finding.Register(root, "main", finding.Draft{Severity: "medium", Lens: "risk", File: "app.go",
		Description: "pendiente de precios", Author: "reviewer@test", Task: lamSlug})
	if err != nil {
		t.Fatal(err)
	}
	const rvID = "20260923T110000_ab12cd"
	icEscribir(t, root, ".hoom/reviews/"+rvID+".json", `{
  "id": "`+rvID+`",
  "created_at": "2026-09-23T11:00:00Z",
  "task": "`+lamSlug+`",
  "spec": "`+lamSpec+`",
  "fingerprint": "abc",
  "verdict_id": "`+v.ID+`",
  "verdict": "green",
  "lenses": ["risk", "reliability", "resilience", "readability"],
  "provider": "codex",
  "writer": "claude",
  "cross": "cruzada",
  "findings": []
}
`)
	icGit(t, root, "add", "-A")
	icGit(t, root, "commit", "-q", "-m", "la tarjeta con su evidencia")
	icEscribir(t, root, "app.go", "package app\n\nfunc Despues() {}\n")
	icGit(t, root, "add", "-A")
	icGit(t, root, "commit", "-q", "-m", "codigo despues del verde")

	entradas, _ := os.ReadDir(filepath.Join(root, ".hoom", "approvals"))
	var aprob string
	for _, e := range entradas {
		if strings.HasPrefix(e.Name(), lamSlug+"_") {
			aprob = ".hoom/approvals/" + e.Name()
		}
	}
	if aprob == "" {
		t.Fatal("fixture: no encontre la aprobacion de precios")
	}
	rels = []string{aprob, ".hoom/verdicts/" + v.ID + ".json", ".hoom/findings/" + cerrado.ID + ".json",
		".hoom/findings/" + cerrado.ID + ".res.json", ".hoom/findings/" + abierto.ID + ".json", ".hoom/reviews/" + rvID + ".json"}
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("fixture: el registro %s existe suelto: %v", rel, err)
		}
	}
	return root, rels
}

// lamReemplazar pone en s, donde dice la ruta suelta de cada registro, la
// forma de lo archivado.
func lamReemplazar(s, archivo string, lineas map[string]int) string {
	pares := []string{}
	for rel, n := range lineas {
		pares = append(pares, rel, fmt.Sprintf("%s:%d (%s)", archivo, n, rel))
	}
	return strings.NewReplacer(pares...).Replace(s)
}

// CA-848: `hoom item show <slug>` y `hoom item show <slug> --json` con todos
// los registros de la tarjeta solo archivados dan la salida de todo suelto
// con cada ruta suelta cambiada por `<archivo>:<linea> (<ruta>)`, el mismo
// stderr (con el mismo cambio) y el mismo exit; el JSON muestra al menos una
// ruta archivada; y leer no escribe ningun suelto.
func TestCA848_ItemShowMuestraLaRutaDeLoArchivado(t *testing.T) {
	bin := ixBinario(t)
	root, rels := lamTarjeta(t)
	sueltoTxt := ixCorrer(t, bin, root, "item", "show", lamSlug)
	sueltoJS := ixCorrer(t, bin, root, "item", "show", lamSlug, "--json")
	if sueltoTxt.exit != 0 || sueltoJS.exit != 0 {
		t.Fatalf("CA-848: fixture: item show sale 0 con todo suelto: %d %d\n%s%s", sueltoTxt.exit, sueltoJS.exit, sueltoTxt.stderr, sueltoJS.stderr)
	}
	for _, s := range []ixSalida{sueltoTxt, sueltoJS} {
		if strings.Contains(s.stdout+s.stderr, ".jsonl") {
			t.Fatalf("CA-848: sin .hoom/archivo/ nada se muestra con la forma de lo archivado:\n%s%s", s.stdout, s.stderr)
		}
	}

	const archivo = ".hoom/archivo/2026/precios.jsonl"
	lineas := lamArchivar(t, root, archivo, rels...)
	icGit(t, root, "add", "-A")
	icGit(t, root, "commit", "-q", "-m", "sella la tarjeta")
	archTxt := ixCorrer(t, bin, root, "item", "show", lamSlug)
	archJS := ixCorrer(t, bin, root, "item", "show", lamSlug, "--json")

	for _, c := range []struct {
		que             string
		suelto, archivo ixSalida
	}{{"hoom item show", sueltoTxt, archTxt}, {"hoom item show --json", sueltoJS, archJS}} {
		if c.archivo.exit != c.suelto.exit {
			t.Fatalf("CA-848: %s sale con el mismo exit con lo archivado: %d, fue %d\n%s", c.que, c.suelto.exit, c.archivo.exit, c.archivo.stderr)
		}
		if want := lamReemplazar(c.suelto.stdout, archivo, lineas); c.archivo.stdout != want {
			t.Fatalf("CA-848: %s da la salida de todo suelto, con cada ruta como <archivo>:<linea> (<ruta>):\n--- quiero ---\n%s\n--- fue ---\n%s",
				c.que, want, c.archivo.stdout)
		}
		if want := lamReemplazar(c.suelto.stderr, archivo, lineas); c.archivo.stderr != want {
			t.Fatalf("CA-848: %s da el mismo stderr, sin avisos nuevos:\n--- quiero ---\n%s\n--- fue ---\n%s", c.que, want, c.archivo.stderr)
		}
	}
	hay := false
	for rel, n := range lineas {
		if strings.Contains(archJS.stdout, fmt.Sprintf("%s:%d (%s)", archivo, n, rel)) {
			hay = true
		}
	}
	if !hay {
		t.Fatalf("CA-848: hoom item show --json muestra la ruta de lo archivado como <archivo>:<linea> (<ruta>):\n%s", archJS.stdout)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(archJS.stdout), &m); err != nil || m["item"] == nil || m["card"] == nil {
		t.Fatalf("CA-848: item show --json sigue siendo {item, card}: %v\n%s", err, archJS.stdout)
	}
	for _, rel := range rels {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			t.Fatalf("CA-848: leer no escribe un suelto en una ruta archivada: reaparecio %s", rel)
		}
	}
}
