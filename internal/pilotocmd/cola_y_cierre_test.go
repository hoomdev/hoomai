package pilotocmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
)

func TestSeleccionarElegiblesColaYDisenar(t *testing.T) {
	b := boardcmd.Board{
		Columns: []boardcmd.BoardColumn{
			{
				ID: boardcmd.ColBacklog,
				Cards: []boardcmd.Card{
					{
						Slug: "b-sin-pedido", Column: boardcmd.ColBacklog,
						Item:    item.Item{Slug: "b-sin-pedido", Prioridad: "alta"},
						Actions: []boardcmd.Action{{ID: boardcmd.ActPedirArquitecto, Enabled: true}},
					},
					{
						Slug: "b-con-pedido", Column: boardcmd.ColBacklog,
						Item:    item.Item{Slug: "b-con-pedido", Prioridad: "media", Pedido: "Diseñar login"},
						Actions: []boardcmd.Action{{ID: boardcmd.ActPedirArquitecto, Enabled: true}},
					},
					{
						Slug: "b-bloqueada", Column: boardcmd.ColBacklog,
						Item:         item.Item{Slug: "b-bloqueada", Prioridad: "alta", Pedido: "Algo"},
						Dependencias: &boardcmd.Dependencias{Todas: []string{"otra"}, Faltan: []string{"otra"}, Lista: false},
						Actions:      []boardcmd.Action{{ID: boardcmd.ActPedirArquitecto, Enabled: true}},
					},
				},
			},
			{
				ID: boardcmd.ColWriter,
				Cards: []boardcmd.Card{
					{
						Slug: "w-auto", Column: boardcmd.ColWriter,
						Item:     item.Item{Slug: "w-auto", Prioridad: "alta", Auto: item.AutoHastaHumano},
						Evidence: boardcmd.CardEvidence{Source: boardcmd.SourceWorktree},
					},
					{
						Slug: "w-manual", Column: boardcmd.ColWriter,
						Item:     item.Item{Slug: "w-manual", Prioridad: "alta"},
						Evidence: boardcmd.CardEvidence{Source: boardcmd.SourceWorktree},
					},
				},
			},
		},
	}

	// Solo cola: elige w-auto, ignora manual y backlog.
	got := seleccionarElegibles(b, false, false, map[string]bool{}, map[string]bool{})
	if len(got) != 1 || got[0].slug != "w-auto" || got[0].modo != "piloto" {
		t.Fatalf("solo cola inesperado: %+v", got)
	}

	// Solo disenar: elige b-con-pedido, ignora sin pedido, bloqueada y w-auto.
	got = seleccionarElegibles(b, true, true, map[string]bool{}, map[string]bool{})
	if len(got) != 1 || got[0].slug != "b-con-pedido" || got[0].modo != "disenar" {
		t.Fatalf("solo disenar inesperado: %+v", got)
	}

	// Ambos: elige w-auto (alta) antes que b-con-pedido (media).
	got = seleccionarElegibles(b, true, false, map[string]bool{}, map[string]bool{})
	if len(got) != 2 || got[0].slug != "w-auto" || got[1].slug != "b-con-pedido" {
		t.Fatalf("cola + disenar inesperado: %+v", got)
	}
}

func TestRunPilotoColaCLI(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "main")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, manifest.FileName), []byte("schema: hoom/v1\nproject: cola\nprofile: go\npolicy: strict\nbase_branch: main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Cola vacia sale con 0 y JSON valido.
	var out, errBuf bytes.Buffer
	code := Run([]string{"--cola", "--concurrencia", "3", "--json"}, Entorno{Dir: root, Out: &out, Err: &errBuf})
	if code != 0 {
		t.Fatalf("cola vacia debio salir 0, got %d stderr=%s", code, errBuf.String())
	}
	var res ColaResultado
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("JSON invalido: %v\n%s", err, out.String())
	}
	if res.Concurrencia != 3 || len(res.Items) != 0 {
		t.Fatalf("resultado inesperado: %+v", res)
	}

	// Errores de uso: --cola con slug, o --concurrencia sin --cola/--disenar -> exit 2.
	for _, bad := range [][]string{{"--cola", "mi-slug"}, {"--concurrencia", "2", "mi-slug"}, {"--cola", "--max-usd", "-1"}} {
		out.Reset()
		errBuf.Reset()
		if c := Run(bad, Entorno{Dir: root, Out: &out, Err: &errBuf}); c != 2 {
			t.Errorf("args %v esperaban exit 2, got %d (%s)", bad, c, errBuf.String())
		}
	}

	// CorrerCola directo con contexto ya cancelado retorna limpio sin items.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cres, err := CorrerCola(ctx, ColaOpciones{Root: root})
	if err != nil || len(cres.Items) != 0 || !strings.Contains(UsageText, "--cola") {
		t.Fatalf("CorrerCola cancelado inesperado: res=%+v err=%v", cres, err)
	}
}
