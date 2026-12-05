package archivo

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hoomdev/hoomai/internal/hoomfs"
)

// racyVentana is how close to the cached read time a file's ctime must be to
// still verify raw bytes on a matching lstat signature (Git's racy-git rule):
// protects against in-place same-size rewrites with restored mtime within the
// same coarse filesystem clock tick (e.g. Linux jiffies).
const racyVentana = 2 * time.Second

// firmaArchivo is the lstat identity of one regular task file.
type firmaArchivo struct {
	conInodo bool
	dev      uint64
	ino      uint64
	size     int64
	mtime    int64 // UnixNano
	ctimeSec int64
	ctimeNs  int64
}

func (f firmaArchivo) ctime() time.Time {
	return time.Unix(f.ctimeSec, f.ctimeNs)
}

func (f firmaArchivo) esRacy(en time.Time) bool {
	if !f.conInodo {
		return true
	}
	return en.Sub(f.ctime()) < racyVentana
}

type registroParseado struct {
	carpeta string
	nombre  string
	reg     registro
	ubicado Ubicado
}

// archivoParseado is the immutable parsed result of one regular task file.
// None of its fields are ever mutated after construction.
type archivoParseado struct {
	firma     firmaArchivo
	racy      bool
	raw       []byte // kept only while racy is true
	regs      []registroParseado
	ilegibles []string
}

// indiceRaiz is the immutable merged view of a root's last reading, reused
// without rebuilding maps when every file entry matches unchanged.
type indiceRaiz struct {
	porCarpeta map[string]map[string][]registro
	porArchivo map[string][]Ubicado
	ilegibles  []string
}

type cacheRaiz struct {
	archivos map[string]*archivoParseado
	orden    []string
	indice   *indiceRaiz
}

var cache = struct {
	mu        sync.Mutex
	raices    map[string]*cacheRaiz
	parseados map[string]int
}{
	raices:    map[string]*cacheRaiz{},
	parseados: map[string]int{},
}

func claveRaiz(root string) string {
	abs, err := filepath.Abs(root)
	if err != nil {
		return filepath.Clean(root)
	}
	return filepath.Clean(abs)
}

// Parseados returns how many task files of root (compared by cleaned absolute
// path) this process has parsed.
func Parseados(root string) int {
	clave := claveRaiz(root)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	return cache.parseados[clave]
}

// Olvidar clears the in-process task-file cache so the next reading parses
// every task file again.
func Olvidar() {
	cache.mu.Lock()
	cache.raices = map[string]*cacheRaiz{}
	cache.mu.Unlock()
}

func parsearArchivo(rel string, raw []byte, sig firmaArchivo, ahora time.Time) *archivoParseado {
	regs, ileg := LeerLineas(raw)
	ent := &archivoParseado{
		firma: sig,
		racy:  sig.esRacy(ahora),
	}
	if ent.racy {
		ent.raw = append([]byte(nil), raw...)
	}
	if len(ileg) > 0 {
		ent.ilegibles = make([]string, len(ileg))
		for i, n := range ileg {
			ent.ilegibles[i] = fmt.Sprintf("archivo ilegible %s:%d", rel, n)
		}
	}
	if len(regs) > 0 {
		ent.regs = make([]registroParseado, len(regs))
		for i, l := range regs {
			ref := fmt.Sprintf("%s:%d", rel, l.Num)
			carpeta, nombre, _ := RutaValida(l.Ruta)
			reg := registro{ref: ref, texto: l.Texto}
			if !l.Sano {
				reg.err = fmt.Errorf("%s: el sha256 no es el de su texto", ref)
			}
			ent.regs[i] = registroParseado{
				carpeta: carpeta,
				nombre:  nombre,
				reg:     reg,
				ubicado: Ubicado{Ref: ref, Ruta: l.Ruta},
			}
		}
	}
	return ent
}

// leerRegularConInfo opens name in sub as the regular file described by fi,
// returning its bytes and the descriptor's FileInfo. If another writer
// atomically renames a new regular file over name between Lstat and open, it
// retries so concurrent readers observe the old or new file cleanly (even when
// the OS immediately reuses the freed inode number).
func leerRegularConInfo(sub *os.Root, name string, fi fs.FileInfo, max int64) ([]byte, fs.FileInfo, error) {
	const maxIntentos = 32
	cur := fi
	for intento := 0; intento < maxIntentos; intento++ {
		f, err := hoomfs.AbrirRegularEn(sub, name, cur)
		if err != nil {
			if intento+1 < maxIntentos && strings.Contains(err.Error(), "cambio entre mirarlo y abrirlo") {
				if next, lerr := sub.Lstat(name); lerr == nil && next.Mode().IsRegular() {
					cur = next
					runtime.Gosched()
					continue
				}
			}
			return nil, nil, err
		}
		st, serr := f.Stat()
		if serr != nil {
			f.Close()
			return nil, nil, serr
		}
		raw, rerr := io.ReadAll(io.LimitReader(f, max+1))
		f.Close()
		if rerr != nil {
			return nil, nil, rerr
		}
		if int64(len(raw)) > max {
			return nil, nil, fmt.Errorf("%s pasa de %d bytes", name, max)
		}
		return raw, st, nil
	}
	return nil, nil, fmt.Errorf("%s cambio entre mirarlo y abrirlo", name)
}

// estadoLectura collects one pass over root/.hoom/archivo/.
type estadoLectura struct {
	sinCache     bool
	prev         *cacheRaiz
	archivos     map[string]*archivoParseado
	orden        []string
	ilegibles    []string
	parseados    int
	reutilizable bool
}

func (st *estadoLectura) agregarIlegible(msg string) {
	st.ilegibles = append(st.ilegibles, msg)
}

func (st *estadoLectura) leerArchivo(sub *os.Root, name, frel string) {
	fi, err := sub.Lstat(name)
	if err != nil {
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", frel, err))
		st.reutilizable = false
		return
	}
	if !fi.Mode().IsRegular() {
		// Delegate to hoomfs.LeerRegularEn so symlink/FIFO error messages stay
		// byte-for-byte identical to an uncached reading.
		_, rerr := hoomfs.LeerRegularEn(sub, name, MaxArchivo)
		if rerr != nil {
			st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", frel, rerr))
			st.reutilizable = false
			return
		}
		fi, err = sub.Lstat(name)
		if err != nil {
			st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", frel, err))
			st.reutilizable = false
			return
		}
	}

	sig := obtenerFirma(fi)
	ahora := time.Now()

	var cached *archivoParseado
	if !st.sinCache && st.prev != nil {
		cached = st.prev.archivos[frel]
	}

	// Fast path: non-racy inode+size+mtime+ctime match.
	if cached != nil && sig.conInodo && sig == cached.firma && !cached.racy {
		st.archivos[frel] = cached
		st.orden = append(st.orden, frel)
		st.ilegibles = append(st.ilegibles, cached.ilegibles...)
		return
	}

	// Read bytes (either racy validation or cache miss).
	raw, descInfo, err := leerRegularConInfo(sub, name, fi, MaxArchivo)
	if err != nil {
		st.agregarIlegible(fmt.Sprintf("archivo ilegible %s: %v", frel, err))
		st.reutilizable = false
		return
	}

	sigDesc := obtenerFirma(descInfo)

	// Racy validation: if bytes match, reuse parsed result without reparsing.
	if cached != nil && sigDesc == cached.firma && cached.racy && bytes.Equal(raw, cached.raw) {
		ent := cached
		if sigDesc.conInodo && !sigDesc.esRacy(ahora) {
			// File is now strictly older than the racy window and bytes matched:
			// promote to a non-racy immutable entry and release raw bytes.
			ent = &archivoParseado{
				firma:     cached.firma,
				racy:      false,
				regs:      cached.regs,
				ilegibles: cached.ilegibles,
			}
			st.reutilizable = false
		}
		st.archivos[frel] = ent
		st.orden = append(st.orden, frel)
		st.ilegibles = append(st.ilegibles, ent.ilegibles...)
		return
	}

	// Cache miss: parse and verify sha256.
	if int64(len(raw)) != descInfo.Size() {
		sigDesc.size = int64(len(raw))
		sigDesc.conInodo = false
	}
	ent := parsearArchivo(frel, raw, sigDesc, time.Now())
	st.parseados++
	st.reutilizable = false
	st.archivos[frel] = ent
	st.orden = append(st.orden, frel)
	st.ilegibles = append(st.ilegibles, ent.ilegibles...)
}

func construirIndice(orden []string, archivos map[string]*archivoParseado, ilegibles []string) *indiceRaiz {
	idx := &indiceRaiz{
		porCarpeta: map[string]map[string][]registro{},
		porArchivo: map[string][]Ubicado{},
	}
	if len(ilegibles) > 0 {
		idx.ilegibles = append([]string(nil), ilegibles...)
	}
	for _, frel := range orden {
		ent := archivos[frel]
		for _, rp := range ent.regs {
			m := idx.porCarpeta[rp.carpeta]
			if m == nil {
				m = map[string][]registro{}
				idx.porCarpeta[rp.carpeta] = m
			}
			m[rp.nombre] = append(m[rp.nombre], rp.reg)
			idx.porArchivo[frel] = append(idx.porArchivo[frel], rp.ubicado)
		}
	}
	return idx
}

func puedeReutilizar(st *estadoLectura) bool {
	if !st.reutilizable || st.prev == nil || st.prev.indice == nil {
		return false
	}
	if !slices.Equal(st.ilegibles, st.prev.indice.ilegibles) {
		return false
	}
	if !slices.Equal(st.orden, st.prev.orden) {
		return false
	}
	for _, frel := range st.orden {
		if st.archivos[frel] != st.prev.archivos[frel] {
			return false
		}
	}
	return true
}

func archivadosDesdeIndice(idx *indiceRaiz) *Archivados {
	a := &Archivados{
		porCarpeta: idx.porCarpeta,
		porArchivo: idx.porArchivo,
	}
	if len(idx.ilegibles) > 0 {
		a.Ilegibles = append([]string(nil), idx.ilegibles...)
	}
	return a
}
