// Package archivarcmd is `hoom archivar` (spec lo-cerrado-se-archiva): it
// lists, and with --si seals, the closed tasks of a project. Without slugs it
// looks at the cards in Hecho (with hecho_en or historical, as the board
// gives them); the tasks without a card are listed apart and are only sealed
// by naming them. Without --si it writes nothing. It runs in the main tree,
// one sealing at a time per project, and each task is sealed with its proof
// (sellado.Sellar): one that fails leaves nothing, the ones sealed before it
// stay, and the exit is 1. What it seals stays uncommitted, like the mark of
// `hoom task done`.
package archivarcmd

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/cliargs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/sellado"
)

// UsageText is the exact usage block of `hoom archivar`.
const UsageText = `Uso: hoom archivar [<slug>...] [--si] [--json]

  Sella lo cerrado: los registros commiteados de cada tarea (hallazgos
  cerrados con su resolucion y su subida, reviews y veredictos) pasan a su
  archivo de tarea .hoom/archivo/<AAAA>/<slug>.jsonl y sus sueltos se borran,
  solo si la lectura da lo mismo que antes.

  Sin slugs mira las tarjetas en Hecho; las tareas sin tarjeta se listan
  aparte y se sellan nombrandolas. Corre en el arbol principal, un sellado a
  la vez. Lo sellado queda sin commitear: hoom guardar <slug>.

  --si     sella (sin --si es en seco: lista y no escribe nada)
  --json   emite el resultado como JSON en stdout`

// Opciones are the parsed arguments.
type Opciones struct {
	Slugs []string
	Si    bool
	JSON  bool
}

// ParseArgs reads `hoom archivar [<slug>...] [--si] [--json]`.
func ParseArgs(args []string) (Opciones, error) {
	fs := flag.NewFlagSet("archivar", flag.ContinueOnError)
	si := fs.Bool("si", false, "sella")
	js := fs.Bool("json", false, "JSON en stdout")
	ops, err := cliargs.OperandsRango(fs, args, "archivar", UsageText, 0, 1<<16)
	if err != nil {
		return Opciones{}, err
	}
	for _, o := range ops {
		if o == "" {
			return Opciones{}, cliargs.NewUsageError("archivar", cliargs.ArgumentoVacio, UsageText)
		}
	}
	return Opciones{Slugs: ops, Si: *si, JSON: *js}, nil
}

// Linea is one task of the listing.
type Linea struct {
	Slug       string              `json:"slug"`
	Registros  int                 `json:"registros"`
	Archivo    string              `json:"archivo,omitempty"`
	NoSellados []sellado.NoSellado `json:"no_sellados"`
}

// Salida is what `hoom archivar --json` emits.
type Salida struct {
	Si         bool                `json:"si"`
	Tarjetas   []Linea             `json:"tarjetas"`
	SinTarjeta []Linea             `json:"sin_tarjeta"`
	Total      int                 `json:"total"`
	Sellados   []sellado.Resultado `json:"sellados"`
	Error      string              `json:"error,omitempty"`
}

// Run is `hoom archivar` in dir: its exit code (0, or 1 when it refuses or
// a sealing fails) and an error only for what it could not even start.
func Run(dir string, opt Opciones, now time.Time, out, errw io.Writer) (int, error) {
	if slug, ok := enEspacio(dir); ok {
		return fallo(opt, out, errw, fmt.Sprintf("hoom archivar corre en el arbol principal, no dentro de .hoom/worktrees/%s: dos ramas sellando la misma tarea chocarian al integrar", slug))
	}
	m, err := manifest.Load(dir, profiles.Resolve)
	if err != nil {
		return 0, err
	}
	root := m.Dir
	if opt.Si {
		unlock, err := sellado.Bloquear(root)
		if err != nil {
			return fallo(opt, out, errw, err.Error())
		}
		defer unlock()
	}
	u, err := sellado.Leer(root)
	if err != nil {
		return 0, err
	}
	sal := Salida{Si: opt.Si, Tarjetas: []Linea{}, SinTarjeta: []Linea{}, Sellados: []sellado.Resultado{}}

	var alcance []string // the tasks to seal (or that --si would seal), in order
	if len(opt.Slugs) > 0 {
		var motivos []string
		vistos := map[string]bool{}
		for _, s := range opt.Slugs {
			if vistos[s] {
				continue
			}
			vistos[s] = true
			if mot := noSePuede(root, m.BaseBranch, m.FindingsBlockOn(), s, now); mot != "" {
				motivos = append(motivos, mot)
				continue
			}
			alcance = append(alcance, s)
		}
		if len(motivos) > 0 {
			return fallo(opt, out, errw, "no se sella ninguna: "+strings.Join(motivos, "; "))
		}
	} else {
		b, err := boardcmd.Build(root, m.BaseBranch, m.FindingsBlockOn(), now)
		if err != nil {
			return 0, err
		}
		tarjeta := map[string]bool{}
		for _, col := range b.Columns {
			for _, c := range col.Cards {
				tarjeta[c.Slug] = true
				if col.ID != boardcmd.ColHecho || !archivo.EsNombreDeTarea(c.Slug) {
					continue
				}
				// a task with a workspace is alive, also in Hecho: it is
				// not sealed without naming it either (finding 576b14)
				if existe(espacio(root, c.Slug)) {
					fmt.Fprintf(errw, "hoom: %s tiene espacio de trabajo (.hoom/worktrees/%s): no se sella\n", c.Slug, c.Slug)
					continue
				}
				alcance = append(alcance, c.Slug)
			}
		}
		sort.Strings(alcance)
		// the tasks without a card: listed apart, sealed only by name
		for _, s := range u.Tareas() {
			if tarjeta[s] || existe(item.Path(root, s)) || !archivo.EsNombreDeTarea(s) || existe(espacio(root, s)) {
				continue
			}
			t, err := u.Tarea(s)
			if err != nil {
				return 0, err
			}
			if len(t.Sellables) > 0 {
				sal.SinTarjeta = append(sal.SinTarjeta, Linea{Slug: s, Registros: len(t.Sellables), NoSellados: noNil(t.NoSellados)})
			}
		}
	}
	// what each task in scope would seal now
	var conRegistros []string
	for _, s := range alcance {
		t, err := u.Tarea(s)
		if err != nil {
			return 0, err
		}
		for _, n := range t.NoSellados {
			fmt.Fprintf(errw, "hoom: %s de %s no se sella: %s\n", n.Ruta, s, n.Motivo)
		}
		if len(t.Sellables) == 0 {
			continue
		}
		rel, _, err := sellado.ArchivoDe(root, s, now)
		if err != nil {
			rel = ""
			fmt.Fprintf(errw, "hoom: %s: %v\n", s, err)
		}
		sal.Tarjetas = append(sal.Tarjetas, Linea{Slug: s, Registros: len(t.Sellables), Archivo: rel, NoSellados: noNil(t.NoSellados)})
		sal.Total += len(t.Sellables)
		conRegistros = append(conRegistros, s)
	}

	if !opt.Si {
		if opt.JSON {
			return 0, emitir(out, sal)
		}
		if len(sal.Tarjetas) == 0 && len(sal.SinTarjeta) == 0 {
			fmt.Fprintln(out, "nada que sellar")
			return 0, nil
		}
		for _, l := range sal.Tarjetas {
			fmt.Fprintf(out, "%s: %d registros -> %s\n", l.Slug, l.Registros, l.Archivo)
		}
		if len(sal.Tarjetas) == 0 {
			fmt.Fprintln(out, "nada que sellar sin nombrar la tarea")
		} else {
			fmt.Fprintf(out, "total: %d archivos sueltos dejarian de existir (hoom archivar --si)\n", sal.Total)
		}
		for _, l := range sal.SinTarjeta {
			fmt.Fprintf(out, "sin tarjeta: %s (%d registros): se sella nombrandola\n", l.Slug, l.Registros)
		}
		return 0, nil
	}

	if len(conRegistros) == 0 {
		if opt.JSON {
			return 0, emitir(out, sal)
		}
		fmt.Fprintln(out, "nada que sellar")
		return 0, nil
	}
	code := 0
	for _, s := range conRegistros {
		res, err := sellado.Sellar(root, s, now)
		if err != nil {
			sal.Error = fmt.Sprintf("%s no se sello: %v", s, err)
			code = 1
			break
		}
		if res.Registros == 0 {
			continue
		}
		sal.Sellados = append(sal.Sellados, res)
		if !opt.JSON {
			fmt.Fprintf(out, "hoom: sellados %d registros de %s en %s\n", res.Registros, s, res.Archivo)
		}
	}
	if opt.JSON {
		if err := emitir(out, sal); err != nil {
			return 1, err
		}
		if sal.Error != "" {
			fmt.Fprintln(errw, "hoom archivar:", sal.Error)
		}
		return code, nil
	}
	if sal.Error != "" {
		fmt.Fprintln(errw, "hoom archivar:", sal.Error)
		return code, nil
	}
	if len(sal.Sellados) == 0 {
		fmt.Fprintln(out, "nada que sellar")
		return 0, nil
	}
	fmt.Fprintln(out, "lo sellado queda sin commitear: hoom guardar <slug> lo guarda con la tarjeta")
	return code, nil
}

// noSePuede is why the named task slug cannot be sealed, "" when it can: a
// slug that does not serve as the name of a task file, a card that is not
// in Hecho, or a task with a workspace.
func noSePuede(root, base, blockOn, slug string, now time.Time) string {
	if !archivo.EsNombreDeTarea(slug) {
		return fmt.Sprintf("%q no sirve de nombre de archivo de tarea", slug)
	}
	if existe(espacio(root, slug)) {
		return fmt.Sprintf("%s tiene espacio de trabajo (.hoom/worktrees/%s): sigue viva", slug, slug)
	}
	if !existe(item.Path(root, slug)) {
		return ""
	}
	c, err := boardcmd.CardFor(root, base, blockOn, slug, now)
	if err != nil {
		return fmt.Sprintf("%s: no pude leer su tarjeta: %v", slug, err)
	}
	if c.Column != boardcmd.ColHecho {
		return fmt.Sprintf("la tarjeta %s no esta en Hecho (esta en %s)", slug, c.ColumnName)
	}
	return ""
}

func espacio(root, slug string) string { return filepath.Join(root, ".hoom", "worktrees", slug) }

func existe(p string) bool {
	_, err := os.Lstat(p)
	return !errors.Is(err, fs.ErrNotExist)
}

// enEspacio says whether dir is inside a card's workspace,
// <proyecto>/.hoom/worktrees/<slug>/ at any depth, and whose.
func enEspacio(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	caminos := []string{filepath.Clean(abs)}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		caminos = append(caminos, real)
	}
	sep := string(filepath.Separator)
	marca := sep + ".hoom" + sep + "worktrees" + sep
	for _, c := range caminos {
		if i := strings.Index(c+sep, marca); i >= 0 {
			resto := (c + sep)[i+len(marca):]
			if j := strings.Index(resto, sep); j > 0 {
				return resto[:j], true
			}
		}
	}
	return "", false
}

// fallo is a refusal: its reason on stderr (and in the JSON) and exit 1.
func fallo(opt Opciones, out, errw io.Writer, motivo string) (int, error) {
	if opt.JSON {
		_ = emitir(out, Salida{Si: opt.Si, Tarjetas: []Linea{}, SinTarjeta: []Linea{}, Sellados: []sellado.Resultado{}, Error: motivo})
	}
	fmt.Fprintln(errw, "hoom archivar:", motivo)
	return 1, nil
}

func emitir(w io.Writer, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(raw))
	return err
}

func noNil(xs []sellado.NoSellado) []sellado.NoSellado {
	if xs == nil {
		return []sellado.NoSellado{}
	}
	return xs
}
