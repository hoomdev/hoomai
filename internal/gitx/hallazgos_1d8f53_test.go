// Hallazgo 1d8f53 (lo-archivado-se-lee): una aprobacion archivada se
// identifica en la huella como git identifica su suelto, con sus atributos
// (aca eol=lf sobre una aprobacion con CRLF): archivarla deja la huella
// igual.
package gitx

import (
	"strings"
	"testing"
)

func TestHallazgo_1d8f53_ArchivarUnaAprobacionCRLFDejaLaHuellaIgual(t *testing.T) {
	dir, _ := laxRepo(t)
	texto := strings.ReplaceAll(laxAprobacion("1"), "\n", "\r\n")
	write(t, dir, ".gitattributes", "*.json text eol=lf\n")
	write(t, dir, laxRutaAprob, texto)
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "aprobacion con CRLF")
	h1 := laxHuellas(t, "suelta", dir)
	write(t, dir, laxNueva, laxLineaDe(t, laxRutaAprob, texto))
	laxQuitar(t, dir, laxRutaAprob)
	if h := laxHuellas(t, "archivada", dir); h != h1 {
		t.Fatalf("archivar la aprobacion con sus mismos bytes deja la huella igual: %s -> %s", h1, h)
	}
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "archivar")
	if h := laxHuellas(t, "archivada y commiteada", dir); h != h1 {
		t.Fatalf("commitear el traslado deja la huella igual: %s -> %s", h1, h)
	}
}
