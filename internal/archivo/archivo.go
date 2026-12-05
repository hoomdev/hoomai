// Package archivo reads the task files of a project (spec
// lo-archivado-se-lee): .hoom/archivo/<AAAA>/<nombre>.jsonl, one line per
// record, each line a JSON object with exactly the keys ruta, sha256 and
// texto. A record is the loose file of its ruta byte for byte — a .json
// directly inside .hoom/findings/, .hoom/verdicts/, .hoom/reviews/ or
// .hoom/approvals/ — and every reader of those four directories sees the
// union of the loose files and the records of every task file, as if each
// record were the loose file of its ruta (Recorrer).
//
// Sealing a task (lo-cerrado-se-archiva) writes them, with EscribirLinea. A damaged record (a
// valid ruta whose sha256 is not the one of its texto, a texto over the cap
// of its kind, or two archived copies that differ with no loose one) reads
// as an unreadable file at its ruta, and its error names <archivo>:<linea>.
// A line that cannot be put on a valid ruta is no record: it comes back in
// Lectura.Ilegibles, and findings_open fails closed on it, since it could be
// a finding.
package archivo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/hoomdev/hoomai/internal/hoomfs"
)

// Dir is the directory of the task files, under .hoom/.
const Dir = "archivo"

// Carpetas are the directories under .hoom/ whose records a task file holds.
var Carpetas = []string{"findings", "verdicts", "reviews", "approvals"}

// MaxArchivo caps one task file, on disk or in HEAD: it is read whole, and
// one past the cap is unreadable (Lectura.Ilegibles), never cut.
const MaxArchivo = 1 << 30

var (
	anioRe   = regexp.MustCompile(`^[0-9]{4}$`)
	nombreRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*\.jsonl$`)
)

// EsArchivoDeTarea says whether anio/nombre is the shape of a task file
// under .hoom/archivo/: four digits, and a name that starts with a lowercase
// letter or a digit, goes on with lowercase letters, digits, '.', '_' or
// '-', and ends in .jsonl.
func EsArchivoDeTarea(anio, nombre string) bool {
	return anioRe.MatchString(anio) && nombreRe.MatchString(nombre)
}

// Entrada is one record of a directory as Recorrer gives it: the loose file
// or the archived record that counts for its name, with either its content
// or why it cannot be read. Origen is "" when the loose file counts, and
// "<archivo>:<linea>" when the record only exists archived. Contenido is
// only valid during the call that receives it.
type Entrada struct {
	Nombre    string
	Contenido []byte
	Err       error
	Origen    string
}

// Lectura is what a reading saw besides its records: Avisos are the
// archived copies that differ from the loose file that counts
// (`copia distinta de <ruta> en <archivo>:<linea>`), and Ilegibles the lines
// that are no record and the task files that could not be read
// (`archivo ilegible <archivo>:<linea>`, `archivo ilegible <archivo>: <motivo>`):
// they could hold a finding, so findings_open fails closed on them.
type Lectura struct {
	Avisos    []string
	Ilegibles []string
}

// registro is one archived line with a valid ruta.
type registro struct {
	ref   string // <archivo>:<linea>
	texto []byte
	err   error // sha256 that is not the one of texto
}

// Archivados is one reading of every task file of a project: the records of
// each directory by name, and the lines and files that are no record.
type Archivados struct {
	porCarpeta map[string]map[string][]registro
	porArchivo map[string][]Ubicado
	Ilegibles  []string
}

// Ubicado is a record of a task file: its line (<archivo>:<linea>) and the
// ruta it would have loose.
type Ubicado struct{ Ref, Ruta string }

// Leer reads every task file of root once per process, reusing the cached
// parse of files that did not change since the previous reading (or reparsing
// everything when HOOM_ARCHIVO_SIN_CACHE=1). A project without .hoom/archivo/
// has none and no error; what is there and cannot be read, or is not what a
// task file is (a symlink, a FIFO, a year that is not a directory), is in
// Ilegibles. It never fails: what it cannot read it says.
func Leer(root string) *Archivados {
	clave := claveRaiz(root)
	sinCache := os.Getenv("HOOM_ARCHIVO_SIN_CACHE") == "1"

	var prev *cacheRaiz
	if !sinCache {
		cache.mu.Lock()
		prev = cache.raices[clave]
		cache.mu.Unlock()
	}

	st := &estadoLectura{
		sinCache:     sinCache,
		prev:         prev,
		archivos:     map[string]*archivoParseado{},
		reutilizable: !sinCache && prev != nil,
	}

	r, err := hoomfs.AbrirRuta(root, ".hoom", Dir)
	base := ".hoom/" + Dir
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !sinCache {
			cache.mu.Lock()
			delete(cache.raices, clave)
			cache.mu.Unlock()
		}
		return &Archivados{porCarpeta: map[string]map[string][]registro{}, porArchivo: map[string][]Ubicado{}}
	case err != nil:
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", base, err))
		st.reutilizable = false
	default:
		defer r.Close()
		anios, lerr := hoomfs.ListarEn(r)
		if lerr != nil {
			st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", base, lerr))
			st.reutilizable = false
		} else {
			sort.Slice(anios, func(i, j int) bool { return anios[i].Name() < anios[j].Name() })
			for _, e := range anios {
				if !anioRe.MatchString(e.Name()) {
					continue
				}
				leerAnio(st, r, e.Name(), base+"/"+e.Name())
			}
		}
	}

	var idx *indiceRaiz
	if puedeReutilizar(st) {
		idx = prev.indice
	} else {
		idx = construirIndice(st.orden, st.archivos, st.ilegibles)
	}

	cache.mu.Lock()
	if st.parseados > 0 {
		cache.parseados[clave] += st.parseados
	}
	if !sinCache {
		if len(st.archivos) == 0 && len(st.ilegibles) == 0 {
			delete(cache.raices, clave)
		} else {
			cache.raices[clave] = &cacheRaiz{
				archivos: st.archivos,
				orden:    st.orden,
				indice:   idx,
			}
		}
	}
	cache.mu.Unlock()

	return archivadosDesdeIndice(idx)
}

// leerAnio reads the task files of the year directory anio of r.
func leerAnio(st *estadoLectura, r *os.Root, anio, rel string) {
	fi, err := r.Lstat(anio)
	if err != nil {
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", rel, err))
		st.reutilizable = false
		return
	}
	if !fi.IsDir() {
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: no es un directorio (%s)", rel, fi.Mode().Type()))
		st.reutilizable = false
		return
	}
	sub, err := hoomfs.AbrirDirEn(r, anio, fi)
	if err != nil {
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", rel, err))
		st.reutilizable = false
		return
	}
	defer sub.Close()
	es, err := hoomfs.ListarEn(sub)
	if err != nil {
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", rel, err))
		st.reutilizable = false
		return
	}
	sort.Slice(es, func(i, j int) bool { return es[i].Name() < es[j].Name() })
	for _, e := range es {
		if e.IsDir() || !nombreRe.MatchString(e.Name()) {
			continue
		}
		frel := rel + "/" + e.Name()
		st.leerArchivo(sub, e.Name(), frel)
	}
}

// Linea is one line of a task file that is a record of a valid ruta: its
// number (from 1), its ruta, its texto and whether its sha256 is the one of
// its texto.
type Linea struct {
	Num   int
	Ruta  string
	Texto []byte
	Sano  bool
}

// LeerLineas parses the bytes of a task file, the one place that knows its
// line: the records of a valid ruta, in order, and the numbers of the lines
// that are no record. An empty line at the end does not count.
func LeerLineas(raw []byte) (regs []Linea, ilegibles []int) {
	lineas := bytes.Split(raw, []byte("\n"))
	if len(lineas) > 0 && len(lineas[len(lineas)-1]) == 0 {
		lineas = lineas[:len(lineas)-1] // what comes after the last "\n"
	}
	if len(lineas) > 0 && len(lineas[len(lineas)-1]) == 0 {
		lineas = lineas[:len(lineas)-1] // an empty line at the end
	}
	for i, l := range lineas {
		carpeta, nombre, texto, sum, ok := parsearLinea(l)
		if !ok {
			ilegibles = append(ilegibles, i+1)
			continue
		}
		s := sha256.Sum256(texto)
		regs = append(regs, Linea{Num: i + 1, Ruta: ".hoom/" + carpeta + "/" + nombre, Texto: texto,
			Sano: hex.EncodeToString(s[:]) == sum})
	}
	return regs, ilegibles
}

// lineaJSON is a line as hoom writes it: exactly ruta, sha256 and texto.
type lineaJSON struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// EscribirLinea is the line of a task file that holds the record ruta with
// the bytes texto, "\n" included: the one place that writes it. A ruta that
// is not valid, or a texto that is not UTF-8 (a JSON text would not give it
// back byte for byte), is an error.
func EscribirLinea(ruta string, texto []byte) ([]byte, error) {
	if _, _, ok := RutaValida(ruta); !ok {
		return nil, fmt.Errorf("%s no es la ruta de un registro", ruta)
	}
	if !utf8.Valid(texto) {
		return nil, fmt.Errorf("%s no es texto UTF-8", ruta)
	}
	s := sha256.Sum256(texto)
	raw, err := json.Marshal(lineaJSON{Ruta: ruta, SHA256: hex.EncodeToString(s[:]), Texto: string(texto)})
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// EsNombreDeTarea says whether slug can be the <nombre> of a task file
// (<slug>.jsonl).
func EsNombreDeTarea(slug string) bool { return nombreRe.MatchString(slug + ".jsonl") }

// EnDir is the path p, as Mostrar shows it in the evidence tree dir, as the
// project root sees it: dir before the path, and for a record shown
// `<archivo>:<linea> (<ruta>)` before both. The one place that builds it.
func EnDir(dir, p string) string {
	if m := formaRe.FindStringSubmatch(p); m != nil {
		return path.Join(dir, m[1]) + " (" + path.Join(dir, m[2]) + ")"
	}
	return path.Join(dir, p)
}

// DeArchivo are the records of the task file rel (relative to the project
// root, with '/'), in line order; none when rel is no task file read.
func (a *Archivados) DeArchivo(rel string) []Ubicado {
	return append([]Ubicado(nil), a.porArchivo[rel]...)
}

// EsDeArchivo says whether rel (relative to the project root, with '/') is
// under .hoom/archivo/.
func EsDeArchivo(rel string) bool { return strings.HasPrefix(rel, ".hoom/"+Dir+"/") }

// formaRe is how hoom shows a record that only exists archived.
var formaRe = regexp.MustCompile(`^(.*\.jsonl:[0-9]+) \((.*)\)$`)

// RutaMostrada is the ruta of a path as Mostrar shows it: <ruta> for
// `<archivo>:<linea> (<ruta>)`, p itself for anything else. Listings that
// mix both sort by it, so a record sorts where its loose file would.
func RutaMostrada(p string) string {
	if m := formaRe.FindStringSubmatch(p); m != nil {
		return m[2]
	}
	return p
}

// Fisicas are the files that paths, as Mostrar shows them, live in, without
// repeats and in their first order: the task file of
// `<archivo>:<linea> (<ruta>)`, p itself for anything else. What git can
// add or commit is a file, never the reference shown.
func Fisicas(paths []string) []string {
	out := make([]string, 0, len(paths))
	visto := map[string]bool{}
	for _, p := range paths {
		if m := formaRe.FindStringSubmatch(p); m != nil {
			p = m[1][:strings.LastIndex(m[1], ":")]
		}
		if !visto[p] {
			visto[p] = true
			out = append(out, p)
		}
	}
	return out
}

// parsearLinea reads one line: a JSON object with exactly the keys ruta,
// sha256 and texto, the three of them strings, and a ruta that is a .json
// directly inside one of the four Carpetas.
func parsearLinea(l []byte) (carpeta, nombre string, texto []byte, sum string, ok bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(l, &m) != nil || len(m) != 3 {
		return "", "", nil, "", false
	}
	var ruta, txt string
	for k, dst := range map[string]*string{"ruta": &ruta, "sha256": &sum, "texto": &txt} {
		raw, ok := m[k]
		if !ok || len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, dst) != nil {
			return "", "", nil, "", false
		}
	}
	carpeta, nombre, ok = RutaValida(ruta)
	if !ok {
		return "", "", nil, "", false
	}
	return carpeta, nombre, []byte(txt), sum, true
}

// RutaValida splits ruta into its directory (one of Carpetas) and its file
// name, when ruta is a .json directly inside one of them:
// .hoom/<carpeta>/<nombre>.json, with no subdirectory, no '..' and no '\'.
func RutaValida(ruta string) (carpeta, nombre string, ok bool) {
	resto, ok := strings.CutPrefix(ruta, ".hoom/")
	if !ok {
		return "", "", false
	}
	carpeta, nombre, ok = strings.Cut(resto, "/")
	if !ok || !esCarpeta(carpeta) || nombre == "" || strings.ContainsAny(nombre, "/\\\x00") ||
		!strings.HasSuffix(nombre, ".json") || nombre == ".json" {
		return "", "", false
	}
	return carpeta, nombre, true
}

func esCarpeta(c string) bool {
	for _, x := range Carpetas {
		if x == c {
			return true
		}
	}
	return false
}

// Nombres are the names of the records of carpeta that some task file holds,
// sorted.
func (a *Archivados) Nombres(carpeta string) []string {
	out := make([]string, 0, len(a.porCarpeta[carpeta]))
	for n := range a.porCarpeta[carpeta] {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Rutas are the rutas (.hoom/<carpeta>/<nombre>) of every record some task
// file holds, damaged ones included.
func (a *Archivados) Rutas() []string {
	var out []string
	for _, c := range Carpetas {
		for _, n := range a.Nombres(c) {
			out = append(out, ".hoom/"+c+"/"+n)
		}
	}
	return out
}

// Tiene says whether some task file holds a record of carpeta named nombre.
func (a *Archivados) Tiene(carpeta, nombre string) bool {
	return len(a.porCarpeta[carpeta][nombre]) > 0
}

// Resolver is the Entrada that counts for nombre of carpeta, with suelto the
// loose file of that name (nil when there is none) and max the cap of its
// kind, and the warnings it leaves:
//
//   - with a loose file, the loose file counts, and every archived copy with
//     other bytes warns `copia distinta de <ruta> en <archivo>:<linea>`;
//   - without one, the archived record counts (Origen its <archivo>:<linea>):
//     the same texto in several lines counts once, and a damaged line (its
//     sha256, a texto over max) or two lines with different texto make it
//     an unreadable record whose error names the line.
func (a *Archivados) Resolver(carpeta, nombre string, suelto *hoomfs.Entrada, max int64) (Entrada, []string) {
	regs := a.porCarpeta[carpeta][nombre]
	if suelto != nil {
		var avisos []string
		for _, r := range regs {
			if suelto.Err != nil || r.err != nil || !bytes.Equal(r.texto, suelto.Contenido) {
				avisos = append(avisos, fmt.Sprintf("copia distinta de .hoom/%s/%s en %s", carpeta, nombre, r.ref))
			}
		}
		return Entrada{Nombre: nombre, Contenido: suelto.Contenido, Err: suelto.Err}, avisos
	}
	if len(regs) == 0 {
		return Entrada{Nombre: nombre, Err: fs.ErrNotExist}, nil
	}
	e := Entrada{Nombre: nombre, Origen: regs[0].ref}
	for _, r := range regs {
		if r.err != nil {
			e.Origen, e.Err = r.ref, r.err
			return e, nil
		}
		if int64(len(r.texto)) > max {
			e.Origen, e.Err = r.ref, fmt.Errorf("%s: su texto pasa de %d bytes", r.ref, max)
			return e, nil
		}
	}
	for _, r := range regs[1:] {
		if !bytes.Equal(r.texto, regs[0].texto) {
			e.Err = fmt.Errorf("%s y %s: dos copias distintas de .hoom/%s/%s, no se sabe cual vale", regs[0].ref, r.ref, carpeta, nombre)
			return e, nil
		}
	}
	e.Contenido = append([]byte(nil), regs[0].texto...)
	return e, nil
}

// Recorrer walks the directory .hoom/<carpeta> of root the way
// hoomfs.RecorrerDirectorio does (by descriptors, in name order, as regular
// files of at most max bytes, every name that passes quiere) and, joined to
// it, the records of every task file of that directory (Resolver): one
// Entrada per name, in name order, handed to cada one at a time. The error
// is the loose directory's, as RecorrerDirectorio's.
func Recorrer(root, carpeta string, quiere func(nombre string) bool, max int64, cada func(Entrada)) (Lectura, error) {
	return Leer(root).Recorrer(root, carpeta, quiere, max, cada)
}

// Recorrer is the package Recorrer over a reading already made.
func (a *Archivados) Recorrer(root, carpeta string, quiere func(nombre string) bool, max int64, cada func(Entrada)) (Lectura, error) {
	lec := Lectura{Ilegibles: append([]string{}, a.Ilegibles...)}
	archivados := []string{}
	for _, n := range a.Nombres(carpeta) {
		if quiere(n) {
			archivados = append(archivados, n)
		}
	}
	i := 0
	soloArchivado := func() {
		e, av := a.Resolver(carpeta, archivados[i], nil, max)
		lec.Avisos = append(lec.Avisos, av...)
		cada(e)
	}
	err := hoomfs.RecorrerDirectorio(root, []string{".hoom", carpeta}, quiere, max, func(s hoomfs.Entrada) {
		// the archived names before this one, that no loose file has
		for ; i < len(archivados) && archivados[i] < s.Nombre; i++ {
			soloArchivado()
		}
		if i < len(archivados) && archivados[i] == s.Nombre {
			i++
		}
		e, av := a.Resolver(carpeta, s.Nombre, &s, max)
		lec.Avisos = append(lec.Avisos, av...)
		cada(e)
	})
	if err != nil {
		return lec, err
	}
	for ; i < len(archivados); i++ {
		soloArchivado()
	}
	return lec, nil
}

// SoloArchivados are the records of carpeta that only exist archived (no
// entry of that name in root's .hoom/<carpeta>), each as Resolver gives it,
// in name order: for a reader that walks the loose files its own way and
// adds the archived ones after.
func SoloArchivados(root, carpeta string, max int64) []Entrada {
	a := Leer(root)
	var out []Entrada
	for _, n := range a.Nombres(carpeta) {
		if _, err := os.Lstat(filepath.Join(root, ".hoom", carpeta, n)); err == nil {
			continue
		}
		e, _ := a.Resolver(carpeta, n, nil, max)
		out = append(out, e)
	}
	return out
}

// Buscar is the record rel (.hoom/<carpeta>/<nombre>.json) of root that
// counts when its loose file does not exist: the archived one, with
// existe false when no task file has it either. A loose file that exists is
// the caller's to read, as before.
func Buscar(root, rel string, max int64) (e Entrada, existe bool) {
	carpeta, nombre, ok := RutaValida(rel)
	if !ok {
		return Entrada{}, false
	}
	a := Leer(root)
	if !a.Tiene(carpeta, nombre) {
		return Entrada{}, false
	}
	e, _ = a.Resolver(carpeta, nombre, nil, max)
	return e, true
}

// Mostrar is how hoom shows the path rel of a record of root: rel when its
// loose file exists or no task file has it, and `<archivo>:<linea> (<rel>)`
// when the record only exists archived.
func (a *Archivados) Mostrar(root, rel string) string {
	carpeta, nombre, ok := RutaValida(filepath.ToSlash(rel))
	if !ok || !a.Tiene(carpeta, nombre) {
		return rel
	}
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
		return rel
	}
	return a.porCarpeta[carpeta][nombre][0].ref + " (" + rel + ")"
}
