// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre el
// arbol ciego (CA-846): "El arbol ciego del test-writer no lleva
// .hoom/archivo/, como hoy no lleva .hoom/verdicts/ ni .hoom/findings/: un
// archivo de tarea cita codigo". Aunque el proyecto lo tenga commiteado, y
// aunque los patrones del rol abran .hoom/** o el propio .hoom/archivo/**.
//
// Mismos fixtures que isolate_test.go y subdirectorio_test.go. Escritos desde
// el spec y las firmas publicas, sin leer la implementacion. Todo
// identificador lleva el prefijo lax.
package isolate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// laxArchivos son archivos de tarea (y algo mas bajo .hoom/archivo/) que
// citan codigo.
var laxArchivos = []string{
	".hoom/archivo/2026/precios.jsonl",
	".hoom/archivo/2025/viejo.jsonl",
	".hoom/archivo/LEEME.txt",
}

const laxCita = `{"ruta":".hoom/verdicts/v.json","sha256":"00","texto":"internal/x/x.go:3: return a + b esta mal"}` + "\n"

// laxProyecto es proyecto() con archivos de tarea commiteados.
func laxProyecto(t *testing.T) string {
	t.Helper()
	root := proyecto(t)
	for _, a := range laxArchivos {
		write(t, root, a, laxCita)
	}
	gitc(t, root, "add", "-A")
	gitc(t, root, "commit", "-m", "archivos de tarea")
	return root
}

// laxAusente exige que ni .hoom/archivo ni nada de adentro este en dir.
func laxAusente(t *testing.T, caso, dir string) {
	t.Helper()
	for _, a := range laxArchivos {
		if existe(t, filepath.Join(dir, a)) {
			t.Fatalf("CA-846: %s: %s NO esta en el arbol ciego", caso, a)
		}
	}
	if existe(t, filepath.Join(dir, ".hoom", "archivo")) {
		t.Fatalf("CA-846: %s: el arbol ciego no tiene .hoom/archivo/", caso)
	}
}

// CA-846: con el proyecto que tiene .hoom/archivo/ commiteado, el arbol
// ciego (patrones con .hoom/**) no lo trae; el spec y el test si. Los
// archivos de tarea quedan entre los testigos, y restaurar uno en la
// cuarentena es una brecha.
func TestCA846_ElArbolCiegoNoTieneArchivo(t *testing.T) {
	root := laxProyecto(t)
	tree := abrir(t, root)
	laxAusente(t, "patrones con .hoom/**", tree.Dir)
	for _, p := range []string{"internal/x/x_test.go", ".hoom/specs/s.md"} {
		if !existe(t, filepath.Join(tree.Dir, p)) {
			t.Fatalf("CA-846: control: %s esta en el arbol ciego", p)
		}
	}
	for _, p := range []string{".hoom/verdicts/v.json", ".hoom/findings/f.json"} {
		if existe(t, filepath.Join(tree.Dir, p)) {
			t.Fatalf("CA-846: control: %s sigue fuera del arbol ciego", p)
		}
	}
	for _, a := range laxArchivos {
		visto := false
		for _, h := range tree.Hidden {
			if h == a {
				visto = true
			}
		}
		if !visto {
			t.Fatalf("CA-846: %s esta entre los testigos de lo que quedo afuera: %v", a, tree.Hidden)
		}
	}
	if b := tree.Breaches(); len(b) != 0 {
		t.Fatalf("CA-846: fixture: el aislamiento recien abierto esta intacto: %v", b)
	}
	write(t, tree.Dir, laxArchivos[0], laxCita)
	b := tree.Breaches()
	if len(b) != 1 || b[0] != laxArchivos[0] {
		t.Fatalf("CA-846: restaurar un archivo de tarea en la cuarentena es una brecha: %v", b)
	}
	if err := os.Remove(filepath.Join(tree.Dir, laxArchivos[0])); err != nil {
		t.Fatal(err)
	}
	// el padre no se entera
	for _, a := range laxArchivos {
		if !existe(t, filepath.Join(root, a)) {
			t.Fatalf("CA-846: el checkout del padre conserva %s", a)
		}
	}
}

// CA-846: aunque la politica del rol abra .hoom/archivo/** a proposito, el
// arbol ciego no lo trae: la exclusion va con los negativos de la evidencia,
// al final, donde una exclusion manda.
func TestCA846_NiConElArchivoEnLosPatronesDelRol(t *testing.T) {
	pats := Patterns([]string{".hoom/archivo/**", ".hoom/**", "**/*_test.go"}, nil, []string{"go.mod"})
	neg, ultimoPositivo := -1, -1
	for i, p := range pats {
		if strings.HasPrefix(p, "!") {
			if strings.HasPrefix(p, "!.hoom/archivo") {
				neg = i
			}
			continue
		}
		ultimoPositivo = i
	}
	if neg < 0 || neg < ultimoPositivo {
		t.Fatalf("CA-846: los patrones del arbol ciego excluyen .hoom/archivo/ al final, despues de todo positivo: %v", pats)
	}

	root := laxProyecto(t)
	tree, err := Open(root, "test-writer_archivo", pats)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { tree.Close() })
	laxAusente(t, "patrones con .hoom/archivo/**", tree.Dir)
	if !existe(t, filepath.Join(tree.Dir, ".hoom/specs/s.md")) {
		t.Fatal("CA-846: control: el spec esta en el arbol ciego")
	}
}

// CA-846: con el proyecto en un subdirectorio del repo, <sub>/.hoom/archivo/
// tampoco entra.
func TestCA846_ElArbolCiegoNoTieneArchivoEnUnSubdirectorio(t *testing.T) {
	repo := t.TempDir()
	gitc(t, repo, "init", "-b", "main")
	gitc(t, repo, "config", "user.email", "test@hoom.dev")
	gitc(t, repo, "config", "user.name", "hoom test")
	sub := filepath.Join(repo, "electronic_invoices")
	write(t, sub, "composer.json", `{"name":"demo/dte"}`+"\n")
	write(t, sub, "app/Services/DteService.php", "<?php\nclass DteService {}\n")
	write(t, sub, "tests/Feature/HuellaTest.php", "<?php\nclass HuellaTest {}\n")
	write(t, sub, ".hoom/.gitignore", "cache/\nworktrees/\nruns/\nisolated/\n")
	write(t, sub, ".hoom/specs/b20.md", "# spec B20\nCA-1: invalidacion\n")
	for _, a := range laxArchivos {
		write(t, sub, a, `{"ruta":".hoom/findings/f.json","sha256":"00","texto":"cita DteService.php:2"}`+"\n")
	}
	gitc(t, repo, "add", "-A")
	gitc(t, repo, "commit", "-m", "inicial")

	tree, err := Open(sub, "test-writer_sub_archivo", Patterns([]string{".hoom/**", "tests/**"}, nil, []string{"composer.json"}))
	if err != nil {
		t.Fatalf("Open en subdirectorio: %v", err)
	}
	t.Cleanup(func() { _ = tree.Close() })
	laxAusente(t, "subdirectorio", tree.Dir)
	if !existe(t, filepath.Join(tree.Dir, ".hoom/specs/b20.md")) || !existe(t, filepath.Join(tree.Dir, "tests/Feature/HuellaTest.php")) {
		t.Fatal("CA-846: control: el spec y el test estan en el arbol ciego del subdirectorio")
	}
}
