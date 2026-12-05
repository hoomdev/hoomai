// Package sellado seals tasks (spec lo-cerrado-se-archiva): the committed
// loose records of a task go to its task file,
// .hoom/archivo/<AAAA>/<slug>.jsonl, one line each (archivo.EscribirLinea),
// and their loose files go away. A task's records are its closed findings
// (with their resolution and their raise), its reviews and its verdicts (the
// ones of its spec .hoom/specs/<slug>.md and, without a spec, the ones of
// the branch hoom/<slug>). Approvals, open findings, records of no task and
// unreadable ones stay loose.
//
// Only a record committed in HEAD and unchanged in the tree is sealed, with
// the bytes of HEAD; one that is not is named (NoSellado). A sealing writes,
// deletes and then reads the union of the four directories again: the same
// records with the same bytes, the same warnings and unreadable lines and
// the same fingerprint of the change, or everything goes back (the task file
// as it was, the loose files from HEAD) and it is an error that names the
// first difference.
package sellado

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/archivo"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/hoomfs"
)

// maxRegistro caps one record read: the cap of the findings, the largest.
const maxRegistro = 256 << 20

// sellables are the directories whose records are sealed: never the
// approvals (each one archived alone costs the fingerprint a git).
var sellables = []string{"findings", "reviews", "verdicts"}

// ErrEnCurso is the refusal of a second sealing of the same project.
var ErrEnCurso = errors.New("otro sellado de este proyecto esta en curso: espera a que termine")

// Bloquear takes the sealing of root: one at a time per project. A second
// one gets ErrEnCurso at once, never waits.
func Bloquear(root string) (func(), error) {
	unlock, err := hoomfs.Lock(hoomfs.LockPath(root, "archivar"), 0)
	if errors.Is(err, hoomfs.ErrLocked) {
		return nil, ErrEnCurso
	}
	return unlock, err
}

// Registro is a loose record of a task that can be sealed: committed in
// HEAD, unchanged in the tree, and Texto its bytes.
type Registro struct {
	Ruta  string
	Texto []byte
}

// NoSellado is a loose record of a task that is not sealed, and why.
type NoSellado struct {
	Ruta   string `json:"ruta"`
	Motivo string `json:"motivo"`
}

// Tarea is what sealing would take of one task now.
type Tarea struct {
	Slug       string
	Sellables  []Registro
	NoSellados []NoSellado
}

// entrada is one record of the union.
type entrada struct {
	texto  []byte
	err    error
	suelto bool
}

// Union is one reading of the records of a project with the task of each.
type Union struct {
	root     string
	entradas map[string]entrada // ruta -> the record that counts
	tareaDe  map[string]string  // ruta -> its task, the ones that have one
	grupos   map[string][][]string
}

// Leer reads the union of findings, reviews and verdicts of root and says
// whose task each record is.
func Leer(root string) (*Union, error) {
	u := &Union{root: root, entradas: map[string]entrada{}, tareaDe: map[string]string{}, grupos: map[string][][]string{}}
	a := archivo.Leer(root)
	for _, c := range sellables {
		_, err := a.Recorrer(root, c, esJSON, maxRegistro, func(e archivo.Entrada) {
			u.entradas[".hoom/"+c+"/"+e.Nombre] = entrada{texto: append([]byte(nil), e.Contenido...), err: e.Err, suelto: e.Origen == ""}
		})
		if err != nil {
			return nil, fmt.Errorf("no se pudo leer .hoom/%s: %v", c, err)
		}
	}
	u.atribuir()
	return u, nil
}

func esJSON(n string) bool { return strings.HasSuffix(n, ".json") }

// atribuir gives each readable record its task, and groups what is sealed
// together: a closed finding with its resolution and its raise, every other
// record alone.
func (u *Union) atribuir() {
	tareaHallazgo := map[string]string{}
	cerrado := map[string]bool{}
	rutas := make([]string, 0, len(u.entradas))
	for r := range u.entradas {
		rutas = append(rutas, r)
	}
	sort.Strings(rutas)
	for _, r := range rutas {
		e := u.entradas[r]
		if e.err != nil {
			continue // unreadable: it cannot be attributed
		}
		carpeta, nombre, _ := archivo.RutaValida(r)
		switch carpeta {
		case "findings":
			if id, ok := strings.CutSuffix(nombre, ".res.json"); ok {
				if fid, ok := finding.ResolucionValida(e.texto); ok && fid == id {
					cerrado[id] = true
				}
				continue
			}
			if strings.HasSuffix(nombre, ".raise.json") {
				continue
			}
			var f finding.Finding
			if json.Unmarshal(e.texto, &f) == nil && f.ID+".json" == nombre && f.Task != "" {
				tareaHallazgo[f.ID] = f.Task
			}
		case "reviews":
			var rv struct {
				Task string `json:"task"`
			}
			if json.Unmarshal(e.texto, &rv) == nil && rv.Task != "" {
				u.tareaDe[r] = rv.Task
				u.grupos[rv.Task] = append(u.grupos[rv.Task], []string{r})
			}
		case "verdicts":
			if t := tareaDelVeredicto(u.root, e.texto); t != "" {
				u.tareaDe[r] = t
				u.grupos[t] = append(u.grupos[t], []string{r})
			}
		}
	}
	ids := make([]string, 0, len(tareaHallazgo))
	for id := range tareaHallazgo {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := tareaHallazgo[id]
		grupo := []string{}
		for _, r := range []string{".hoom/findings/" + id + ".json", ".hoom/findings/" + id + ".res.json", ".hoom/findings/" + id + ".raise.json"} {
			if e, ok := u.entradas[r]; ok && e.err == nil {
				u.tareaDe[r] = t
				grupo = append(grupo, r)
			}
		}
		if cerrado[id] {
			u.grupos[t] = append(u.grupos[t], grupo)
		}
	}
}

// tareaDelVeredicto is the task of a verdict: the one of its spec
// .hoom/specs/<slug>.md, or without a spec the one of its branch
// hoom/<slug>; "" for any other.
func tareaDelVeredicto(root string, raw []byte) string {
	var v struct {
		Spec string `json:"spec"`
		Git  struct {
			Branch string `json:"branch"`
		} `json:"git"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return ""
	}
	spec := strings.TrimSpace(v.Spec)
	if spec == "" {
		t, _ := strings.CutPrefix(v.Git.Branch, "hoom/")
		if t == v.Git.Branch {
			return ""
		}
		return t
	}
	spec = path.Clean(filepath.ToSlash(spec))
	if filepath.IsAbs(filepath.FromSlash(spec)) || path.IsAbs(spec) {
		// an absolute spec is the one of the tree where verify ran: a
		// worktree that is gone, another clone. Its task is the one of its
		// last three parts, .hoom/specs/<slug>.md (finding 455d38).
		dir := path.Dir(spec)
		if path.Base(dir) != "specs" || path.Base(path.Dir(dir)) != ".hoom" {
			return ""
		}
		spec = ".hoom/specs/" + path.Base(spec)
	}
	t, ok := strings.CutPrefix(spec, ".hoom/specs/")
	if !ok || strings.Contains(t, "/") {
		return ""
	}
	t, ok = strings.CutSuffix(t, ".md")
	if !ok {
		return ""
	}
	return t
}

// TareaDe is the task of the record ruta (a finding, its resolution and its
// raise: the finding's; a review: its task; a verdict: its spec's or its
// branch's), "" when it has none or cannot be read.
func (u *Union) TareaDe(ruta string) string { return u.tareaDe[ruta] }

// TareaDeRegistro is the task of the record ruta with the bytes texto, read
// from those bytes and not from the copy that wins in the union (finding
// 4f3f50): a finding's or a review's task, a verdict's spec or branch. A
// resolution or a raise names no task: theirs is the one of their finding in
// the union. "" when it has none or the bytes cannot be read.
func (u *Union) TareaDeRegistro(ruta string, texto []byte) string {
	carpeta, nombre, _ := archivo.RutaValida(ruta)
	switch carpeta {
	case "findings":
		for _, suf := range []string{".res.json", ".raise.json"} {
			if id, ok := strings.CutSuffix(nombre, suf); ok {
				return u.tareaDe[".hoom/findings/"+id+".json"]
			}
		}
		var f finding.Finding
		if json.Unmarshal(texto, &f) == nil && f.ID+".json" == nombre {
			return f.Task
		}
	case "reviews":
		var rv struct {
			Task string `json:"task"`
		}
		if json.Unmarshal(texto, &rv) == nil {
			return rv.Task
		}
	case "verdicts":
		return tareaDelVeredicto(u.root, texto)
	}
	return ""
}

// Tareas are the tasks with a loose record to seal or to name, by name.
func (u *Union) Tareas() []string {
	out := []string{}
	for t, gs := range u.grupos {
		for _, g := range gs {
			if u.algunoSuelto(g) {
				out = append(out, t)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

func (u *Union) algunoSuelto(g []string) bool {
	for _, r := range g {
		if u.entradas[r].suelto {
			return true
		}
	}
	return false
}

// Tarea is what sealing slug would take now: its loose records committed
// in HEAD and unchanged in the tree (a closed finding goes with its
// resolution and its raise, all or none), and the ones that are not, named.
func (u *Union) Tarea(slug string) (Tarea, error) {
	t := Tarea{Slug: slug}
	var sueltos []string
	for _, g := range u.grupos[slug] {
		for _, r := range g {
			if u.entradas[r].suelto {
				sueltos = append(sueltos, r)
			}
		}
	}
	if len(sueltos) == 0 {
		return t, nil
	}
	head, sucios, err := enHead(u.root, sueltos)
	if err != nil {
		return t, err
	}
	for _, g := range u.grupos[slug] {
		var regs []Registro
		var no []NoSellado
		for _, r := range g {
			e := u.entradas[r]
			if !e.suelto {
				continue
			}
			h, enH := head[r]
			switch {
			case !enH:
				no = append(no, NoSellado{Ruta: r, Motivo: "sin commitear"})
			case sucios[r] || !bytes.Equal(h, e.texto):
				no = append(no, NoSellado{Ruta: r, Motivo: "cambiado en el arbol"})
			default:
				regs = append(regs, Registro{Ruta: r, Texto: h})
			}
		}
		if len(no) > 0 {
			// a closed finding is sealed whole or not at all
			for _, rg := range regs {
				no = append(no, NoSellado{Ruta: rg.Ruta, Motivo: "va con " + no[0].Ruta + ", que no se sella"})
			}
			t.NoSellados = append(t.NoSellados, no...)
			continue
		}
		t.Sellables = append(t.Sellables, regs...)
	}
	sort.Slice(t.Sellables, func(i, j int) bool { return t.Sellables[i].Ruta < t.Sellables[j].Ruta })
	sort.Slice(t.NoSellados, func(i, j int) bool { return t.NoSellados[i].Ruta < t.NoSellados[j].Ruta })
	return t, nil
}

// enHead are the bytes in HEAD of each ruta (only the ones HEAD has) and the
// rutas git status sees changed (in the index or in the tree).
func enHead(root string, rutas []string) (map[string][]byte, map[string]bool, error) {
	prefijo, err := git(root, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, nil, err
	}
	prefijo = strings.TrimSpace(prefijo)
	st, err := git(root, "-c", "core.quotePath=false", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames",
		"--", ".hoom/findings", ".hoom/reviews", ".hoom/verdicts")
	if err != nil {
		return nil, nil, err
	}
	sucios := map[string]bool{}
	for _, l := range strings.Split(st, "\x00") {
		if len(l) > 3 {
			sucios[strings.TrimPrefix(l[3:], prefijo)] = true
		}
	}
	head, err := enHeadCon(root, prefijo, rutas)
	if err != nil {
		return nil, nil, err
	}
	return head, sucios, nil
}

// BytesEnHead are the bytes in HEAD of each ruta of root, only the ones HEAD
// has.
func BytesEnHead(root string, rutas []string) (map[string][]byte, error) {
	prefijo, err := git(root, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	return enHeadCon(root, strings.TrimSpace(prefijo), rutas)
}

func enHeadCon(root, prefijo string, rutas []string) (map[string][]byte, error) {
	var pedir []string
	for _, r := range rutas {
		if !strings.ContainsAny(r, "\n\r") {
			pedir = append(pedir, "HEAD:"+prefijo+r)
		}
	}
	blobs, err := catFile(root, pedir, maxRegistro)
	if err != nil {
		return nil, err
	}
	head := map[string][]byte{}
	for _, r := range rutas {
		if b, ok := blobs["HEAD:"+prefijo+r]; ok {
			head[r] = b
		}
	}
	return head, nil
}

// LineasEnHead are the healthy lines of every task file of the tree of HEAD,
// whatever its name and its year: what HEAD holds archived.
func LineasEnHead(root string) ([]archivo.Linea, error) {
	ls, err := git(root, "ls-tree", "-r", "-z", "HEAD", "--", ".hoom/"+archivo.Dir)
	if err != nil {
		return nil, err
	}
	var oids []string
	for _, e := range strings.Split(ls, "\x00") {
		meta, p, ok := strings.Cut(e, "\t")
		campos := strings.Fields(meta)
		// only a regular file, as archivo.Leer reads it: a symbolic link
		// (120000) holds its target, not a task file (finding 7437e8)
		if !ok || len(campos) != 3 || campos[1] != "blob" || (campos[0] != "100644" && campos[0] != "100755") {
			continue
		}
		partes := strings.Split(strings.TrimPrefix(p, ".hoom/"+archivo.Dir+"/"), "/")
		if len(partes) == 2 && archivo.EsArchivoDeTarea(partes[0], partes[1]) {
			oids = append(oids, campos[2])
		}
	}
	blobs, err := catFile(root, oids, archivo.MaxArchivo) // findings 848003 and 6ba62c
	if err != nil {
		return nil, err
	}
	var out []archivo.Linea
	for _, o := range oids {
		regs, _ := archivo.LeerLineas(blobs[o])
		for _, l := range regs {
			if l.Sano {
				out = append(out, l)
			}
		}
	}
	return out, nil
}

// catFile are the blobs git cat-file --batch gives for each object of
// pedir, by the object as asked; one missing (or not a blob) is not there.
// One of more than max bytes is an error.
func catFile(root string, pedir []string, max int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	if len(pedir) == 0 {
		return out, nil
	}
	var in bytes.Buffer
	for _, p := range pedir {
		in.WriteString(p + "\n")
	}
	raw, err := gitx.SalidaConTope(root, gitx.TopeListado, &in, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(bytes.NewReader(raw))
	for _, p := range pedir {
		cab, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file --batch: %v", err)
		}
		campos := strings.Fields(cab)
		if len(campos) != 3 {
			continue // missing (or ambiguous)
		}
		n, err := strconv.ParseInt(campos[2], 10, 64)
		if err != nil || n < 0 || n > max {
			return nil, fmt.Errorf("git cat-file --batch: tamano %q de %s", campos[2], p)
		}
		buf := make([]byte, n+1)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, fmt.Errorf("git cat-file --batch: %v", err)
		}
		if campos[1] == "blob" {
			out[p] = buf[:n]
		}
	}
	return out, nil
}

// git runs git in dir the way hoom reads a tree: bounded by
// gitx.TopeListado, with its hooks and filters in its process group and
// without the fsmonitor (finding 0f4078).
func git(dir string, args ...string) (string, error) {
	out, err := gitx.SalidaConTope(dir, gitx.TopeListado, nil, args...)
	return string(out), err
}

// ArchivoDe is the task file of slug, relative to root: the one it already
// has, in any year (the first one), or the one of the year of now (UTC).
// existe says it has one. What is in the way (a .hoom/archivo or a year
// that is not a directory, a task file that is not a regular file) is an
// error.
func ArchivoDe(root, slug string, now time.Time) (rel string, existe bool, err error) {
	if !archivo.EsNombreDeTarea(slug) {
		return "", false, fmt.Errorf("%q no sirve de nombre de archivo de tarea", slug)
	}
	base := filepath.Join(root, ".hoom", archivo.Dir)
	nuevo := ".hoom/" + archivo.Dir + "/" + now.UTC().Format("2006") + "/" + slug + ".jsonl"
	fi, err := os.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nuevo, false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !fi.IsDir() {
		return "", false, fmt.Errorf(".hoom/%s no es un directorio (%s)", archivo.Dir, fi.Mode().Type())
	}
	es, err := os.ReadDir(base)
	if err != nil {
		return "", false, err
	}
	sort.Slice(es, func(i, j int) bool { return es[i].Name() < es[j].Name() })
	for _, e := range es {
		if !archivo.EsArchivoDeTarea(e.Name(), slug+".jsonl") {
			continue
		}
		rel := ".hoom/" + archivo.Dir + "/" + e.Name()
		fa, err := os.Lstat(filepath.Join(base, e.Name()))
		if err != nil {
			return "", false, err
		}
		if !fa.IsDir() {
			if e.Name() == now.UTC().Format("2006") {
				return "", false, fmt.Errorf("%s no es un directorio (%s)", rel, fa.Mode().Type())
			}
			continue
		}
		p := filepath.Join(base, e.Name(), slug+".jsonl")
		ff, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		rel += "/" + slug + ".jsonl"
		if !ff.Mode().IsRegular() {
			return "", false, fmt.Errorf("el archivo de tarea %s no es un archivo regular (%s)", rel, ff.Mode().Type())
		}
		return rel, true, nil
	}
	return nuevo, false, nil
}

// Resultado is one sealed task: how many loose records left and where
// they are.
type Resultado struct {
	Slug       string      `json:"slug"`
	Archivo    string      `json:"archivo"`
	Registros  int         `json:"registros"`
	NoSellados []NoSellado `json:"no_sellados"`
}

// Sellar seals the task slug of root now, with its proof: it ends whole or
// leaves nothing. The caller holds Bloquear. A task with nothing to seal is
// a Resultado with Registros 0 and no change.
func Sellar(root, slug string, now time.Time) (Resultado, error) {
	res := Resultado{Slug: slug, NoSellados: []NoSellado{}}
	if !archivo.EsNombreDeTarea(slug) {
		return res, fmt.Errorf("%q no sirve de nombre de archivo de tarea: no se sella", slug)
	}
	u, err := Leer(root)
	if err != nil {
		return res, err
	}
	t, err := u.Tarea(slug)
	if err != nil {
		return res, err
	}
	res.NoSellados = append(res.NoSellados, t.NoSellados...)
	rel, existe, err := ArchivoDe(root, slug, now)
	if err != nil {
		return res, err
	}
	res.Archivo = rel
	if len(t.Sellables) == 0 {
		return res, nil
	}
	abs := filepath.Join(root, filepath.FromSlash(rel))
	var previo []byte
	if existe {
		previo, err = leerRegular(abs)
		if err != nil {
			return res, fmt.Errorf("el archivo de tarea %s: %v", rel, err)
		}
		lineas, ilegibles := archivo.LeerLineas(previo)
		if len(ilegibles) > 0 {
			return res, fmt.Errorf("el archivo de tarea %s tiene lineas ilegibles: %s:%d", rel, rel, ilegibles[0])
		}
		for _, l := range lineas {
			if !l.Sano {
				return res, fmt.Errorf("el archivo de tarea %s tiene lineas ilegibles: %s:%d (el sha256 no es el de su texto)", rel, rel, l.Num)
			}
		}
	}
	// a record already archived: with the same bytes only its loose file
	// goes; with other bytes (or damaged) the sealing is refused
	arch := archivo.Leer(root)
	var nuevas []byte
	for _, r := range t.Sellables {
		carpeta, nombre, _ := archivo.RutaValida(r.Ruta)
		if arch.Tiene(carpeta, nombre) {
			s := hoomfs.Entrada{Nombre: nombre, Contenido: r.Texto}
			if _, av := arch.Resolver(carpeta, nombre, &s, maxRegistro); len(av) > 0 {
				return res, fmt.Errorf("%s ya esta archivado con otros bytes: %s", r.Ruta, av[0])
			}
			continue
		}
		l, err := archivo.EscribirLinea(r.Ruta, r.Texto)
		if err != nil {
			return res, err
		}
		nuevas = append(nuevas, l...)
	}
	antes, err := fotografiar(root)
	if err != nil {
		return res, fmt.Errorf("no se pudo hacer la prueba antes de sellar: %v", err)
	}

	// write: the task file whole (a temporary renamed over it), then the
	// loose files away
	contenido := append([]byte(nil), previo...)
	if len(contenido) > 0 && contenido[len(contenido)-1] != '\n' {
		contenido = append(contenido, '\n')
	}
	contenido = append(contenido, nuevas...)
	creados, err := crearDirs(root, path.Dir(rel))
	deshacer := func(borrados []Registro) error {
		var errs []string
		if len(nuevas) > 0 {
			if existe {
				if err := escribirAtomico(abs, previo); err != nil {
					errs = append(errs, fmt.Sprintf("no pude devolver %s: %v", rel, err))
				}
			} else if err := os.Remove(abs); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Sprintf("no pude borrar %s: %v", rel, err))
			}
		}
		for i := len(creados) - 1; i >= 0; i-- {
			_ = os.Remove(creados[i]) // only if empty
		}
		for _, r := range borrados {
			if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(r.Ruta)), r.Texto, 0o644); err != nil {
				errs = append(errs, fmt.Sprintf("no pude devolver %s desde HEAD: %v", r.Ruta, err))
			}
		}
		if len(errs) > 0 {
			return errors.New(strings.Join(errs, "; "))
		}
		return nil
	}
	fallar := func(borrados []Registro, motivo error) (Resultado, error) {
		if derr := deshacer(borrados); derr != nil {
			return res, fmt.Errorf("%v; y al deshacer: %v", motivo, derr)
		}
		return res, fmt.Errorf("%v (se deshizo: %s quedo como estaba y los sueltos volvieron desde HEAD)", motivo, rel)
	}
	if err != nil {
		return fallar(nil, err)
	}
	if len(nuevas) > 0 {
		if err := escribirAtomico(abs, contenido); err != nil {
			return fallar(nil, fmt.Errorf("no pude escribir %s: %v", rel, err))
		}
	}
	var borrados []Registro
	for _, r := range t.Sellables {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(r.Ruta))); err != nil {
			return fallar(borrados, fmt.Errorf("no pude borrar %s: %v", r.Ruta, err))
		}
		borrados = append(borrados, r)
	}
	despues, err := fotografiar(root)
	if err != nil {
		return fallar(borrados, fmt.Errorf("la prueba de equivalencia no se pudo hacer: %v", err))
	}
	if d := antes.diferencia(despues); d != "" {
		return fallar(borrados, fmt.Errorf("la prueba de equivalencia fallo: %s", d))
	}
	res.Registros = len(t.Sellables)
	return res, nil
}

// leerRegular reads the regular file p without following a symlink.
func leerRegular(p string) ([]byte, error) {
	f, err := hoomfs.AbrirRegular(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// crearDirs creates the directories of rel under root that do not exist,
// and gives them back, outermost first, so that undoing removes them. One
// in the way that is not a directory is an error.
func crearDirs(root, rel string) ([]string, error) {
	var creados []string
	actual := root
	for _, parte := range strings.Split(rel, "/") {
		actual = filepath.Join(actual, parte)
		fi, err := os.Lstat(actual)
		if err == nil {
			if !fi.IsDir() {
				return creados, fmt.Errorf("%s no es un directorio (%s)", actual, fi.Mode().Type())
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return creados, err
		}
		if err := os.Mkdir(actual, 0o755); err != nil {
			return creados, err
		}
		creados = append(creados, actual)
	}
	return creados, nil
}

// escribirAtomico replaces p with b: a temporary of the same directory,
// synced and renamed over it. A reader sees the old file or the new one,
// never half of it.
func escribirAtomico(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".sellado-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, 0o644)
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// foto is what the proof compares: every record of the union of the four
// directories (its bytes, or its error), the warnings, the unreadable lines
// and the fingerprint of the change.
type foto struct {
	registros map[string]string
	avisos    []string
	ilegibles []string
	huella    string
}

func fotografiar(root string) (foto, error) {
	f := foto{registros: map[string]string{}}
	a := archivo.Leer(root)
	f.ilegibles = append([]string{}, a.Ilegibles...)
	for _, c := range archivo.Carpetas {
		lec, err := a.Recorrer(root, c, esJSON, maxRegistro, func(e archivo.Entrada) {
			v := ""
			if e.Err != nil {
				v = "error: " + e.Err.Error()
			} else {
				s := sha256.Sum256(e.Contenido)
				v = hex.EncodeToString(s[:])
			}
			f.registros[".hoom/"+c+"/"+e.Nombre] = v
		})
		if err != nil {
			return f, fmt.Errorf(".hoom/%s: %v", c, err)
		}
		f.avisos = append(f.avisos, lec.Avisos...)
	}
	h, err := gitx.HuellaConTope(root, gitx.TopeListado)
	if err != nil {
		return f, fmt.Errorf("la huella del cambio: %v", err)
	}
	f.huella = h
	return f, nil
}

// diferencia is the first difference between two photos, "" when they are
// the same.
func (a foto) diferencia(b foto) string {
	var rutas []string
	for r := range a.registros {
		rutas = append(rutas, r)
	}
	for r := range b.registros {
		if _, ok := a.registros[r]; !ok {
			rutas = append(rutas, r)
		}
	}
	sort.Strings(rutas)
	for _, r := range rutas {
		x, okx := a.registros[r]
		y, oky := b.registros[r]
		switch {
		case !oky:
			return r + " ya no se lee"
		case !okx:
			return r + " aparecio"
		case x != y:
			return r + " se lee distinto (" + y + ")"
		}
	}
	if d := difLista("aviso", a.avisos, b.avisos); d != "" {
		return d
	}
	if d := difLista("ilegible", a.ilegibles, b.ilegibles); d != "" {
		return d
	}
	if a.huella != b.huella {
		return fmt.Sprintf("la huella del cambio paso de %s a %s", a.huella, b.huella)
	}
	return ""
}

func difLista(que string, a, b []string) string {
	for i := 0; i < len(a) || i < len(b); i++ {
		switch {
		case i >= len(a):
			return que + " nuevo: " + b[i]
		case i >= len(b):
			return que + " que ya no esta: " + a[i]
		case a[i] != b[i]:
			return que + " distinto: " + a[i] + " -> " + b[i]
		}
	}
	return ""
}
