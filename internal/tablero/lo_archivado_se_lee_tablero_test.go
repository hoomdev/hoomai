// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre el
// tablero de la terminal (CA-848): con el registro de review de la tarjeta
// solo archivado, el detalle que lee DatosDe nombra su ruta como
// `<archivo>:<linea> (<ruta>)` y la linea de review del tablero lo muestra
// asi; con la review suelta, como hoy.
//
// Usa ttProyecto/ttDatosDe de tt_datos_test.go y los fixtures del modelo.
// Escritos desde el spec, sin leer la implementacion. Todo identificador
// lleva el prefijo lam.
package tablero_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/tablero"
)

type lamRegistro struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// lamReview escribe en root un registro de review de task con las 4 lentes;
// devuelve su ruta relativa.
func lamReview(t *testing.T, root, id, task string) string {
	t.Helper()
	rel := ".hoom/reviews/" + id + ".json"
	ttArchivo(t, root, rel, `{
  "id": "`+id+`",
  "created_at": "2026-11-08T11:30:00Z",
  "task": "`+task+`",
  "spec": ".hoom/specs/`+task+`.md",
  "fingerprint": "abc",
  "verdict_id": "v1",
  "verdict": "green",
  "lenses": ["risk", "reliability", "resilience", "readability"],
  "provider": "codex",
  "writer": "claude",
  "cross": "cruzada",
  "findings": []
}
`)
	return rel
}

// lamArchivar mueve los registros sueltos rels de root al archivo de tarea
// archivo, una linea por registro en ese orden; devuelve la linea de cada
// uno.
func lamArchivar(t *testing.T, root, archivo string, rels ...string) map[string]int {
	t.Helper()
	var b strings.Builder
	lineas := map[string]int{}
	for i, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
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
	ttArchivo(t, root, archivo, b.String())
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	return lineas
}

// lamPantalla es la pantalla (sin SGR) del tablero de d con la tarjeta datos
// elegida y su detalle leido, en una pantalla donde entra todo.
func lamPantalla(t *testing.T, d tablero.Datos) []string {
	t.Helper()
	b, err := d.Tablero()
	if err != nil {
		t.Fatalf("CA-848: Tablero: %v", err)
	}
	m := tablero.Nuevo(ttConfig(400, 200, true))
	m.Leer(tablero.Lectura{Ahora: ttAhora, Tablero: b})
	tv3aElegir(t, m, "datos")
	det := d.Detalle("datos")
	if det.Err != nil {
		t.Fatalf("CA-848: el detalle de datos: %v", det.Err)
	}
	m.LeerDetalle(det)
	return ttLimpia(m)
}

// CA-848: la review de la tarjeta, suelta y despues solo archivada (en la
// linea 2 del archivo de tarea, despues de la review de otra tarea): el
// detalle la nombra como hoy y despues como `<archivo>:<linea> (<ruta>)`, y
// la linea de review del tablero la muestra asi; la linea que mostraba la
// ruta suelta muestra ahora la forma de lo archivado en su lugar.
func TestCA848_LineaDeReviewDelTableroConLaReviewArchivada(t *testing.T) {
	root, _ := ttProyecto(t)
	const id = "20261108T113000_ab12cd"
	otra := lamReview(t, root, "20261108T112000_cd34ef", "otra")
	rel := lamReview(t, root, id, "datos")

	d := ttDatosDe(t, root)
	det := d.Detalle("datos")
	if det.Err != nil || !reflect.DeepEqual(det.Detalle.Paths.Reviews, []string{rel}) {
		t.Fatalf("CA-848: con la review suelta, el detalle la nombra como hoy (%s): %q %v", rel, det.Detalle.Paths.Reviews, det.Err)
	}
	suelta := lamPantalla(t, d)
	for _, l := range suelta {
		if strings.Contains(l, ".jsonl") {
			t.Fatalf("CA-848: sin archivo de tarea el tablero no muestra la forma de lo archivado: %q", l)
		}
	}

	const archivo = ".hoom/archivo/2026/datos.jsonl"
	lineas := lamArchivar(t, root, archivo, otra, rel)
	forma := fmt.Sprintf("%s:%d (%s)", archivo, lineas[rel], rel)
	d = ttDatosDe(t, root)
	det = d.Detalle("datos")
	if det.Err != nil || !reflect.DeepEqual(det.Detalle.Paths.Reviews, []string{forma}) {
		t.Fatalf("CA-848: con la review solo archivada, el detalle la nombra %q: %q %v", forma, det.Detalle.Paths.Reviews, det.Err)
	}
	if len(det.Detalle.Reviews) != 1 || det.Detalle.Reviews[0].ID != id {
		t.Fatalf("CA-848: la review archivada se lee como la suelta: %+v", det.Detalle.Reviews)
	}
	archivada := lamPantalla(t, d)
	hay := false
	for _, l := range archivada {
		if strings.Contains(l, forma) {
			hay = true
		}
	}
	if !hay {
		t.Fatalf("CA-848: la linea de review del tablero muestra %q:\n%s", forma, strings.Join(archivada, "\n"))
	}
	// la ruta de la review solo aparece dentro de la forma de lo archivado:
	// nunca sola, como si existiera suelta
	for _, l := range archivada {
		if strings.Count(l, rel) != strings.Count(l, forma) {
			t.Fatalf("CA-848: la review que solo existe archivada no se muestra con su ruta suelta sola: %q", l)
		}
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
		t.Fatalf("CA-848: leer el tablero no escribe un suelto en una ruta archivada: %s", rel)
	}
}
