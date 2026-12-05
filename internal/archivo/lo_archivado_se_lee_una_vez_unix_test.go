//go:build !windows

// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee-una-vez.md
// (CA-881 y caso limite en Unix): sustituir un archivo de tarea ya cacheado
// por un enlace simbolico, por una FIFO o por un directorio (y volverlo a
// archivo regular) produce exactamente lo mismo que despues de archivo.Olvidar(),
// no se cuelga ante una FIFO y no reparsea entradas no regulares.
//
// Escritos desde el spec, sin leer la implementacion. Todo identificador
// privado lleva el prefijo luv.
package archivo

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func luvTomarSnapConTope(t *testing.T, ca, caso, root string, archivos, rutas []string) luvSnap {
	t.Helper()
	type res struct {
		snap luvSnap
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := luvTomarSnap(root, archivos, rutas)
		ch <- res{snap: s, err: err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("%s (%s): %v", ca, caso, r.err)
		}
		return r.snap
	case <-time.After(5 * time.Second):
		t.Fatalf("%s (%s): la lectura se colgo (mas de 5s)", ca, caso)
		return luvSnap{}
	}
}

// CA-881 (Unix): sustituir un archivo de tarea cacheado por un enlace
// simbolico a un archivo valido de otro directorio, por una FIFO o por un
// directorio se trata igual que en una lectura limpia tras Olvidar, sin
// colgarse y sin incrementar Parseados. Al restaurarlo a archivo regular,
// vuelve a parsearse (+1).
func TestCA881_UnixSustituirCacheadoPorEnlaceFIFOYDirectorio(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	const (
		relMut    = ".hoom/archivo/2026/victima.jsonl"
		relSano   = ".hoom/archivo/2026/sano.jsonl"
		rutaVic   = ".hoom/findings/vic.json"
		rutaAjeno = ".hoom/findings/ajeno.json"
		rutaSano  = ".hoom/verdicts/sano.json"
	)
	archivos := []string{relMut, relSano}
	rutas := []string{rutaVic, rutaAjeno, rutaSano}

	lineVic := luvLineaValida(t, rutaVic, []byte(`{"id":"vic","v":"1"}`+"\n"))
	lineVic2 := luvLineaValida(t, rutaVic, []byte(`{"id":"vic","v":"2"}`+"\n"))
	lineAjeno := luvLineaValida(t, rutaAjeno, []byte(`{"id":"ajeno","v":"externo"}`+"\n"))
	lineSano := luvLineaValida(t, rutaSano, []byte(`{"id":"sano","status":"PASS"}`+"\n"))

	externo := filepath.Join(luvRaiz(t), "ajeno.jsonl")
	if err := os.WriteFile(externo, lineAjeno, 0o644); err != nil {
		t.Fatal(err)
	}

	casos := []struct {
		nombre    string
		sustituir func(t *testing.T, p string)
	}{
		{
			nombre: "enlace_simbolico",
			sustituir: func(t *testing.T, p string) {
				if err := os.Symlink(externo, p); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			nombre: "fifo",
			sustituir: func(t *testing.T, p string) {
				if err := syscall.Mkfifo(p, 0o644); err != nil {
					t.Skipf("sin mkfifo en este sistema: %v", err)
				}
			},
		},
		{
			nombre: "directorio",
			sustituir: func(t *testing.T, p string) {
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatal(err)
				}
				// Aunque haya un .jsonl dentro del directorio, no cuenta como archivo de tarea.
				if err := os.WriteFile(filepath.Join(p, "dentro.jsonl"), lineAjeno, 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			root := luvRaiz(t)
			Olvidar()

			luvEscribir(t, root, relMut, lineVic)
			luvEscribir(t, root, relSano, lineSano)

			antes := Parseados(root)
			initSnap := luvTomarSnapConTope(t, "CA-881", c.nombre+" inicial", root, archivos, rutas)
			if got := Parseados(root) - antes; got != 2 {
				t.Fatalf("CA-881 (%s): primera lectura parsea 2, fue %d", c.nombre, got)
			}
			if !initSnap.Tiene[rutaVic] {
				t.Fatalf("CA-881 (%s): fixture: victima estaba presente antes de sustituir", c.nombre)
			}

			// Sustituir el archivo cacheado en el mismo path.
			p := filepath.Join(root, filepath.FromSlash(relMut))
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			c.sustituir(t, p)

			antes = Parseados(root)
			conCache := luvTomarSnapConTope(t, "CA-881", c.nombre+" cache", root, archivos, rutas)
			if got := Parseados(root) - antes; got != 0 {
				t.Fatalf("CA-881 (%s): sustituir por no-regular no debe incrementar Parseados, subio %d", c.nombre, got)
			}
			if conCache.Tiene[rutaVic] {
				t.Fatalf("CA-881 (%s): el registro del archivo sustituido no debe seguir visible desde cache", c.nombre)
			}
			if conCache.Tiene[rutaAjeno] {
				t.Fatalf("CA-881 (%s): el contenido del enlace/directorio no debe leerse", c.nombre)
			}

			// Comparar contra lectura limpia tras Olvidar (en otra lectura sobre la misma raiz).
			// Primero volver a regular despues de verificar con Olvidar en el mismo estado:
			// guardamos la comprobacion de recuperacion probando en un segundo ciclo
			// con cache viva desde el reemplazo.
			Olvidar()
			limpio := luvTomarSnapConTope(t, "CA-881", c.nombre+" limpio", root, archivos, rutas)
			luvCompararSnaps(t, "CA-881", c.nombre, conCache, limpio)

			// Volver a archivo regular con otro contenido: debe parsearse (+1) y verse.
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
			luvEscribir(t, root, relMut, lineVic2)
			antes = Parseados(root)
			restaurado := luvTomarSnapConTope(t, "CA-881", c.nombre+" restaurado", root, archivos, rutas)
			if got := Parseados(root) - antes; got != 1 {
				t.Fatalf("CA-881 (%s): al volver a archivo regular debe parsear 1 archivo, fue %d", c.nombre, got)
			}
			if !restaurado.Tiene[rutaVic] || restaurado.Buscar[rutaVic].Entrada.Contenido != `{"id":"vic","v":"2"}`+"\n" {
				t.Fatalf("CA-881 (%s): tras restaurar se lee la version nueva: %+v", c.nombre, restaurado.Buscar[rutaVic])
			}
			Olvidar()
			restauradoLimpio := luvTomarSnapConTope(t, "CA-881", c.nombre+" restaurado limpio", root, archivos, rutas)
			luvCompararSnaps(t, "CA-881", c.nombre+" restaurado", restaurado, restauradoLimpio)
		})
	}
}

// CA-881 (Unix, hostil): sustituir la carpeta .hoom/archivo/<AAAA> ya cacheada
// por un enlace simbolico a otro directorio deja de devolver lo cacheado, no
// sigue el enlace y coincide con una lectura limpia tras Olvidar.
func TestCA881_UnixCarpetaAnioSustituidaPorEnlace(t *testing.T) {
	t.Setenv("HOOM_ARCHIVO_SIN_CACHE", "")
	const (
		relLocal  = ".hoom/archivo/2026/local.jsonl"
		rutaLocal = ".hoom/findings/loc.json"
		rutaAjeno = ".hoom/findings/ajeno.json"
	)
	archivos := []string{relLocal}
	rutas := []string{rutaLocal, rutaAjeno}

	root := luvRaiz(t)
	Olvidar()
	luvEscribir(t, root, relLocal, luvLineaValida(t, rutaLocal, []byte(`{"id":"loc"}`+"\n")))

	antes := Parseados(root)
	s0 := luvTomarSnapConTope(t, "CA-881", "carpeta anio inicial", root, archivos, rutas)
	if got := Parseados(root) - antes; got != 1 || !s0.Tiene[rutaLocal] {
		t.Fatalf("CA-881: lectura inicial parsea 1 y ve loc: delta=%d tiene=%v", got, s0.Tiene[rutaLocal])
	}

	otroDir := luvRaiz(t)
	if err := os.WriteFile(filepath.Join(otroDir, "local.jsonl"), luvLineaValida(t, rutaAjeno, []byte(`{"id":"ajeno"}`+"\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	dirAnio := filepath.Join(root, ".hoom", "archivo", "2026")
	if err := os.RemoveAll(dirAnio); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otroDir, dirAnio); err != nil {
		t.Fatal(err)
	}

	antes = Parseados(root)
	conCache := luvTomarSnapConTope(t, "CA-881", "carpeta anio enlazada cache", root, archivos, rutas)
	if got := Parseados(root) - antes; got != 0 {
		t.Fatalf("CA-881: carpeta de anio enlazada no se parsea: delta=%d", got)
	}
	if conCache.Tiene[rutaLocal] || conCache.Tiene[rutaAjeno] {
		t.Fatalf("CA-881: ni lo cacheado ni el destino del enlace se leen: %+v", conCache.Tiene)
	}

	Olvidar()
	limpio := luvTomarSnapConTope(t, "CA-881", "carpeta anio enlazada limpio", root, archivos, rutas)
	luvCompararSnaps(t, "CA-881", "carpeta anio enlazada", conCache, limpio)
}
