// Hallazgo 00ea4e (lo-archivado-se-lee): la tarjeta muestra un registro
// solo archivado como <archivo>:<linea> (<ruta>), y guardarla commitea su
// archivo de tarea, no esa referencia.
package itemcmd

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/finding"
)

func TestHallazgo_00ea4e_GuardarCommiteaElArchivoDeTarea(t *testing.T) {
	root := icRepo(t)
	icEscribir(t, root, ".hoom/items/demo.yaml", icItemYAML("Demo", "2026-12-03T10:00:00Z", ""))
	icGit(t, root, "add", "-A")
	icGit(t, root, "commit", "-q", "-m", "item demo")
	f, err := finding.Register(root, "main", finding.Draft{Severity: "low", Lens: "risk", Description: "de demo",
		Author: "reviewer", Task: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	const arch = ".hoom/archivo/2026/x.jsonl"
	lamArchivar(t, root, arch, ".hoom/findings/"+f.ID+".json")
	res, err := Save(root, "main", "high", "demo", nil)
	if err != nil {
		t.Fatalf("guardar la tarjeta con un hallazgo solo archivado: %v", err)
	}
	if len(res.Commits) != 1 {
		t.Fatalf("un commit: %+v", res)
	}
	out, err := exec.Command("git", "-C", root, "status", "--porcelain", "--", arch).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("el archivo de tarea queda commiteado: %q (%v)", out, err)
	}
}
