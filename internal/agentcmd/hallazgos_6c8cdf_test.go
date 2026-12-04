// Hallazgo 6c8cdf (lo-archivado-se-lee): un rol que crea el suelto de un
// hallazgo que solo existe archivado lo pisa (el suelto cuenta sobre el
// archivado), asi que es manipulacion aunque no toque .hoom/archivo.
package agentcmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hoomdev/hoomai/internal/agents"
)

func TestHallazgo_6c8cdf_ElSueltoDeUnArchivadoEsManipulacion(t *testing.T) {
	qcLimpiarEntorno(t)
	root := repo(t)
	id := laxHallazgo(t, root)
	laxArchivar(t, root, laxPrevia, id)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "archivo de tarea")
	ruta := ".hoom/findings/" + id + ".json"
	for _, ignorado := range []bool{false, true} {
		if ignorado {
			write(t, root, ".git/info/exclude", ".hoom/findings/\n")
		}
		before := Take(root, "main")
		write(t, root, ruta, `{"id":"`+id+`","task":"otra"}`)
		after := Take(root, "main")
		res := Gate(root, "main", "", agents.Roles()[0], before, after, PolicyFor(nil, agents.Roles()[0]), nil)
		ok := false
		for _, v := range res.Violations {
			ok = ok || (v.Path == ruta && v.Rule == RuleTampering && v.Detail == detalleArchivada)
		}
		if !ok || !res.Tampering {
			t.Fatalf("ignorado=%v: crear el suelto de un archivado es manipulacion: %+v", ignorado, res.Violations)
		}
		if err := os.Remove(filepath.Join(root, ruta)); err != nil {
			t.Fatal(err)
		}
	}
}
