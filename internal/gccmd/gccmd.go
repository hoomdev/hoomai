// Package gccmd is `hoom gc` (lo-cerrado-no-cuesta): it lists, and with
// --borrar deletes, the narration of the runs that ended more than --dias
// days ago, and it lists what in .hoom/cache hoom did not write, which it
// never deletes (P1). The run's .meta.json stays: it is hoom costo's cost.
//
// Nothing else is ever touched: .hoom/cache/locks/ (the kernel's lock),
// verify-live.jsonl, .hoom/envelopes, .hoom/worktrees, .hoom/isolated, a run
// without a readable meta, nothing outside .hoom/ and nothing through a
// symlink. The walk goes by descriptors, as the rest of the telemetry.
package gccmd

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/cliargs"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/runcmd"
)

// Uso is the usage line of the verb.
const Uso = "hoom gc [--borrar] [--dias <n>] [dir]"

// UsageText is `hoom gc --help`.
const UsageText = `Uso: ` + Uso + `

  sin --borrar  lista lo que borraria y lo ajeno de .hoom/cache; no borra nada
  --borrar      borra exactamente lo que listaria
  --dias <n>    plazo en dias, entero mayor que 0 (default 30)
  dir           el proyecto (default: el directorio actual)

Se borra solo la narracion .hoom/runs/<id>.jsonl de un run terminado (status
distinto de running) hace mas de --dias dias, cuyo .meta.json se lee; el
.meta.json queda (es el costo de hoom costo). Lo de .hoom/cache que no
escribio hoom se lista como ajeno y nunca se borra. No se toca nunca:
.hoom/cache/locks/, verify-live.jsonl, .hoom/envelopes, .hoom/worktrees,
.hoom/isolated, un run sin meta legible, nada fuera de .hoom/ y nada a traves
de un enlace simbolico.`

// ErrDias is the text of a --dias that is not an integer above 0.
const ErrDias = "--dias tiene que ser un entero mayor que 0"

// DiasPorDefecto is --dias when it is not given (P3).
const DiasPorDefecto = 30

// Options are the parsed arguments of `hoom gc`.
type Options struct {
	Borrar bool
	Dias   int
	Dir    string
}

// ParseArgs follows cliargs: flags before or after the one optional operand
// (the project directory). Anything it does not understand, and a --dias
// that is not an integer above 0, is a *cliargs.UsageError (exit 2);
// -h/--help is cliargs.ErrHelp.
func ParseArgs(args []string) (Options, error) {
	fs := flag.NewFlagSet("gc", flag.ContinueOnError)
	borrar := fs.Bool("borrar", false, "borra lo que listaria")
	dias := fs.String("dias", strconv.Itoa(DiasPorDefecto), "plazo en dias")
	ops, err := cliargs.OperandsRango(fs, args, "gc", UsageText, 0, 1, "dias")
	if err != nil {
		return Options{}, err
	}
	n, err := strconv.Atoi(*dias)
	if err != nil || n <= 0 {
		return Options{}, cliargs.NewUsageError("gc", ErrDias, UsageText)
	}
	opt := Options{Borrar: *borrar, Dias: n, Dir: "."}
	if len(ops) == 1 {
		if ops[0] == "" {
			return Options{}, cliargs.NewUsageError("gc", cliargs.ArgumentoVacio, UsageText)
		}
		opt.Dir = ops[0]
	}
	return opt, nil
}

// Entrada is one line of the listing.
type Entrada struct {
	Ruta   string    // relative to the project, with /
	Tamano int64     // bytes
	Fecha  time.Time // when the run ended, or when the foreign entry changed
	Ajena  bool
	id     string // the run, for a narration
}

// hoomEscribe says whether hoom writes the entry name of .hoom/cache.
func hoomEscribe(name string) bool {
	switch name {
	case "locks", "verify-live.jsonl", "tablero":
		return true
	}
	return strings.HasPrefix(name, "cockpit-") && strings.HasSuffix(name, ".kdl")
}

// vencida says whether meta m is of a run that ended before corte and is not
// running: its narration may go.
func vencida(m runcmd.Meta, corte time.Time) bool {
	return m.Status != runcmd.StatusRunning && !m.EndedAt.IsZero() && m.EndedAt.Before(corte)
}

// maxDiasDuracion is the largest --dias whose span fits in a time.Duration.
const maxDiasDuracion = int(math.MaxInt64 / int64(24*time.Hour))

// corteDe is the instant before which a run must have ended for its
// narration to go: dias days before now. A plazo too long for a
// time.Duration never wraps into the future: it is the zero time, before
// which no run ended, so nothing is old enough.
func corteDe(now time.Time, dias int) time.Time {
	if dias > maxDiasDuracion {
		return time.Time{}
	}
	return now.Add(-time.Duration(dias) * 24 * time.Hour)
}

// Run lists (and with opt.Borrar deletes) at now, writing the listing to out
// and every file it could not delete, or foreign entry it could not measure
// whole, to errw. It returns the exit code: 0, or 1 when something could not
// be deleted; an error when .hoom/runs or .hoom/cache cannot be walked,
// before deleting anything.
func Run(opt Options, now time.Time, out, errw io.Writer) (int, error) {
	corte := corteDe(now, opt.Dias)
	narraciones, err := narracionesVencidas(opt.Dir, corte)
	if err != nil {
		return 1, err
	}
	ajenas, err := ajenasDeCache(opt.Dir, errw)
	if err != nil {
		return 1, err
	}
	exit := 0
	if opt.Borrar {
		var borradas []Entrada
		for _, e := range narraciones {
			ok, err := borrar(opt.Dir, e.id, corte)
			if err != nil {
				fmt.Fprintf(errw, "no se pudo borrar %s: %v\n", e.Ruta, err)
				exit = 1
				continue
			}
			if ok {
				borradas = append(borradas, e)
			}
		}
		narraciones = borradas
	}
	palabra := "borraria"
	if opt.Borrar {
		palabra = "borrado"
	}
	todas := append(append([]Entrada{}, narraciones...), ajenas...)
	sort.Slice(todas, func(i, j int) bool { return todas[i].Ruta < todas[j].Ruta })
	var nB, nA int64
	for _, e := range todas {
		if e.Ajena {
			nA += e.Tamano
			fmt.Fprintf(out, "%-8s  %s  %s  %s\n", "ajeno", e.Ruta, Tamano(e.Tamano), e.Fecha.Local().Format("2006-01-02"))
			continue
		}
		nB += e.Tamano
		fmt.Fprintf(out, "%-8s  %s  %s  (run terminado el %s)\n", palabra, e.Ruta, Tamano(e.Tamano), e.Fecha.Local().Format("2006-01-02"))
	}
	fmt.Fprintf(out, "total: %d para borrar (%s), %d ajenos (%s)\n", len(narraciones), Tamano(nB), len(ajenas), Tamano(nA))
	if len(narraciones) > 0 && !opt.Borrar {
		fmt.Fprintln(out, "  Accion: hoom gc --borrar")
	}
	if len(ajenas) > 0 {
		fmt.Fprintln(out, "  Lo ajeno no lo escribio hoom: borralo tu si ya no sirve")
	}
	return exit, nil
}

// narracionesVencidas are the narrations of .hoom/runs that are regular
// files of runs whose meta reads and says they ended before corte.
func narracionesVencidas(dir string, corte time.Time) ([]Entrada, error) {
	r, err := hoomfs.AbrirRuta(dir, ".hoom", "runs")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer .hoom/runs: %v", err)
	}
	defer r.Close()
	entries, err := hoomfs.ListarEn(r)
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer .hoom/runs: %v", err)
	}
	var out []Entrada
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || id == "" {
			continue
		}
		fi, err := r.Lstat(e.Name())
		if err != nil || !fi.Mode().IsRegular() {
			continue // a symlink, a FIFO, a directory: never followed nor touched
		}
		m, ok := runcmd.ReadMeta(dir, id)
		if !ok || !vencida(m, corte) {
			continue
		}
		out = append(out, Entrada{Ruta: ".hoom/runs/" + e.Name(), Tamano: fi.Size(), Fecha: m.EndedAt, id: id})
	}
	return out, nil
}

// borrar deletes the narration of run id after reading its meta again: a
// run whose meta no longer reads or no longer ended before corte keeps it,
// and so does a narration that is gone or is no longer a regular file
// (false, nil: it is not listed). Down by descriptors.
func borrar(dir, id string, corte time.Time) (bool, error) {
	m, ok := runcmd.ReadMeta(dir, id)
	if !ok || !vencida(m, corte) {
		return false, nil
	}
	r, err := hoomfs.AbrirRuta(dir, ".hoom", "runs")
	if err != nil {
		return false, err
	}
	defer r.Close()
	name := id + ".jsonl"
	fi, err := r.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() {
		return false, nil
	}
	if err := r.Remove(name); err != nil {
		return false, sinRuta(err)
	}
	return true, nil
}

// sinRuta is err without the path the os package puts in front: the line
// already names the file.
func sinRuta(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// ajenasDeCache are the top-level entries of .hoom/cache that hoom does not
// write, with their size (a directory, what its regular files weigh, walked
// without following a symlink) and when they changed. Whatever under a
// foreign directory cannot be opened or listed goes to errw as
// `no se pudo medir <ruta>: <error>`, so a partial size never passes as
// the whole one.
func ajenasDeCache(dir string, errw io.Writer) ([]Entrada, error) {
	r, err := hoomfs.AbrirRuta(dir, ".hoom", "cache")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer .hoom/cache: %v", err)
	}
	defer r.Close()
	entries, err := hoomfs.ListarEn(r)
	if err != nil {
		return nil, fmt.Errorf("no se pudo leer .hoom/cache: %v", err)
	}
	var out []Entrada
	for _, e := range entries {
		if hoomEscribe(e.Name()) {
			continue
		}
		fi, err := r.Lstat(e.Name())
		if err != nil {
			continue
		}
		tam := fi.Size()
		if fi.IsDir() {
			ruta := ".hoom/cache/" + e.Name()
			tam = pesoDe(r, e.Name(), ruta, fi, 0, func(p string, err error) {
				fmt.Fprintf(errw, "no se pudo medir %s: %v\n", p, sinRuta(err))
			})
		}
		out = append(out, Entrada{Ruta: ".hoom/cache/" + e.Name(), Tamano: tam, Fecha: fi.ModTime(), Ajena: true})
	}
	return out, nil
}

// maxHondo caps how deep pesoDe goes into a foreign directory.
const maxHondo = 64

// errMuyHondo is a foreign directory deeper than maxHondo: pesoDe stops there.
var errMuyHondo = errors.New("mas de 64 niveles de directorios")

// pesoDe is what the regular files under the directory name of r weigh,
// opened by descriptors and never through a symlink. ruta is that directory
// relative to the project; every part it cannot open, list or stat goes to
// fallo with its ruta, and does not add to the total.
func pesoDe(r *os.Root, name, ruta string, fi fs.FileInfo, hondo int, fallo func(string, error)) int64 {
	if hondo > maxHondo {
		fallo(ruta, errMuyHondo)
		return 0
	}
	sub, err := hoomfs.AbrirDirEn(r, name, fi)
	if err != nil {
		fallo(ruta, err)
		return 0
	}
	defer sub.Close()
	entries, err := hoomfs.ListarEn(sub)
	if err != nil {
		fallo(ruta, err)
		return 0
	}
	var total int64
	for _, e := range entries {
		hijo := ruta + "/" + e.Name()
		efi, err := sub.Lstat(e.Name())
		if err != nil {
			fallo(hijo, err)
			continue
		}
		switch {
		case efi.Mode().IsRegular():
			total += efi.Size()
		case efi.IsDir():
			total += pesoDe(sub, e.Name(), hijo, efi, hondo+1, fallo)
		}
	}
	return total
}

// Tamano is n bytes in base 1024 with one decimal: 812B, 4.9K, 1.6G.
func Tamano(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	v := float64(n)
	unidades := "KMGTPE"
	for i := 0; i < len(unidades); i++ {
		v /= 1024
		if math.Round(v*10)/10 < 1024 || i == len(unidades)-1 {
			return fmt.Sprintf("%.1f%c", v, unidades[i])
		}
	}
	return fmt.Sprintf("%dB", n)
}
