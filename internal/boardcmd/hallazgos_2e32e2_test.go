// Hallazgo 2e32e2 (lo-archivado-se-lee): solo el borrado del commit que
// mueve un registro a un archivo de tarea deja de ser una entrada; un
// borrado anterior de esa misma ruta sigue en la historia.
package boardcmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHallazgo_2e32e2_ArchivarNoBorraUnBorradoAnterior(t *testing.T) {
	root := bdRepo(t, "")
	d0 := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	h := func(n float64) time.Time { return d0.Add(time.Duration(n * float64(time.Hour))) }
	bdItemArchivo(t, root, bdSlug, "Precios", "")
	bdEscribir(t, root, bdSpec, hiSpecV1)
	hiCommit(t, root, "item y spec", h(0), "")
	aprob := hiAprobar(t, root, bdSlug, hiFirmante, h(1))
	hiCommit(t, root, "aprueba", h(1), "")
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(aprob)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(aprob))); err != nil {
		t.Fatal(err)
	}
	hiCommit(t, root, "borra la aprobacion", h(2), "")
	bdEscribir(t, root, aprob, string(raw))
	hiCommit(t, root, "aprueba de nuevo", h(3), "")
	antes := hiTimeline(t, "2e32e2", root)
	if n := len(hiDeKind(antes, KindAprobacion)); n != 3 {
		t.Fatalf("fixture: tres entradas de aprobacion (A, D, A), hay %d:\n%s", n, hiListado(antes))
	}
	lamArchivar(t, root, ".hoom/archivo/2026/precios.jsonl", true, aprob)
	hiCommit(t, root, "archiva la aprobacion", h(4), "")
	lamMismaHistoria(t, "archivar la aprobacion vigente", antes, hiTimeline(t, "2e32e2", root))
}
