// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee-una-vez.md
// sobre la cache por proceso en internal/archivo:
//
//   - CA-881: sobre secuencias al azar y casos limite de cambios en
//     .hoom/archivo/ (agregar, cambiar, borrar, renombrar; reescribir en el
//     lugar con el mismo tamano y la misma fecha de modificacion; sustituir
//     por directorio; lineas ilegibles y danadas; archivos sueltos que
//     coinciden y que difieren; y HOOM_ARCHIVO_SIN_CACHE=1), cada archivo.Leer
//     da exactamente lo mismo que despues de archivo.Olvidar() en Nombres,
//     Rutas, DeArchivo, Tiene, Ilegibles, Recorrer (con Avisos e Ilegibles),
//     Buscar y SoloArchivados. Parseados sube solo por los archivos que
//     cambiaron.
//   - CA-883: mutar in-place Entrada.Contenido, Archivados.Ilegibles,
//     Lectura.Ilegibles, Lectura.Avisos y los slices devueltos por Nombres,
//     Rutas y DeArchivo no contamina la lectura siguiente. Ocho goroutines
//     leyendo la misma raiz mientras otra reescribe un archivo de tarea
//     (renombre atomico y reescritura en el lugar del mismo tamano) pasan con
//     -race y ven siempre un estado consistente (el de antes o el de despues).
//
// Los casos de enlace simbolico y FIFO (CA-881 en Unix) viven en
// lo_archivado_se_lee_una_vez_unix_test.go. Escritos desde el spec, sin leer
// la implementacion. Todo identificador privado lleva el prefijo luv.
package archivo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	luvMaxBytes       int64 = 1 << 20
	luvSemillaDefecto int64 = 20261205881
)

type luvEntradaSnap struct {
	Nombre    string
	Contenido string
	HasErr    bool
	ErrText   string
	Origen    string
}

type luvRecorrerSnap struct {
	Entradas []luvEntradaSnap
	Lectura  Lectura
	HasErr   bool
	ErrText  string
}

type luvBuscarSnap struct {
	Existe  bool
	Entrada luvEntradaSnap
}

type luvSnap struct {
	Nombres        map[string][]string
	Rutas          []string
	DeArchivo      map[string][]Ubicado
	Tiene          map[string]bool
	Ilegibles      []string
	RecorrerMetodo map[string]luvRecorrerSnap
	RecorrerPkg    map[string]luvRecorrerSnap
	Buscar         map[string]luvBuscarSnap
	SoloArchivados map[string][]luvEntradaSnap
}

func luvNormEntrada(e Entrada) luvEntradaSnap {
	s := luvEntradaSnap{
		Nombre:    e.Nombre,
		Contenido: string(e.Contenido),
		Origen:    e.Origen,
	}
	if e.Err != nil {
		s.HasErr = true
		s.ErrText = e.Err.Error()
	}
	return s
}

func luvCopiarStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func luvCopiarUbicados(in []Ubicado) []Ubicado {
	if in == nil {
		return nil
	}
	out := make([]Ubicado, len(in))
	copy(out, in)
	return out
}

func luvErrStr(err error) (bool, string) {
	if err == nil {
		return false, ""
	}
	return true, err.Error()
}

// luvTomarSnap captura todo lo observable de Leer, Recorrer (metodo y
// paquete), Buscar y SoloArchivados sobre root sin tocar testing.T (seguro
// para usar desde goroutines con timeout).
func luvTomarSnap(root string, archivos []string, rutas []string) (luvSnap, error) {
	a := Leer(root)
	snap := luvSnap{
		Nombres:        make(map[string][]string, len(Carpetas)),
		Rutas:          luvCopiarStrings(a.Rutas()),
		DeArchivo:      make(map[string][]Ubicado, len(archivos)),
		Tiene:          make(map[string]bool, len(rutas)),
		Ilegibles:      luvCopiarStrings(a.Ilegibles),
		RecorrerMetodo: make(map[string]luvRecorrerSnap, len(Carpetas)),
		RecorrerPkg:    make(map[string]luvRecorrerSnap, len(Carpetas)),
		Buscar:         make(map[string]luvBuscarSnap, len(rutas)),
		SoloArchivados: make(map[string][]luvEntradaSnap, len(Carpetas)),
	}
	quiere := func(string) bool { return true }

	for _, c := range Carpetas {
		snap.Nombres[c] = luvCopiarStrings(a.Nombres(c))

		var entM []luvEntradaSnap
		lecM, errM := a.Recorrer(root, c, quiere, luvMaxBytes, func(e Entrada) {
			entM = append(entM, luvNormEntrada(e))
		})
		hasM, txtM := luvErrStr(errM)
		snap.RecorrerMetodo[c] = luvRecorrerSnap{
			Entradas: entM,
			Lectura:  Lectura{Avisos: luvCopiarStrings(lecM.Avisos), Ilegibles: luvCopiarStrings(lecM.Ilegibles)},
			HasErr:   hasM,
			ErrText:  txtM,
		}

		var entP []luvEntradaSnap
		lecP, errP := Recorrer(root, c, quiere, luvMaxBytes, func(e Entrada) {
			entP = append(entP, luvNormEntrada(e))
		})
		hasP, txtP := luvErrStr(errP)
		snap.RecorrerPkg[c] = luvRecorrerSnap{
			Entradas: entP,
			Lectura:  Lectura{Avisos: luvCopiarStrings(lecP.Avisos), Ilegibles: luvCopiarStrings(lecP.Ilegibles)},
			HasErr:   hasP,
			ErrText:  txtP,
		}

		var solo []luvEntradaSnap
		for _, e := range SoloArchivados(root, c, luvMaxBytes) {
			solo = append(solo, luvNormEntrada(e))
		}
		snap.SoloArchivados[c] = solo
	}

	for _, rel := range archivos {
		snap.DeArchivo[rel] = luvCopiarUbicados(a.DeArchivo(rel))
	}

	for _, r := range rutas {
		partes := strings.Split(r, "/")
		if len(partes) == 3 && partes[0] == ".hoom" {
			snap.Tiene[r] = a.Tiene(partes[1], partes[2])
		}
		e, ok := Buscar(root, r, luvMaxBytes)
		snap.Buscar[r] = luvBuscarSnap{Existe: ok, Entrada: luvNormEntrada(e)}
	}
	return snap, nil
}

func luvCompararSnaps(t *testing.T, ca, paso string, got, want luvSnap) {
	t.Helper()
	if !reflect.DeepEqual(got.Nombres, want.Nombres) {
		t.Fatalf("%s (%s): Nombres difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.Nombres, want.Nombres)
	}
	if !reflect.DeepEqual(got.Rutas, want.Rutas) {
		t.Fatalf("%s (%s): Rutas difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.Rutas, want.Rutas)
	}
	if !reflect.DeepEqual(got.DeArchivo, want.DeArchivo) {
		t.Fatalf("%s (%s): DeArchivo difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.DeArchivo, want.DeArchivo)
	}
	if !reflect.DeepEqual(got.Tiene, want.Tiene) {
		t.Fatalf("%s (%s): Tiene difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.Tiene, want.Tiene)
	}
	if !reflect.DeepEqual(got.Ilegibles, want.Ilegibles) {
		t.Fatalf("%s (%s): Ilegibles difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.Ilegibles, want.Ilegibles)
	}
	if !reflect.DeepEqual(got.RecorrerMetodo, want.RecorrerMetodo) {
		t.Fatalf("%s (%s): a.Recorrer difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.RecorrerMetodo, want.RecorrerMetodo)
	}
	if !reflect.DeepEqual(got.RecorrerPkg, want.RecorrerPkg) {
		t.Fatalf("%s (%s): Recorrer difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.RecorrerPkg, want.RecorrerPkg)
	}
	if !reflect.DeepEqual(got.RecorrerMetodo, got.RecorrerPkg) {
		t.Fatalf("%s (%s): a.Recorrer y archivo.Recorrer difieren:\nmetodo: %#v\npkg:    %#v", ca, paso, got.RecorrerMetodo, got.RecorrerPkg)
	}
	if !reflect.DeepEqual(got.Buscar, want.Buscar) {
		t.Fatalf("%s (%s): Buscar difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.Buscar, want.Buscar)
	}
	if !reflect.DeepEqual(got.SoloArchivados, want.SoloArchivados) {
		t.Fatalf("%s (%s): SoloArchivados difiere:\ncache:  %#v\nlimpio: %#v", ca, paso, got.SoloArchivados, want.SoloArchivados)
	}
}

func luvLineaValida(t *testing.T, ruta string, texto []byte) []byte {
	t.Helper()
	l, err := EscribirLinea(ruta, texto)
	if err != nil {
		t.Fatalf("fixture: EscribirLinea(%q): %v", ruta, err)
	}
	return l
}

func luvLineaDanada(t *testing.T, ruta string, texto []byte) []byte {
	t.Helper()
	sum := sha256.Sum256([]byte("otro-contenido-para-romper-sha256"))
	raw, err := json.Marshal(struct {
		Ruta   string `json:"ruta"`
		Sha256 string `json:"sha256"`
		Texto  string `json:"texto"`
	}{
		Ruta:   ruta,
		Sha256: hex.EncodeToString(sum[:]),
		Texto:  string(texto),
	})
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func luvEscribir(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// luvReescribirEnElLugar sobrescribe p con data (que debe tener el mismo
// tamano que el archivo actual) sin cambiar inodo ni tamano y conservando la
// misma fecha de modificacion (como touch -r).
func luvReescribirEnElLugar(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatalf("fixture: lstat %s: %v", rel, err)
	}
	if fi.Size() != int64(len(data)) {
		t.Fatalf("fixture: reescritura en el lugar exige mismo tamano (%d != %d) en %s", fi.Size(), len(data), rel)
	}
	f, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	n, err := f.WriteAt(data, 0)
	cerr := f.Close()
	if err != nil || n != len(data) || cerr != nil {
		t.Fatalf("fixture: WriteAt %s: n=%d err=%v close=%v", rel, n, err, cerr)
	}
	mt := fi.ModTime()
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func luvRaiz(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func luvSemilla(t *testing.T) int64 {
	t.Helper()
	if s := os.Getenv("LUV_SEMILLA"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("LUV_SEMILLA=%q: %v", s, err)
		}
		return n
	}
	return luvSemillaDefecto
}

// luvPasoMutacion describe una mutacion determinista en .hoom/ para repetir
// exactamente la misma secuencia con cache (sin Olvidar) y limpia (con
// Olvidar antes de cada paso).
type luvPasoMutacion struct {
	desc           string
	esperadoDelta  int
	esperadoLimpio int // cantidad total de archivos de tarea regulares tras el paso
	aplicar        func(t *testing.T, root string)
}

func luvPayloadFijo(carpeta, nombre string, tag int) []byte {
	return []byte(fmt.Sprintf(`{"carpeta":%q,"nombre":%q,"v":"%08d"}`+"\n", carpeta, nombre, tag))
}

// CA-881: secuencias al azar (semilla fija imprimible en logs) de mutaciones
// en .hoom/archivo/ (agregar, cambiar, borrar, renombrar; reescribir en el
// lugar con el mismo tamano y la misma mtime; sustituir por directorio;
// lineas ilegibles y danadas; sueltos que coinciden y que difieren). Cada
// lectura con cache coincide exactamente con una lectura limpia tras Olvidar,
// y Parseados sube solo por los archivos que cambiaron.
func TestCA881_SecuenciaAlAzarDeMutacionesCoincideConLecturaLimpia(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	semilla := luvSemilla(t)
	t.Logf("CA-881: semilla %d (LUV_SEMILLA=%d la repite)", semilla, semilla)
	rnd := rand.New(rand.NewSource(semilla))

	poolArchivos := []string{
		".hoom/archivo/2025/alfa.jsonl",
		".hoom/archivo/2026/beta.jsonl",
		".hoom/archivo/2026/gamma.jsonl",
		".hoom/archivo/2026/delta.jsonl",
		".hoom/archivo/2027/omega.jsonl",
	}
	poolRutas := []string{
		".hoom/findings/f01.json",
		".hoom/findings/f02.json",
		".hoom/findings/f03.json",
		".hoom/verdicts/v01.json",
		".hoom/verdicts/v02.json",
		".hoom/reviews/r01.json",
		".hoom/reviews/r02.json",
		".hoom/approvals/a01.json",
		".hoom/findings/inexistente.json",
	}

	// Estado del modelo para generar mutaciones validas y saber exactamente
	// cuantos archivos regulares de tarea cambian en cada paso.
	regulares := map[string][]byte{}
	directorios := map[string]bool{}
	sueltos := map[string][]byte{}
	tagSeq := 1

	armarContenido := func(minLineas int, conIlegible, conDanada bool) []byte {
		var buf bytes.Buffer
		n := minLineas + rnd.Intn(3)
		for i := 0; i < n; i++ {
			r := poolRutas[rnd.Intn(len(poolRutas)-1)]
			partes := strings.Split(r, "/")
			payload := luvPayloadFijo(partes[1], partes[2], tagSeq)
			tagSeq++
			if conDanada && i == n-1 {
				buf.Write(luvLineaDanada(t, r, payload))
			} else {
				buf.Write(luvLineaValida(t, r, payload))
			}
		}
		if conIlegible {
			buf.WriteString("{linea-ilegible-json\n")
		}
		return buf.Bytes()
	}

	contarRegulares := func() int { return len(regulares) }

	var pasos []luvPasoMutacion

	// Paso 0: arrancar con dos archivos validos (uno con fecha vieja para
	// probar despues reescritura en el lugar fuera de la ventana reciente).
	{
		a0 := poolArchivos[0]
		a1 := poolArchivos[1]
		tagSeq++
		b0 := luvLineaValida(t, poolRutas[0], luvPayloadFijo("findings", "f01.json", tagSeq))
		tagSeq++
		b1 := append(
			luvLineaValida(t, poolRutas[3], luvPayloadFijo("verdicts", "v01.json", tagSeq)),
			luvLineaValida(t, poolRutas[5], luvPayloadFijo("reviews", "r01.json", tagSeq+1))...,
		)
		tagSeq += 2
		regulares[a0] = b0
		regulares[a1] = b1
		vieja := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		pasos = append(pasos, luvPasoMutacion{
			desc:           "inicio con 2 archivos de tarea",
			esperadoDelta:  2,
			esperadoLimpio: contarRegulares(),
			aplicar: func(t *testing.T, root string) {
				luvEscribir(t, root, a0, b0)
				if err := os.Chtimes(filepath.Join(root, filepath.FromSlash(a0)), vieja, vieja); err != nil {
					t.Fatal(err)
				}
				luvEscribir(t, root, a1, b1)
			},
		})
	}

	// Paso 1: lectura sin cambios -> 0 parseados.
	pasos = append(pasos, luvPasoMutacion{
		desc:           "sin cambios tras lectura inicial",
		esperadoDelta:  0,
		esperadoLimpio: contarRegulares(),
		aplicar:        func(*testing.T, string) {},
	})

	// Paso 2: reescritura en el lugar con MISMO tamano y MISMA mtime sobre el
	// archivo con fecha vieja (touch -r).
	{
		a0 := poolArchivos[0]
		tagSeq++
		nuevo := luvLineaValida(t, poolRutas[0], luvPayloadFijo("findings", "f01.json", tagSeq))
		if len(nuevo) != len(regulares[a0]) {
			t.Fatalf("fixture: mismo tamano (%d vs %d)", len(nuevo), len(regulares[a0]))
		}
		regulares[a0] = nuevo
		pasos = append(pasos, luvPasoMutacion{
			desc:           "reescritura en el lugar mismo tamano y misma mtime (mtime vieja)",
			esperadoDelta:  1,
			esperadoLimpio: contarRegulares(),
			aplicar: func(t *testing.T, root string) {
				luvReescribirEnElLugar(t, root, a0, nuevo)
			},
		})
	}

	// Paso 3: reescritura en el lugar con MISMO tamano y MISMA mtime sobre el
	// archivo recien escrito (dentro de la ventana reciente < 2s).
	{
		a0 := poolArchivos[0]
		tagSeq++
		nuevo := luvLineaValida(t, poolRutas[0], luvPayloadFijo("findings", "f01.json", tagSeq))
		if len(nuevo) != len(regulares[a0]) {
			t.Fatalf("fixture: mismo tamano (%d vs %d)", len(nuevo), len(regulares[a0]))
		}
		regulares[a0] = nuevo
		pasos = append(pasos, luvPasoMutacion{
			desc:           "reescritura en el lugar mismo tamano y misma mtime (reciente)",
			esperadoDelta:  1,
			esperadoLimpio: contarRegulares(),
			aplicar: func(t *testing.T, root string) {
				luvReescribirEnElLugar(t, root, a0, nuevo)
			},
		})
	}

	// 40 pasos aleatorios cubriendo todas las mutaciones.
	const iteraciones = 40
	for it := 0; it < iteraciones; it++ {
		var keysReg, keysLibres []string
		for _, p := range poolArchivos {
			if _, ok := regulares[p]; ok {
				keysReg = append(keysReg, p)
			} else if !directorios[p] {
				keysLibres = append(keysLibres, p)
			}
		}
		sort.Strings(keysReg)
		sort.Strings(keysLibres)

		op := rnd.Intn(9)
		switch {
		case op == 0 && len(keysLibres) > 0: // agregar archivo nuevo (sano, con ilegible o con danada)
			rel := keysLibres[rnd.Intn(len(keysLibres))]
			conIleg := rnd.Intn(3) == 0
			conDan := rnd.Intn(3) == 0
			body := armarContenido(1, conIleg, conDan)
			regulares[rel] = body
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: agregar %s (ileg=%v dan=%v)", it, rel, conIleg, conDan),
				esperadoDelta:  1,
				esperadoLimpio: contarRegulares(),
				aplicar: func(t *testing.T, root string) {
					luvEscribir(t, root, rel, body)
				},
			})

		case op == 1 && len(keysReg) > 0: // cambiar contenido de archivo existente
			rel := keysReg[rnd.Intn(len(keysReg))]
			var body []byte
			for {
				body = armarContenido(1, rnd.Intn(4) == 0, rnd.Intn(4) == 0)
				if !bytes.Equal(body, regulares[rel]) {
					break
				}
			}
			regulares[rel] = body
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: cambiar %s", it, rel),
				esperadoDelta:  1,
				esperadoLimpio: contarRegulares(),
				aplicar: func(t *testing.T, root string) {
					luvEscribir(t, root, rel, body)
				},
			})

		case op == 2 && len(keysReg) > 0: // reescribir en el lugar mismo tamano y misma mtime
			rel := keysReg[rnd.Intn(len(keysReg))]
			// Primero garantizar una linea de tamano predecible; si ya es
			// sustituible con el mismo tamano, hacemos in-place directo.
			cur := regulares[rel]
			// Cambiar el primer "v":"XXXXXXXX" por otro digito del mismo ancho
			// y recalcular la linea del mismo tamano si es una sola linea, o
			// reemplazar por una linea valida de igual longitud.
			var nuevo []byte
			if idx := bytes.Index(cur, []byte(`\"v\":\"`)); idx >= 0 && bytes.Count(cur, []byte("\n")) == 1 {
				// Reconstruir la unica linea con otro valor de 8 digitos
				var rec struct {
					Ruta  string `json:"ruta"`
					Texto string `json:"texto"`
				}
				if json.Unmarshal(bytes.TrimSpace(cur), &rec) == nil {
					partes := strings.Split(rec.Ruta, "/")
					if len(partes) == 3 {
						tagSeq++
						cand := luvLineaValida(t, rec.Ruta, luvPayloadFijo(partes[1], partes[2], tagSeq))
						if len(cand) == len(cur) && !bytes.Equal(cand, cur) {
							nuevo = cand
						}
					}
				}
			}
			if nuevo != nil {
				regulares[rel] = nuevo
				pasos = append(pasos, luvPasoMutacion{
					desc:           fmt.Sprintf("it %d: in-place mismo tamano y mtime en %s", it, rel),
					esperadoDelta:  1,
					esperadoLimpio: contarRegulares(),
					aplicar: func(t *testing.T, root string) {
						luvReescribirEnElLugar(t, root, rel, nuevo)
					},
				})
			} else {
				// Si tenia varias lineas, primero sustituimos por una linea
				// de tamano fijo para que futuras iteraciones lo reescriban in-place.
				r := poolRutas[rnd.Intn(len(poolRutas)-1)]
				partes := strings.Split(r, "/")
				tagSeq++
				body := luvLineaValida(t, r, luvPayloadFijo(partes[1], partes[2], tagSeq))
				regulares[rel] = body
				pasos = append(pasos, luvPasoMutacion{
					desc:           fmt.Sprintf("it %d: reescribir %s (1 linea)", it, rel),
					esperadoDelta:  1,
					esperadoLimpio: contarRegulares(),
					aplicar: func(t *testing.T, root string) {
						luvEscribir(t, root, rel, body)
					},
				})
			}

		case op == 3 && len(keysReg) > 0: // borrar archivo de tarea
			rel := keysReg[rnd.Intn(len(keysReg))]
			delete(regulares, rel)
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: borrar %s", it, rel),
				esperadoDelta:  0,
				esperadoLimpio: contarRegulares(),
				aplicar: func(t *testing.T, root string) {
					if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
						t.Fatal(err)
					}
				},
			})

		case op == 4 && len(keysReg) > 0 && len(keysLibres) > 0: // renombrar archivo de tarea
			src := keysReg[rnd.Intn(len(keysReg))]
			dst := keysLibres[rnd.Intn(len(keysLibres))]
			regulares[dst] = regulares[src]
			delete(regulares, src)
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: renombrar %s -> %s", it, src, dst),
				esperadoDelta:  1,
				esperadoLimpio: contarRegulares(),
				aplicar: func(t *testing.T, root string) {
					dstAbs := filepath.Join(root, filepath.FromSlash(dst))
					if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(filepath.Join(root, filepath.FromSlash(src)), dstAbs); err != nil {
						t.Fatal(err)
					}
				},
			})

		case op == 5: // suelto que coincide o que difiere con archivado (0 parseados!)
			r := poolRutas[rnd.Intn(len(poolRutas)-1)]
			partes := strings.Split(r, "/")
			modo := rnd.Intn(3)
			if modo == 0 && len(sueltos[r]) > 0 {
				delete(sueltos, r)
				pasos = append(pasos, luvPasoMutacion{
					desc:           fmt.Sprintf("it %d: borrar suelto %s", it, r),
					esperadoDelta:  0,
					esperadoLimpio: contarRegulares(),
					aplicar: func(t *testing.T, root string) {
						if err := os.Remove(filepath.Join(root, filepath.FromSlash(r))); err != nil {
							t.Fatal(err)
						}
					},
				})
			} else {
				var body []byte
				// Si modo == 1 intentamos copiar los bytes exactos de un registro archivado de r
				if modo == 1 {
					for _, raw := range regulares {
						for _, line := range bytes.Split(raw, []byte("\n")) {
							if len(line) == 0 {
								continue
							}
							var rec struct {
								Ruta  string `json:"ruta"`
								Texto string `json:"texto"`
							}
							if json.Unmarshal(line, &rec) == nil && rec.Ruta == r {
								body = []byte(rec.Texto)
								break
							}
						}
						if body != nil {
							break
						}
					}
				}
				if body == nil {
					tagSeq++
					body = luvPayloadFijo(partes[1], partes[2], tagSeq)
				}
				sueltos[r] = body
				pasos = append(pasos, luvPasoMutacion{
					desc:           fmt.Sprintf("it %d: escribir suelto %s (coincide=%v)", it, r, modo == 1),
					esperadoDelta:  0,
					esperadoLimpio: contarRegulares(),
					aplicar: func(t *testing.T, root string) {
						luvEscribir(t, root, r, body)
					},
				})
			}

		case op == 6 && len(keysReg) > 0: // sustituir archivo cacheado por directorio
			rel := keysReg[rnd.Intn(len(keysReg))]
			delete(regulares, rel)
			directorios[rel] = true
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: sustituir %s por directorio", it, rel),
				esperadoDelta:  0,
				esperadoLimpio: contarRegulares(),
				aplicar: func(t *testing.T, root string) {
					p := filepath.Join(root, filepath.FromSlash(rel))
					if err := os.Remove(p); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(p, 0o755); err != nil {
						t.Fatal(err)
					}
				},
			})

		case op == 7 && len(directorios) > 0: // volver un directorio a archivo regular
			var dirs []string
			for d := range directorios {
				dirs = append(dirs, d)
			}
			sort.Strings(dirs)
			rel := dirs[rnd.Intn(len(dirs))]
			delete(directorios, rel)
			body := armarContenido(1, false, false)
			regulares[rel] = body
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: volver directorio %s a archivo regular", it, rel),
				esperadoDelta:  1,
				esperadoLimpio: contarRegulares(),
				aplicar: func(t *testing.T, root string) {
					if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
						t.Fatal(err)
					}
					luvEscribir(t, root, rel, body)
				},
			})

		default: // sin cambios -> 0 parseados
			pasos = append(pasos, luvPasoMutacion{
				desc:           fmt.Sprintf("it %d: sin cambios", it),
				esperadoDelta:  0,
				esperadoLimpio: contarRegulares(),
				aplicar:        func(*testing.T, string) {},
			})
		}
	}

	root := luvRaiz(t)

	// Pasada 1: con cache viva durante TODA la secuencia (nunca se llama a
	// Olvidar entre pasos). Verifica ademas los deltas exactos de Parseados.
	Olvidar()
	cacheSnaps := make([]luvSnap, len(pasos))
	for i, paso := range pasos {
		paso.aplicar(t, root)
		antes := Parseados(root)
		snap, err := luvTomarSnap(root, poolArchivos, poolRutas)
		if err != nil {
			t.Fatalf("CA-881 (%s): %v", paso.desc, err)
		}
		delta := Parseados(root) - antes
		if delta != paso.esperadoDelta {
			t.Fatalf("CA-881 (semilla %d, paso %d %q): Parseados subio %d, esperaba %d",
				semilla, i, paso.desc, delta, paso.esperadoDelta)
		}
		cacheSnaps[i] = snap
	}

	// Pasada 2 (oraculo): la misma secuencia en la misma raiz llamando a
	// Olvidar() ANTES de cada paso.
	if err := os.RemoveAll(filepath.Join(root, ".hoom")); err != nil {
		t.Fatal(err)
	}
	for i, paso := range pasos {
		paso.aplicar(t, root)
		Olvidar()
		antes := Parseados(root)
		limpio, err := luvTomarSnap(root, poolArchivos, poolRutas)
		if err != nil {
			t.Fatalf("CA-881 oraculo (%s): %v", paso.desc, err)
		}
		if delta := Parseados(root) - antes; delta != paso.esperadoLimpio {
			t.Fatalf("CA-881 oraculo (semilla %d, paso %d %q): tras Olvidar, Parseados subio %d, esperaba %d",
				semilla, i, paso.desc, delta, paso.esperadoLimpio)
		}
		luvCompararSnaps(t, fmt.Sprintf("CA-881 semilla %d", semilla), fmt.Sprintf("paso %d: %s", i, paso.desc), cacheSnaps[i], limpio)
	}
}

// CA-881 (caso limite): un archivo borrado sale de lo guardado (de cada raiz
// se guardan solo los archivos de su ultima lectura); si reaparece despues,
// se vuelve a parsear. Y los sueltos que difieren producen Avisos en Recorrer
// aunque .hoom/archivo no cambie.
func TestCA881_SoloUltimaLecturaYAvisosDeSueltos(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	root := luvRaiz(t)
	Olvidar()

	const relA = ".hoom/archivo/2026/a.jsonl"
	const ruta = ".hoom/findings/f1.json"
	pay1 := []byte(`{"id":"f1","v":"uno"}` + "\n")
	pay2 := []byte(`{"id":"f1","v":"dos"}` + "\n")
	line1 := luvLineaValida(t, ruta, pay1)

	luvEscribir(t, root, relA, line1)
	antes := Parseados(root)
	_ = Leer(root)
	if got := Parseados(root) - antes; got != 1 {
		t.Fatalf("CA-881: primera lectura parsea 1 archivo, fue %d", got)
	}

	// Borrar el archivo y leer: sale de la cache.
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(relA))); err != nil {
		t.Fatal(err)
	}
	antes = Parseados(root)
	a := Leer(root)
	if got := Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-881: al borrar no se parsea nada, fue %d", got)
	}
	if len(a.Rutas()) != 0 {
		t.Fatalf("CA-881: sin archivos de tarea, Rutas vacio: %v", a.Rutas())
	}

	// Volver a crear el archivo: debe parsearse de nuevo (+1).
	luvEscribir(t, root, relA, line1)
	antes = Parseados(root)
	a = Leer(root)
	if got := Parseados(root) - antes; got != 1 {
		t.Fatalf("CA-881: al reaparecer un archivo olvidado se vuelve a parsear (+1), fue %d", got)
	}
	if !a.Tiene("findings", "f1.json") {
		t.Fatalf("CA-881: el registro reaparecido se lee")
	}

	// Agregar un suelto con bytes distintos: Parseados sube 0 y Recorrer da aviso.
	luvEscribir(t, root, ruta, pay2)
	antes = Parseados(root)
	lec, err := Recorrer(root, "findings", func(string) bool { return true }, luvMaxBytes, func(Entrada) {})
	if err != nil {
		t.Fatalf("CA-881: Recorrer: %v", err)
	}
	if got := Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-881: cambiar un suelto no reparsea archivos de tarea: %d", got)
	}
	if len(lec.Avisos) == 0 {
		t.Fatalf("CA-881: un suelto distinto al archivado produce aviso en Recorrer")
	}

	// Comparar con lectura limpia tras Olvidar.
	conCache, _ := luvTomarSnap(root, []string{relA}, []string{ruta})
	Olvidar()
	limpio, _ := luvTomarSnap(root, []string{relA}, []string{ruta})
	luvCompararSnaps(t, "CA-881", "suelto distinto", conCache, limpio)
}

// CA-881 y P3: con HOOM_ARCHIVO_SIN_CACHE=1 cada llamada (Leer, Recorrer,
// Buscar, SoloArchivados) parsea todos los archivos de tarea y entrega el
// mismo resultado. Tambien verifica que dos raices distintas tienen caches y
// contadores independientes y que distintas escrituras de la misma raiz
// comparten cache y contador.
func TestCA881_SinCacheYRaicesIndependientes(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	root1 := luvRaiz(t)
	root2 := luvRaiz(t)
	Olvidar()

	arch1 := []string{".hoom/archivo/2025/a.jsonl", ".hoom/archivo/2026/b.jsonl", ".hoom/archivo/2026/c.jsonl"}
	rutas1 := []string{".hoom/findings/f1.json", ".hoom/verdicts/v1.json", ".hoom/reviews/r1.json"}
	for i, rel := range arch1 {
		luvEscribir(t, root1, rel, luvLineaValida(t, rutas1[i], []byte(fmt.Sprintf(`{"i":%d}`+"\n", i))))
	}
	luvEscribir(t, root2, ".hoom/archivo/2026/otro.jsonl", luvLineaValida(t, ".hoom/approvals/ap.json", []byte(`{"ok":true}`+"\n")))

	// Con cache activa: root1 parsea 3 una vez; escrituras distintas de root1
	// comparten cache y contador; leer root2 no mueve Parseados(root1).
	antes1 := Parseados(root1)
	antes2 := Parseados(root2)
	snapCache, _ := luvTomarSnap(root1, arch1, rutas1)
	if got := Parseados(root1) - antes1; got != 3 {
		t.Fatalf("CA-881: primera lectura de root1 parsea 3, fue %d", got)
	}
	if Parseados(root2) != antes2 {
		t.Fatalf("CA-881: leer root1 no mueve Parseados(root2)")
	}

	conPunto := root1 + string(filepath.Separator) + "."
	conPadre := root1 + string(filepath.Separator) + ".hoom" + string(filepath.Separator) + ".."
	if Parseados(conPunto) != Parseados(root1) || Parseados(conPadre) != Parseados(root1) {
		t.Fatalf("CA-881: Parseados compara raices por ruta absoluta limpia: %d vs %d vs %d",
			Parseados(root1), Parseados(conPunto), Parseados(conPadre))
	}
	antes1 = Parseados(root1)
	_ = Leer(conPunto)
	_ = Leer(conPadre)
	_ = Leer(root2)
	if got := Parseados(root1) - antes1; got != 0 {
		t.Fatalf("CA-881: releer root1 (con otra escritura) o root2 no reparsea root1: %d", got)
	}
	if got := Parseados(root2) - antes2; got != 1 {
		t.Fatalf("CA-881: primera lectura de root2 parsea 1, fue %d", got)
	}

	// Con HOOM_ARCHIVO_SIN_CACHE=1: cada llamada parsea todos (3).
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "1")
	for _, caso := range []struct {
		nombre string
		fn     func()
	}{
		{"Leer (1a)", func() { _ = Leer(root1) }},
		{"Leer (2a)", func() { _ = Leer(root1) }},
		{"Recorrer", func() {
			_, _ = Recorrer(root1, "findings", func(string) bool { return true }, luvMaxBytes, func(Entrada) {})
		}},
		{"Buscar", func() { _, _ = Buscar(root1, rutas1[0], luvMaxBytes) }},
		{"SoloArchivados", func() { _ = SoloArchivados(root1, "findings", luvMaxBytes) }},
	} {
		antes := Parseados(root1)
		caso.fn()
		if got := Parseados(root1) - antes; got != 3 {
			t.Fatalf("CA-881 (HOOM_ARCHIVO_SIN_CACHE=1, %s): esperaba 3 parseados, fue %d", caso.nombre, got)
		}
	}

	snapSinCache, _ := luvTomarSnap(root1, arch1, rutas1)
	luvCompararSnaps(t, "CA-881", "con cache vs HOOM_ARCHIVO_SIN_CACHE=1", snapCache, snapSinCache)
}

// CA-883: mutar in-place el Contenido de Entrada devuelto por Recorrer, Buscar
// y SoloArchivados, asi como Ilegibles, Avisos, Nombres, Rutas y DeArchivo, no
// altera ninguna lectura siguiente.
func TestCA883_MutarLoDevueltoNoContaminaLaCache(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	root := luvRaiz(t)
	Olvidar()

	const relArchivo = ".hoom/archivo/2026/inmutable.jsonl"
	const rutaSana = ".hoom/findings/sano.json"
	const rutaConflicto = ".hoom/findings/conflicto.json"
	const rutaVeredicto = ".hoom/verdicts/v1.json"

	paySano := []byte(`{"id":"sano","texto":"bytes-originales-intactos"}` + "\n")
	payArchConf := []byte(`{"id":"conflicto","texto":"version-archivada"}` + "\n")
	paySueltoConf := []byte(`{"id":"conflicto","texto":"version-suelta-distinta"}` + "\n")
	payVer := []byte(`{"id":"v1","status":"PASS"}` + "\n")

	var buf bytes.Buffer
	buf.Write(luvLineaValida(t, rutaSana, paySano))
	buf.Write(luvLineaValida(t, rutaConflicto, payArchConf))
	buf.Write(luvLineaValida(t, rutaVeredicto, payVer))
	buf.WriteString("{basura-ilegible\n")
	buf.Write(luvLineaDanada(t, ".hoom/reviews/roto.json", []byte(`{"id":"roto"}`)))
	luvEscribir(t, root, relArchivo, buf.Bytes())
	luvEscribir(t, root, rutaConflicto, paySueltoConf)

	archivos := []string{relArchivo}
	rutas := []string{rutaSana, rutaConflicto, rutaVeredicto, ".hoom/reviews/roto.json"}

	// Calentar la cache y capturar el estado original.
	original, err := luvTomarSnap(root, archivos, rutas)
	if err != nil {
		t.Fatal(err)
	}
	if len(original.Ilegibles) == 0 {
		t.Fatalf("CA-883 fixture: esperaba al menos una entrada en Ilegibles")
	}
	if len(original.RecorrerPkg["findings"].Lectura.Avisos) == 0 {
		t.Fatalf("CA-883 fixture: esperaba al menos un aviso por suelto distinto")
	}

	// Mutar IN-PLACE absolutamente todo lo que devuelven las APIs.
	antes := Parseados(root)
	a := Leer(root)
	if len(a.Ilegibles) == 0 {
		t.Fatalf("CA-883 fixture: a.Ilegibles vacio")
	}
	for i := range a.Ilegibles {
		a.Ilegibles[i] = "MUTADO-A-ILEGIBLES"
	}
	if ns := a.Nombres("findings"); len(ns) > 0 {
		ns[0] = "MUTADO-NOMBRE.json"
	}
	if rs := a.Rutas(); len(rs) > 0 {
		rs[0] = ".hoom/findings/MUTADO-RUTA.json"
	}
	if us := a.DeArchivo(relArchivo); len(us) > 0 {
		us[0] = Ubicado{Ref: "MUTADO-REF", Ruta: "MUTADO-RUTA"}
	}

	mutarBytes := func(b []byte) {
		for i := range b {
			b[i] ^= 0xff
		}
	}

	vioSanoRecorrer := false
	lec, err := Recorrer(root, "findings", func(string) bool { return true }, luvMaxBytes, func(e Entrada) {
		if e.Nombre == "sano.json" {
			vioSanoRecorrer = true
		}
		mutarBytes(e.Contenido)
	})
	if err != nil || !vioSanoRecorrer {
		t.Fatalf("CA-883: Recorrer encontro sano.json: vio=%v err=%v", vioSanoRecorrer, err)
	}
	for i := range lec.Ilegibles {
		lec.Ilegibles[i] = "MUTADO-LEC-ILEG"
	}
	for i := range lec.Avisos {
		lec.Avisos[i] = "MUTADO-LEC-AVISO"
	}

	lecM, err := a.Recorrer(root, "verdicts", func(string) bool { return true }, luvMaxBytes, func(e Entrada) {
		mutarBytes(e.Contenido)
	})
	if err != nil {
		t.Fatalf("CA-883: a.Recorrer verdicts: %v", err)
	}
	for i := range lecM.Ilegibles {
		lecM.Ilegibles[i] = "MUTADO-LECM-ILEG"
	}

	eb, ok := Buscar(root, rutaSana, luvMaxBytes)
	if !ok || eb.Err != nil || !bytes.Equal(eb.Contenido, paySano) {
		t.Fatalf("CA-883: Buscar sano antes de mutar: ok=%v err=%v got=%q", ok, eb.Err, eb.Contenido)
	}
	mutarBytes(eb.Contenido)

	solos := SoloArchivados(root, "verdicts", luvMaxBytes)
	if len(solos) == 0 {
		t.Fatalf("CA-883 fixture: SoloArchivados verdicts no vacio")
	}
	for i := range solos {
		mutarBytes(solos[i].Contenido)
	}

	// La siguiente lectura debe dar los bytes y mensajes originales, y 0 parseados.
	despues, err := luvTomarSnap(root, archivos, rutas)
	if err != nil {
		t.Fatal(err)
	}
	if got := Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-883: las lecturas cacheadas no debian reparsear: %d", got)
	}
	luvCompararSnaps(t, "CA-883", "despues de mutar slices devueltos", despues, original)
}

// CA-883: ocho goroutines leyendo la misma raiz (Leer, Recorrer, Buscar,
// SoloArchivados) mientras otra reescribe un archivo de tarea (renombre
// atomico y reescritura en el lugar del mismo tamano) pasan con -race y cada
// lectura ve un estado consistente (el de antes o el de despues).
func TestCA883_OchoLectoresYUnEscritorConcurrentes(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	const (
		relMut   = ".hoom/archivo/2026/mut.jsonl"
		relFijo  = ".hoom/archivo/2026/fijo.jsonl"
		rutaMut  = ".hoom/findings/conc.json"
		rutaFijo = ".hoom/verdicts/fijo.json"
	)
	payA := []byte(`{"id":"conc","estado":"estado-A-00000001"}` + "\n")
	payB := []byte(`{"id":"conc","estado":"estado-B-00000002"}` + "\n")
	payFijo := []byte(`{"id":"fijo","status":"PASS"}` + "\n")
	lineA := luvLineaValida(t, rutaMut, payA)
	lineB := luvLineaValida(t, rutaMut, payB)
	lineFijo := luvLineaValida(t, rutaFijo, payFijo)
	if len(lineA) != len(lineB) {
		t.Fatalf("fixture: lineA y lineB deben tener el mismo tamano (%d vs %d)", len(lineA), len(lineB))
	}

	modos := []struct {
		nombre  string
		inPlace bool
	}{
		{"renombre_atomico", false},
		{"reescritura_en_el_lugar", true},
	}

	for _, modo := range modos {
		t.Run(modo.nombre, func(t *testing.T) {
			root := luvRaiz(t)
			Olvidar()

			luvEscribir(t, root, relMut, lineA)
			luvEscribir(t, root, relFijo, lineFijo)
			pMut := filepath.Join(root, filepath.FromSlash(relMut))
			fiInit, err := os.Lstat(pMut)
			if err != nil {
				t.Fatal(err)
			}
			mtFijo := fiInit.ModTime()

			// Calentar cache.
			_ = Leer(root)

			var parar atomic.Bool
			errCh := make(chan error, 32)
			reportar := func(err error) {
				parar.Store(true)
				select {
				case errCh <- err:
				default:
				}
			}

			var lectoresMin atomic.Int64
			var wg sync.WaitGroup
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					quiere := func(string) bool { return true }
					iter := 0
					for !parar.Load() || iter < 5 {
						iter++
						a := Leer(root)
						if len(a.Ilegibles) != 0 {
							reportar(fmt.Errorf("lector %d: Ilegibles no vacio: %v", id, a.Ilegibles))
							return
						}
						if !a.Tiene("findings", "conc.json") || !a.Tiene("verdicts", "fijo.json") {
							reportar(fmt.Errorf("lector %d: faltan registros en Leer: %v", id, a.Rutas()))
							return
						}

						e, ok := Buscar(root, rutaMut, luvMaxBytes)
						if !ok || e.Err != nil || (!bytes.Equal(e.Contenido, payA) && !bytes.Equal(e.Contenido, payB)) {
							reportar(fmt.Errorf("lector %d: Buscar vio estado inconsistente: ok=%v err=%v got=%q", id, ok, e.Err, e.Contenido))
							return
						}
						// Mutar el slice devuelto bajo concurrencia.
						if len(e.Contenido) > 0 {
							e.Contenido[0] ^= 0xff
						}

						encontrado := 0
						lec, rerr := Recorrer(root, "findings", quiere, luvMaxBytes, func(ent Entrada) {
							if ent.Nombre != "conc.json" {
								return
							}
							encontrado++
							if ent.Err != nil || (!bytes.Equal(ent.Contenido, payA) && !bytes.Equal(ent.Contenido, payB)) {
								reportar(fmt.Errorf("lector %d: Recorrer vio estado inconsistente: err=%v got=%q", id, ent.Err, ent.Contenido))
								return
							}
							if len(ent.Contenido) > 0 {
								ent.Contenido[0] ^= 0xff
							}
						})
						if rerr != nil || len(lec.Ilegibles) != 0 || encontrado != 1 {
							reportar(fmt.Errorf("lector %d: Recorrer fallo: err=%v ileg=%v encontrado=%d", id, rerr, lec.Ilegibles, encontrado))
							return
						}

						solos := SoloArchivados(root, "verdicts", luvMaxBytes)
						if len(solos) != 1 || solos[0].Err != nil || !bytes.Equal(solos[0].Contenido, payFijo) {
							reportar(fmt.Errorf("lector %d: SoloArchivados verdicts inconsistente: %+v", id, solos))
							return
						}
						if len(solos[0].Contenido) > 0 {
							solos[0].Contenido[0] ^= 0xff
						}
						lectoresMin.Add(1)
					}
				}(g)
			}

			// Escritor concurrente: alterna A y B 60 veces y termina en B.
			const vueltas = 60
			tmpPath := filepath.Join(root, ".hoom", "luv-tmp-rename")
			for i := 0; i < vueltas && !parar.Load(); i++ {
				linea := lineA
				if i%2 == 1 {
					linea = lineB
				}
				if modo.inPlace {
					f, err := os.OpenFile(pMut, os.O_WRONLY, 0)
					if err != nil {
						reportar(fmt.Errorf("escritor OpenFile: %w", err))
						break
					}
					n, werr := f.WriteAt(linea, 0)
					cerr := f.Close()
					if werr != nil || n != len(linea) || cerr != nil {
						reportar(fmt.Errorf("escritor WriteAt: n=%d werr=%v cerr=%v", n, werr, cerr))
						break
					}
					if err := os.Chtimes(pMut, mtFijo, mtFijo); err != nil {
						reportar(fmt.Errorf("escritor Chtimes: %w", err))
						break
					}
				} else {
					if err := os.WriteFile(tmpPath, linea, 0o644); err != nil {
						reportar(fmt.Errorf("escritor WriteFile tmp: %w", err))
						break
					}
					if err := os.Rename(tmpPath, pMut); err != nil {
						reportar(fmt.Errorf("escritor Rename: %w", err))
						break
					}
				}
			}

			parar.Store(true)
			wg.Wait()

			select {
			case err := <-errCh:
				t.Fatalf("CA-883 (%s): %v", modo.nombre, err)
			default:
			}
			if lectoresMin.Load() < 40 {
				t.Fatalf("CA-883 (%s): fixture: las 8 goroutines leyeron demasiado poco (%d)", modo.nombre, lectoresMin.Load())
			}

			// Tras terminar el escritor en lineB (vueltas=60, ultima iteracion i=59 impar -> lineB),
			// la lectura final debe ver exactamente payB.
			e, ok := Buscar(root, rutaMut, luvMaxBytes)
			if !ok || e.Err != nil || !bytes.Equal(e.Contenido, payB) {
				t.Fatalf("CA-883 (%s): tras terminar el escritor en B, Buscar debe ver B: ok=%v err=%v got=%q",
					modo.nombre, ok, e.Err, e.Contenido)
			}
		})
	}
}
