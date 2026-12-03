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
