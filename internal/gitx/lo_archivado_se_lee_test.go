// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre gitx
// (CA-845): ".hoom/archivo/ entra en las exclusiones que hoy tienen las
// cuatro carpetas: no cambia la huella del cambio, no entra en el diff de la
// review ni en las lineas de producto o pruebas, y suma al tamano hoom del
// veredicto".
//
// Lo que se mira, con las mismas lecturas que ya prueban la exclusion de
// .hoom/verdicts/ y .hoom/findings/ (identity_test.go, evidencia_de_la_review
// _test.go, riesgo_efectivo_y_tamano_test.go):
//
//   - la huella: Snapshot(...).ChangeFingerprint, HuellaConTope y
//     ChangedFiles, con el archivo de tarea agregado, cambiado o borrado, sin
//     commitear y commiteado; tambien con el proyecto en un subdirectorio;
//   - el diff de la review: CandidatePatch (el parche de la evidencia),
//     CambiosEntre (la medida del rango) y CambioSinCommitear (la guarda de
//     arbol sucio);
//   - el tamano: LineasDelCambio SI trae el archivo de tarea (las lineas de
//     .hoom/ no se excluyen del tamano), y el clasificador lo cuenta en hoom,
//     nunca en producto ni en pruebas.
//
// Escritos desde el spec y las firmas publicas que ya usan los tests de este
// paquete, sin leer la implementacion. Todo identificador lleva el prefijo
// lax.
package gitx

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/riesgo"
)

// laxLinea es un registro de un archivo de tarea, con las tres claves en el
// orden del contrato.
type laxLinea struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// laxRegistros arma el contenido de un archivo de tarea con n registros
// validos (hallazgos con su texto y su sha256), una linea por registro
// terminada en "\n". marca distingue un archivo de otro.
func laxRegistros(t *testing.T, marca string, n int) string {
	t.Helper()
	var b strings.Builder
	for i := 0; i < n; i++ {
		texto := `{"id":"20261101T00000` + string(rune('0'+i%10)) + `_` + marca + `","severity":"low","desc":"` + marca + `"}` + "\n"
		sum := sha256.Sum256([]byte(texto))
		raw, err := json.Marshal(laxLinea{
			Ruta:   ".hoom/findings/20261101T00000" + string(rune('0'+i%10)) + "_" + marca + ".json",
			SHA256: hex.EncodeToString(sum[:]),
			Texto:  texto,
		})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return b.String()
}

const (
	laxPrevia = ".hoom/archivo/2026/previa.jsonl" // en la base: se cambia
	laxBorrar = ".hoom/archivo/2026/borrar.jsonl" // en la base: se borra
	laxNueva  = ".hoom/archivo/2026/nueva.jsonl"  // la agrega la rama
)

// laxEsArchivo dice si la ruta esta bajo .hoom/archivo/ (en la raiz del
// proyecto o en un subdirectorio del repo).
func laxEsArchivo(ruta string) bool {
	return strings.HasPrefix(ruta, ".hoom/archivo/") || strings.Contains(ruta, "/.hoom/archivo/")
}

// laxRepo arma main con codigo y dos archivos de tarea commiteados, y una
// rama "tarea" con un commit de codigo (el cambio que se mide). Devuelve el
// repo y el merge-base.
func laxRepo(t *testing.T) (dir, mb string) {
	t.Helper()
	idAislarGit(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dfGit(t, dir, "init", "-b", "main")
	dfGit(t, dir, "config", "user.email", "test@hoom.dev")
	dfGit(t, dir, "config", "user.name", "hoom test")
	write(t, dir, "hoom.yaml", "schema: hoom/v1\nproject: demo\n")
	write(t, dir, "app.go", "package app\n")
	write(t, dir, laxPrevia, laxRegistros(t, "aaaaaa", 3))
	write(t, dir, laxBorrar, laxRegistros(t, "bbbbbb", 4))
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "base con dos archivos de tarea")
	mb = dfGit(t, dir, "rev-parse", "HEAD")
	dfGit(t, dir, "checkout", "-q", "-b", "tarea")
	write(t, dir, "app.go", "package app\n\nfunc Precio() int { return 1 }\n")
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "el codigo de la tarea")
	return dir, mb
}

// laxOperacion es agregar, cambiar o borrar un archivo de tarea.
type laxOperacion struct {
	nombre string
	ruta   string
	hacer  func(t *testing.T, dir string)
}

func laxOperaciones() []laxOperacion {
	return []laxOperacion{
		{"agregar", laxNueva, func(t *testing.T, dir string) {
			write(t, dir, laxNueva, laxRegistros(t, "cccccc", 5))
		}},
		{"cambiar", laxPrevia, func(t *testing.T, dir string) {
			write(t, dir, laxPrevia, laxRegistros(t, "aaaaaa", 3)+laxRegistros(t, "dddddd", 2))
		}},
		{"borrar", laxBorrar, func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, laxBorrar)); err != nil {
				t.Fatal(err)
			}
		}},
	}
}

// laxSinArchivoEnChanged exige que ChangedFiles no traiga nada de
// .hoom/archivo/.
func laxSinArchivoEnChanged(t *testing.T, caso string, files []string) {
	t.Helper()
	for _, f := range files {
		if laxEsArchivo(f) {
			t.Fatalf("CA-845: %s: %s no es parte del candidato (ChangedFiles): %q", caso, f, files)
		}
	}
}

// CA-845: agregar, cambiar o borrar un archivo de tarea, sin commitear y
// commiteado, no mueve la huella del cambio (Snapshot y HuellaConTope) ni
// entra en ChangedFiles. Control: el codigo si la mueve.
func TestCA845_ArchivoDeTareaNoCambiaLaHuella(t *testing.T) {
	for _, op := range laxOperaciones() {
		t.Run(op.nombre, func(t *testing.T) {
			dir, _ := laxRepo(t)
			s0 := Snapshot(dir, "main")
			h0 := s0.ChangeFingerprint
			if h0 == "" {
				t.Fatal("CA-845: fixture: la huella del cambio no es vacia")
			}
			hc0, err := HuellaConTope(dir, 30*time.Second)
			if err != nil || hc0 != h0 {
				t.Fatalf("CA-845: fixture: HuellaConTope es la huella de Snapshot: %q %q %v", hc0, h0, err)
			}

			op.hacer(t, dir)
			s := Snapshot(dir, "main")
			if s.ChangeFingerprint != h0 {
				t.Fatalf("CA-845: %s %s SIN commitear no mueve la huella: %s -> %s", op.nombre, op.ruta, h0, s.ChangeFingerprint)
			}
			if h, err := HuellaConTope(dir, 30*time.Second); err != nil || h != h0 {
				t.Fatalf("CA-845: %s %s SIN commitear no mueve HuellaConTope: %s -> %s (%v)", op.nombre, op.ruta, h0, h, err)
			}
			laxSinArchivoEnChanged(t, op.nombre+" sin commitear", s.ChangedFiles)

			dfGit(t, dir, "add", "-A")
			dfGit(t, dir, "commit", "-q", "-m", op.nombre+" un archivo de tarea")
			s = Snapshot(dir, "main")
			if s.ChangeFingerprint != h0 {
				t.Fatalf("CA-845: %s %s commiteado no mueve la huella: %s -> %s", op.nombre, op.ruta, h0, s.ChangeFingerprint)
			}
			if h, err := HuellaConTope(dir, 30*time.Second); err != nil || h != h0 {
				t.Fatalf("CA-845: %s %s commiteado no mueve HuellaConTope: %s -> %s (%v)", op.nombre, op.ruta, h0, h, err)
			}
			laxSinArchivoEnChanged(t, op.nombre+" commiteado", s.ChangedFiles)

			// control: el codigo SI mueve la huella (el test no es ciego)
			write(t, dir, "nuevo.go", "package app\n")
			if h := Snapshot(dir, "main").ChangeFingerprint; h == h0 {
				t.Fatalf("CA-845: un archivo de codigo nuevo mueve la huella (el test veria cualquier cosa)")
			}
		})
	}
}

// CA-845 (caso hostil): las tres operaciones juntas, y despues de nuevo
// sin commitear sobre lo commiteado, tampoco mueven la huella.
func TestCA845_LasTresOperacionesJuntasNoCambianLaHuella(t *testing.T) {
	dir, _ := laxRepo(t)
	h0 := Snapshot(dir, "main").ChangeFingerprint
	for _, op := range laxOperaciones() {
		op.hacer(t, dir)
	}
	if s := Snapshot(dir, "main"); s.ChangeFingerprint != h0 {
		t.Fatalf("CA-845: agregar, cambiar y borrar archivos de tarea a la vez no mueve la huella: %s -> %s", h0, s.ChangeFingerprint)
	}
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "las tres")
	write(t, dir, laxNueva, laxRegistros(t, "cccccc", 5)+laxRegistros(t, "eeeeee", 1))
	s := Snapshot(dir, "main")
	if s.ChangeFingerprint != h0 {
		t.Fatalf("CA-845: cambiar sin commitear un archivo de tarea ya commiteado no mueve la huella: %s -> %s", h0, s.ChangeFingerprint)
	}
	laxSinArchivoEnChanged(t, "las tres", s.ChangedFiles)
}

// CA-845: con el proyecto (hoom.yaml) en un subdirectorio del repo, el
// archivo de tarea de <sub>/.hoom/archivo/ tampoco mueve la huella, como hoy
// <sub>/.hoom/verdicts/.
func TestCA845_ArchivoDeTareaEnUnSubdirectorioNoCambiaLaHuella(t *testing.T) {
	idAislarGit(t)
	repo := t.TempDir()
	git(t, repo, "init", "-b", "main")
	git(t, repo, "config", "user.email", "test@hoom.dev")
	git(t, repo, "config", "user.name", "hoom test")
	sub := filepath.Join(repo, "electronic_invoices")
	write(t, sub, "hoom.yaml", "schema: hoom/v1\nproject: dte\n")
	write(t, sub, "app/Services/CustomerService.php", "<?php\nclass CustomerService {}\n")
	write(t, sub, laxPrevia, laxRegistros(t, "aaaaaa", 2))
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-m", "inicial")
	h0 := Snapshot(sub, "main").ChangeFingerprint
	write(t, sub, laxNueva, laxRegistros(t, "cccccc", 2))
	write(t, sub, laxPrevia, laxRegistros(t, "aaaaaa", 2)+laxRegistros(t, "dddddd", 1))
	s := Snapshot(sub, "main")
	if s.ChangeFingerprint != h0 {
		t.Fatalf("CA-845: en un subdirectorio, el archivo de tarea no mueve la huella: %s -> %s", h0, s.ChangeFingerprint)
	}
	laxSinArchivoEnChanged(t, "subdirectorio", s.ChangedFiles)
	write(t, sub, "app/Services/CustomerService.php", "<?php\nclass CustomerService { public $v = 2; }\n")
	if h := Snapshot(sub, "main").ChangeFingerprint; h == h0 {
		t.Fatal("CA-845: control: el codigo del subdirectorio mueve la huella")
	}
}

// CA-845: una rama que agrega, cambia y borra archivos de tarea (y cambia
// codigo): CambiosEntre (la medida del rango) y CandidatePatch (el parche de
// la evidencia de la review) no traen nada de .hoom/archivo/, y si el codigo.
func TestCA845_ElParcheYElRangoNoTraenElArchivoDeTarea(t *testing.T) {
	dir, mb := laxRepo(t)
	for _, op := range laxOperaciones() {
		op.hacer(t, dir)
	}
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "la rama toca los archivos de tarea")
	head := dfGit(t, dir, "rev-parse", "HEAD")

	files, ins, del, err := CambiosEntre(dir, mb, head)
	if err != nil {
		t.Fatalf("CA-845: CambiosEntre: %v", err)
	}
	for _, f := range files {
		if laxEsArchivo(f) {
			t.Fatalf("CA-845: la medida del rango (CambiosEntre) no trae el archivo de tarea %s: %q", f, files)
		}
	}
	if len(files) != 1 || files[0] != "app.go" || ins != 2 || del != 0 {
		t.Fatalf("CA-845: la medida del rango es solo el codigo (app.go +2/-0): %q +%d/-%d", files, ins, del)
	}

	var buf bytes.Buffer
	over, err := CandidatePatch(dir, "main", &buf, 16<<20)
	if err != nil || over {
		t.Fatalf("CA-845: CandidatePatch arma el parche: over %v, %v", over, err)
	}
	parche := buf.String()
	for _, op := range laxOperaciones() {
		if edrEnParche(parche, op.ruta) || strings.Contains(parche, op.ruta) {
			t.Fatalf("CA-845: el parche de la evidencia no trae %s (%s):\n%s", op.ruta, op.nombre, parche)
		}
	}
	if strings.Contains(parche, ".hoom/archivo") || strings.Contains(parche, `"ruta":".hoom/findings/`) {
		t.Fatalf("CA-845: nada de .hoom/archivo/ va en el parche de la review:\n%s", parche)
	}
	if !edrEnParche(parche, "app.go") || !strings.Contains(parche, "+func Precio() int { return 1 }") {
		t.Fatalf("CA-845: control: el parche trae el codigo:\n%s", parche)
	}
}

// CA-845: con SOLO un archivo de tarea sin commitear (editado, borrado o
// nuevo sin rastrear), el arbol esta limpio para la review:
// CambioSinCommitear da "" y CandidatePatch no se niega por arbol sucio. El
// parche es el mismo, byte a byte, que con el arbol limpio.
func TestCA845_ElArchivoDeTareaSinCommitearNoEnsuciaElArbol(t *testing.T) {
	dir, _ := laxRepo(t)
	var limpio bytes.Buffer
	if _, err := CandidatePatch(dir, "main", &limpio, 16<<20); err != nil {
		t.Fatalf("CA-845: fixture: CandidatePatch con el arbol limpio: %v", err)
	}
	for _, op := range laxOperaciones() {
		op.hacer(t, dir)
		got, err := CambioSinCommitear(dir)
		if err != nil || got != "" {
			t.Fatalf("CA-845: %s %s sin commitear no ensucia el arbol: CambioSinCommitear nombro %q (%v)", op.nombre, op.ruta, got, err)
		}
		var buf bytes.Buffer
		_, perr := CandidatePatch(dir, "main", &buf, 16<<20)
		var sucio ArbolSucio
		if errors.As(perr, &sucio) || perr != nil {
			t.Fatalf("CA-845: %s %s sin commitear: el parche no se niega por arbol sucio: %v", op.nombre, op.ruta, perr)
		}
		if !bytes.Equal(buf.Bytes(), limpio.Bytes()) {
			t.Fatalf("CA-845: %s %s sin commitear: el parche es el del arbol limpio:\n--- limpio ---\n%s\n--- con el archivo ---\n%s",
				op.nombre, op.ruta, limpio.String(), buf.String())
		}
	}
	// control: un .go sin rastrear si ensucia
	write(t, dir, "suelto.go", "package app\n")
	if got, err := CambioSinCommitear(dir); err != nil || !edrNombra(got, "suelto.go") {
		t.Fatalf("CA-845: control: un .go sin rastrear ensucia el arbol: %q, %v", got, err)
	}
}

// CA-845: el tamano hoom SI suma el archivo de tarea. LineasDelCambio trae
// cada archivo de tarea agregado, cambiado o borrado con sus lineas, y el
// clasificador las cuenta en hoom: producto y pruebas quedan iguales que sin
// el archivo de tarea.
func TestCA845_ElArchivoDeTareaSumaAlTamanoHoomYNoAProductoNiPruebas(t *testing.T) {
	c := riesgo.Clasificador{Rutas: riesgo.RutasBase(), Pruebas: []string{".hoom/**", "**/*_test.go"}}
	for _, op := range laxOperaciones() {
		t.Run(op.nombre, func(t *testing.T) {
			dir, _ := laxRepo(t)
			write(t, dir, "app_test.go", "package app\n\n// CA-1\n")
			dfGit(t, dir, "add", "-A")
			dfGit(t, dir, "commit", "-q", "-m", "una prueba")
			sin, err := LineasDelCambio(dir, "main")
			if err != nil {
				t.Fatalf("CA-845: LineasDelCambio: %v", err)
			}
			t0 := c.Medir(sin)
			if t0.Producto == 0 || t0.Pruebas == 0 {
				t.Fatalf("CA-845: fixture: la tarea tiene producto y pruebas: %+v (%v)", t0, sin)
			}
			for f := range sin {
				if laxEsArchivo(f) {
					t.Fatalf("CA-845: fixture: sin tocar el archivo de tarea, no esta en el cambio: %v", sin)
				}
			}
			quiero := map[string]int{"agregar": 5, "cambiar": 2, "borrar": 4}[op.nombre]

			for _, commitear := range []bool{false, true} {
				if !commitear {
					op.hacer(t, dir)
				} else {
					dfGit(t, dir, "add", "-A")
					dfGit(t, dir, "commit", "-q", "-m", op.nombre)
				}
				con, err := LineasDelCambio(dir, "main")
				if err != nil {
					t.Fatalf("CA-845: LineasDelCambio: %v", err)
				}
				if n, ok := con[op.ruta]; !ok || n != quiero {
					t.Fatalf("CA-845: %s %s (commiteado %v): el archivo de tarea esta en el cambio con %d lineas: %v",
						op.nombre, op.ruta, commitear, quiero, con)
				}
				tam := c.Medir(con)
				if tam.Producto != t0.Producto || tam.Pruebas != t0.Pruebas {
					t.Fatalf("CA-845: %s %s (commiteado %v): no suma a producto ni a pruebas: sin %+v, con %+v",
						op.nombre, op.ruta, commitear, t0, tam)
				}
				if tam.Hoom != t0.Hoom+quiero {
					t.Fatalf("CA-845: %s %s (commiteado %v): suma %d al tamano hoom: sin %+v, con %+v",
						op.nombre, op.ruta, commitear, quiero, t0, tam)
				}
			}
		})
	}
}

// CA-845: lo que este bajo .hoom/archivo/ con un nombre que no es de archivo
// de tarea (en la raiz de archivo/, en una carpeta que no es de cuatro
// digitos, con otra extension o en una subcarpeta) tampoco mueve la huella
// ni entra en el parche: la exclusion es de .hoom/archivo/, no solo de los
// nombres que se leen.
func TestCA845_NombresFueraDeFormaBajoArchivoTambienQuedanFuera(t *testing.T) {
	fuera := []string{
		".hoom/archivo/x.jsonl",
		".hoom/archivo/26/x.jsonl",
		".hoom/archivo/2026/x.json",
		".hoom/archivo/2026/sub/x.jsonl",
		".hoom/archivo/2026/Mayus.jsonl",
		".hoom/archivo/LEEME.txt",
	}
	dir, mb := laxRepo(t)
	h0 := Snapshot(dir, "main").ChangeFingerprint
	for _, f := range fuera {
		write(t, dir, f, laxRegistros(t, "ffffff", 1))
	}
	s := Snapshot(dir, "main")
	if s.ChangeFingerprint != h0 {
		t.Fatalf("CA-845: lo que esta bajo .hoom/archivo/ no mueve la huella, aun con un nombre fuera de forma: %s -> %s", h0, s.ChangeFingerprint)
	}
	laxSinArchivoEnChanged(t, "fuera de forma", s.ChangedFiles)
	if got, err := CambioSinCommitear(dir); err != nil || got != "" {
		t.Fatalf("CA-845: fuera de forma bajo .hoom/archivo/ no ensucia el arbol: %q, %v", got, err)
	}
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "fuera de forma")
	head := dfGit(t, dir, "rev-parse", "HEAD")
	files, _, _, err := CambiosEntre(dir, mb, head)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if laxEsArchivo(f) {
			t.Fatalf("CA-845: CambiosEntre no trae %s: %q", f, files)
		}
	}
	var buf bytes.Buffer
	if _, err := CandidatePatch(dir, "main", &buf, 16<<20); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), ".hoom/archivo") {
		t.Fatalf("CA-845: el parche no trae nada de .hoom/archivo/:\n%s", buf.String())
	}
	if h := Snapshot(dir, "main").ChangeFingerprint; h != h0 {
		t.Fatalf("CA-845: commiteados tampoco mueven la huella: %s -> %s", h0, h)
	}
}

// CA-845 (guarda): la exclusion es de .hoom/archivo/ y no se come a sus
// vecinos: .hoom/archivo-viejo/x.jsonl, .hoom/otra/archivo/x.jsonl y
// archivo/2026/x.jsonl en la raiz si mueven la huella y van en el parche.
func TestCA845_LosVecinosDeArchivoSiEntran(t *testing.T) {
	for _, vecino := range []string{".hoom/archivo-viejo/x.jsonl", ".hoom/otra/archivo/2026/x.jsonl", "archivo/2026/x.jsonl"} {
		dir, _ := laxRepo(t)
		h0 := Snapshot(dir, "main").ChangeFingerprint
		write(t, dir, vecino, "VECINO\n")
		dfGit(t, dir, "add", "-A")
		dfGit(t, dir, "commit", "-q", "-m", "vecino")
		if h := Snapshot(dir, "main").ChangeFingerprint; h == h0 {
			t.Fatalf("CA-845: %s no es .hoom/archivo/: mueve la huella", vecino)
		}
		var buf bytes.Buffer
		if _, err := CandidatePatch(dir, "main", &buf, 16<<20); err != nil {
			t.Fatal(err)
		}
		if !edrEnParche(buf.String(), vecino) {
			t.Fatalf("CA-845: %s no es .hoom/archivo/: va en el parche:\n%s", vecino, buf.String())
		}
	}
}

// ---------------------------------------------------------------------------
// CA-845, enmienda 1 (spec re-firmada): "la huella cuenta .hoom/approvals/;
// una aprobacion solo archivada cuenta como suelta" y "cuenta en la huella
// como su archivo suelto, asi que archivarla deja la huella igual". Con sus
// bytes: el registro es el archivo byte a byte.
// ---------------------------------------------------------------------------

// laxRutaAprob es la ruta suelta de la aprobacion de los casos de la
// enmienda.
const laxRutaAprob = ".hoom/approvals/laxspec_0123abcd.json"

// laxAprobacion es el texto de una aprobacion; version cambia sus bytes.
func laxAprobacion(version string) string {
	return `{"spec":".hoom/specs/laxspec.md","sha256":"` + strings.Repeat(version[:1], 64) +
		`","approved_by":"Ana Ñandú <ana@hoom.dev>","approved_at":"2026-12-03T10:00:0` + version[:1] + `Z"}` + "\n"
}

// laxLineaDe es la linea de un archivo de tarea para el registro de ruta con
// ese texto (sha256 bien calculado), terminada en "\n".
func laxLineaDe(t *testing.T, ruta, texto string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(texto))
	raw, err := json.Marshal(laxLinea{Ruta: ruta, SHA256: hex.EncodeToString(sum[:]), Texto: texto})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

// laxHuellas devuelve la huella de Snapshot y exige que HuellaConTope de lo
// mismo.
func laxHuellas(t *testing.T, caso, dir string) string {
	t.Helper()
	h := Snapshot(dir, "main").ChangeFingerprint
	hc, err := HuellaConTope(dir, 30*time.Second)
	if err != nil || hc != h {
		t.Fatalf("CA-845: %s: HuellaConTope es la huella de Snapshot: %q %q (%v)", caso, hc, h, err)
	}
	return h
}

func laxQuitar(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// CA-845 (enmienda 1, a): mover una aprobacion de .hoom/approvals/ a un
// archivo de tarea deja la huella igual, en el arbol de trabajo y commiteado.
// Con la aprobacion commiteada en la rama, en la base, o solo en el arbol de
// trabajo. El archivo de tarea lleva tambien hallazgos (que no cuentan) y,
// en el paso intermedio, conviven la suelta y la archivada con los mismos
// bytes (cuenta una vez).
func TestCA845_MoverUnaAprobacionAUnArchivoDeTareaDejaLaHuellaIgual(t *testing.T) {
	texto := laxAprobacion("1")
	contenido := laxRegistros(t, "aaaaab", 2) + laxLineaDe(t, laxRutaAprob, texto) + laxRegistros(t, "bbbbbc", 1)
	for _, donde := range []string{"en la rama", "en la base", "sin commitear"} {
		t.Run(donde, func(t *testing.T) {
			dir, _ := laxRepo(t)
			h0 := laxHuellas(t, donde+": sin aprobacion", dir)
			switch donde {
			case "en la rama":
				write(t, dir, laxRutaAprob, texto)
				dfGit(t, dir, "add", "-A")
				dfGit(t, dir, "commit", "-q", "-m", "la aprobacion en la rama")
			case "en la base":
				dfGit(t, dir, "checkout", "-q", "main")
				write(t, dir, laxRutaAprob, texto)
				dfGit(t, dir, "add", "-A")
				dfGit(t, dir, "commit", "-q", "-m", "la aprobacion en la base")
				dfGit(t, dir, "checkout", "-q", "tarea")
				dfGit(t, dir, "rebase", "-q", "main")
			case "sin commitear":
				write(t, dir, laxRutaAprob, texto)
			}
			h1 := laxHuellas(t, donde+": con la aprobacion suelta", dir)
			if donde != "en la base" && h1 == h0 {
				t.Fatalf("CA-845: %s: fixture: la huella cuenta .hoom/approvals/ (la aprobacion suelta la mueve): %s", donde, h1)
			}

			write(t, dir, laxNueva, contenido)
			if h := laxHuellas(t, donde+": suelta y archivada", dir); h != h1 {
				t.Fatalf("CA-845: %s: la aprobacion suelta y archivada con los mismos bytes cuenta una vez: %s -> %s", donde, h1, h)
			}
			laxQuitar(t, dir, laxRutaAprob)
			if h := laxHuellas(t, donde+": movida sin commitear", dir); h != h1 {
				t.Fatalf("CA-845: %s: mover la aprobacion a %s en el arbol de trabajo deja la huella igual: %s -> %s", donde, laxNueva, h1, h)
			}
			dfGit(t, dir, "add", "-A")
			dfGit(t, dir, "commit", "-q", "-m", "archivar la aprobacion")
			if h := laxHuellas(t, donde+": movida commiteada", dir); h != h1 {
				t.Fatalf("CA-845: %s: mover la aprobacion a %s commiteado deja la huella igual: %s -> %s", donde, laxNueva, h1, h)
			}
			if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(laxRutaAprob))); err == nil {
				t.Fatalf("CA-845: %s: leer la huella no escribe la aprobacion suelta %s", donde, laxRutaAprob)
			}
			// control: el codigo SI mueve la huella
			write(t, dir, "nuevo.go", "package app\n")
			if h := Snapshot(dir, "main").ChangeFingerprint; h == h1 {
				t.Fatalf("CA-845: %s: control: un archivo de codigo nuevo mueve la huella", donde)
			}
		})
	}
}

// CA-845 (enmienda 1, b): agregar un archivo de tarea con una aprobacion que
// nunca estuvo suelta cambia la huella exactamente como la cambiaria esa
// aprobacion suelta: misma huella que con el archivo suelto, con sus bytes
// (otra version de la aprobacion da la huella de esa otra version), sin
// commitear y commiteado. Cambiar el archivo de tarea es cambiar la suelta;
// borrarlo es borrar la suelta. Con suelta y archivada de bytes distintos
// cuenta la suelta.
func TestCA845_UnaAprobacionSoloArchivadaCuentaComoSuSuelta(t *testing.T) {
	dir, _ := laxRepo(t)
	h0 := laxHuellas(t, "sin aprobacion", dir)
	t1, t2 := laxAprobacion("1"), laxAprobacion("2")

	write(t, dir, laxRutaAprob, t1)
	hA1 := laxHuellas(t, "suelta v1", dir)
	write(t, dir, laxRutaAprob, t2)
	hA2 := laxHuellas(t, "suelta v2", dir)
	laxQuitar(t, dir, laxRutaAprob)
	if h := laxHuellas(t, "sin aprobacion otra vez", dir); h != h0 {
		t.Fatalf("CA-845: fixture: sin la aprobacion la huella vuelve a ser la de antes: %s -> %s", h0, h)
	}
	if hA1 == h0 || hA2 == h0 || hA1 == hA2 {
		t.Fatalf("CA-845: fixture: la huella cuenta .hoom/approvals/ con sus bytes: sin %s, v1 %s, v2 %s", h0, hA1, hA2)
	}

	// agregar: la aprobacion nunca estuvo suelta (ni en git)
	write(t, dir, laxNueva, laxLineaDe(t, laxRutaAprob, t1))
	if h := laxHuellas(t, "archivada v1", dir); h != hA1 {
		t.Fatalf("CA-845: un archivo de tarea con una aprobacion solo archivada da la huella de esa aprobacion suelta: suelta %s, archivada %s (sin %s)", hA1, h, h0)
	}
	// con hallazgos alrededor y la linea vacia final: lo mismo
	write(t, dir, laxNueva, laxRegistros(t, "cccccd", 2)+laxLineaDe(t, laxRutaAprob, t1)+laxRegistros(t, "dddddf", 1)+"\n")
	if h := laxHuellas(t, "archivada v1 con hallazgos", dir); h != hA1 {
		t.Fatalf("CA-845: los hallazgos del archivo de tarea no suman a la huella de la aprobacion archivada: %s -> %s", hA1, h)
	}
	// cambiar el archivo de tarea: la aprobacion con otros bytes
	write(t, dir, laxNueva, laxRegistros(t, "cccccd", 2)+laxLineaDe(t, laxRutaAprob, t2))
	if h := laxHuellas(t, "archivada v2", dir); h != hA2 {
		t.Fatalf("CA-845: la aprobacion archivada cuenta con sus bytes: suelta v2 %s, archivada v2 %s (v1 %s)", hA2, h, hA1)
	}
	// suelta v1 y archivada v2: cuenta la suelta
	write(t, dir, laxRutaAprob, t1)
	if h := laxHuellas(t, "suelta v1 y archivada v2", dir); h != hA1 {
		t.Fatalf("CA-845: con suelta y archivada de bytes distintos cuenta la suelta: %s, quiero %s", h, hA1)
	}
	laxQuitar(t, dir, laxRutaAprob)

	// commiteado: lo mismo
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "archivo de tarea con la aprobacion")
	if h := laxHuellas(t, "archivada v2 commiteada", dir); h != hA2 {
		t.Fatalf("CA-845: commiteado, el archivo de tarea con la aprobacion da la huella de la suelta: %s, quiero %s", h, hA2)
	}

	// borrar el archivo de tarea es borrar la aprobacion suelta
	laxQuitar(t, dir, laxNueva)
	hSinArchivo := laxHuellas(t, "archivo de tarea borrado", dir)
	if hSinArchivo == hA2 {
		t.Fatalf("CA-845: borrar el archivo de tarea con la aprobacion mueve la huella como borrar la suelta: sigue en %s", hA2)
	}
	dfGit(t, dir, "checkout", "-q", "--", laxNueva)
	write(t, dir, laxRutaAprob, t2)
	laxQuitar(t, dir, laxNueva)
	dfGit(t, dir, "add", "-A")
	dfGit(t, dir, "commit", "-q", "-m", "la aprobacion vuelve a estar suelta")
	if h := laxHuellas(t, "de vuelta suelta", dir); h != hA2 {
		t.Fatalf("CA-845: desarchivar la aprobacion (commiteado) deja la huella igual: %s, quiero %s", h, hA2)
	}
	laxQuitar(t, dir, laxRutaAprob)
	if h := laxHuellas(t, "suelta borrada", dir); h != hSinArchivo {
		t.Fatalf("CA-845: borrar la aprobacion suelta da la misma huella que borrar el archivo de tarea que la tenia: suelta %s, archivo %s", h, hSinArchivo)
	}
}

// CA-845 (enmienda 1, c): un archivo de tarea con solo hallazgos,
// resoluciones, veredictos o reviews sigue sin cambiar la huella: agregado,
// cambiado y borrado, sin commitear y commiteado. Tampoco una linea con
// ruta de .hoom/approvals/ que no es atribuible (subcarpeta, sin .json, con
// ..), ni una aprobacion en un archivo fuera de la forma <AAAA>/<nombre>.jsonl:
// no son registros. Control: la misma aprobacion en un archivo de tarea
// valido si mueve la huella.
func TestCA845_ArchivoDeTareaSinAprobacionesSigueSinCambiarLaHuella(t *testing.T) {
	hallazgo := laxLineaDe(t, ".hoom/findings/20261101T000000_aaaaac.json", `{"id":"20261101T000000_aaaaac","severity":"high","desc":"ñ <b>"}`+"\n")
	resolucion := laxLineaDe(t, ".hoom/findings/20261101T000000_aaaaac.res.json", `{"id":"20261101T000000_aaaaac","resolution":"fixed"}`+"\n")
	veredicto := laxLineaDe(t, ".hoom/verdicts/2026-11-01T00-00-00Z_bbbbbd.json", `{"id":"2026-11-01T00-00-00Z_bbbbbd","verdict":"green","complete":true}`+"\n")
	review := laxLineaDe(t, ".hoom/reviews/20261101T000000_ccccce.json", `{"id":"20261101T000000_ccccce","task":"lax","complete":true}`+"\n")
	casos := []struct{ nombre, contenido string }{
		{"solo hallazgos", hallazgo + resolucion},
		{"solo veredictos", veredicto},
		{"solo reviews", review},
		{"hallazgos, veredictos y reviews", review + hallazgo + veredicto + resolucion + "\n"},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			dir, _ := laxRepo(t)
			h0 := laxHuellas(t, c.nombre+": antes", dir)
			write(t, dir, laxNueva, c.contenido)
			if h := laxHuellas(t, c.nombre+": agregado", dir); h != h0 {
				t.Fatalf("CA-845: %s: agregar el archivo de tarea no mueve la huella: %s -> %s", c.nombre, h0, h)
			}
			dfGit(t, dir, "add", "-A")
			dfGit(t, dir, "commit", "-q", "-m", "agregar")
			if h := laxHuellas(t, c.nombre+": agregado commiteado", dir); h != h0 {
				t.Fatalf("CA-845: %s: agregado commiteado no mueve la huella: %s -> %s", c.nombre, h0, h)
			}
			write(t, dir, laxNueva, c.contenido+veredicto+review)
			if h := laxHuellas(t, c.nombre+": cambiado", dir); h != h0 {
				t.Fatalf("CA-845: %s: cambiar el archivo de tarea no mueve la huella: %s -> %s", c.nombre, h0, h)
			}
			dfGit(t, dir, "add", "-A")
			dfGit(t, dir, "commit", "-q", "-m", "cambiar")
			laxQuitar(t, dir, laxNueva)
			if h := laxHuellas(t, c.nombre+": borrado", dir); h != h0 {
				t.Fatalf("CA-845: %s: borrar el archivo de tarea no mueve la huella: %s -> %s", c.nombre, h0, h)
			}
			dfGit(t, dir, "add", "-A")
			dfGit(t, dir, "commit", "-q", "-m", "borrar")
			if h := laxHuellas(t, c.nombre+": borrado commiteado", dir); h != h0 {
				t.Fatalf("CA-845: %s: borrado commiteado no mueve la huella: %s -> %s", c.nombre, h0, h)
			}
		})
	}

	t.Run("lo que no es una aprobacion archivada", func(t *testing.T) {
		dir, _ := laxRepo(t)
		h0 := laxHuellas(t, "antes", dir)
		texto := laxAprobacion("3")
		noAtribuibles := laxLineaDe(t, ".hoom/approvals/sub/laxspec_0123abcd.json", texto) +
			laxLineaDe(t, ".hoom/approvals/laxspec_0123abcd.txt", texto) +
			laxLineaDe(t, ".hoom/approvals/../approvals/laxspec_0123abcd.json", texto) +
			laxLineaDe(t, ".hoom/approvals-viejas/laxspec_0123abcd.json", texto)
		write(t, dir, laxNueva, noAtribuibles)
		for _, fuera := range []string{".hoom/archivo/x.jsonl", ".hoom/archivo/26/x.jsonl", ".hoom/archivo/2026/x.json", ".hoom/archivo/2026/sub/x.jsonl"} {
			write(t, dir, fuera, laxLineaDe(t, laxRutaAprob, texto))
		}
		if h := laxHuellas(t, "no atribuibles y fuera de forma", dir); h != h0 {
			t.Fatalf("CA-845: una linea de aprobacion no atribuible, o en un archivo fuera de forma, no es un registro y no mueve la huella: %s -> %s", h0, h)
		}
		dfGit(t, dir, "add", "-A")
		dfGit(t, dir, "commit", "-q", "-m", "no atribuibles")
		if h := laxHuellas(t, "no atribuibles commiteados", dir); h != h0 {
			t.Fatalf("CA-845: commiteados tampoco mueven la huella: %s -> %s", h0, h)
		}
		// control: la misma aprobacion en un archivo de tarea valido SI la mueve
		write(t, dir, laxPrevia, laxRegistros(t, "aaaaaa", 3)+laxLineaDe(t, laxRutaAprob, texto))
		if h := laxHuellas(t, "control", dir); h == h0 {
			t.Fatalf("CA-845: control: una aprobacion solo archivada en %s mueve la huella", laxPrevia)
		}
	})
}
