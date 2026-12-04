// Hallazgos 27dd01 y 4cdaa1 (lo-archivado-se-lee): una aprobacion archivada
// se ordena donde iria su suelto, y reaprobar nunca escribe un suelto en la
// ruta alternativa de una aprobacion archivada.
package approval

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// h27Archivar pasa las aprobaciones sueltas nombres de root a
// .hoom/archivo/2026/x.jsonl y borra los sueltos; dañada pone un sha256
// que no es el del texto.
func h27Archivar(t *testing.T, root string, danada bool, nombres ...string) {
	t.Helper()
	var out []byte
	for _, n := range nombres {
		suelto := filepath.Join(root, ".hoom", "approvals", n)
		raw, err := os.ReadFile(suelto)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if danada {
			sum = sha256.Sum256(append(raw, 'x'))
		}
		l, _ := json.Marshal(map[string]string{"ruta": ".hoom/approvals/" + n, "sha256": hex.EncodeToString(sum[:]), "texto": string(raw)})
		out = append(append(out, l...), '\n')
		if err := os.Remove(suelto); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, ".hoom", "archivo", "2026")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "x.jsonl"), out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHallazgo_27dd01_ArchivarNoCambiaQueFirmaCuenta(t *testing.T) {
	root, specPath := newProject(t)
	rec, _, err := Approve(root, specPath)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".hoom", "approvals")
	for n, quien := range map[string]string{"a.json": "First", "z.json": "Second"} {
		r := rec
		r.ApprovedBy = quien
		raw, _ := json.Marshal(r)
		if err := os.WriteFile(filepath.Join(dir, n), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Name() != "a.json" && e.Name() != "z.json" {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	_, antes, err := Status(root, specPath)
	if err != nil || antes == nil || antes.ApprovedBy != "First" {
		t.Fatalf("fixture: firma First, dio %+v (%v)", antes, err)
	}
	h27Archivar(t, root, false, "a.json")
	if _, despues, err := Status(root, specPath); err != nil || despues == nil || despues.ApprovedBy != "First" {
		t.Fatalf("archivar a.json no cambia la firma que cuenta: %+v (%v)", despues, err)
	}
}

func TestHallazgo_4cdaa1_NoReapruebaSobreLaAlternativaArchivada(t *testing.T) {
	root, _ := newProject(t)
	var specs []string
	for _, d := range []string{"a", "b"} {
		p := filepath.Join(root, d, "same.md")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("# igual\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Approve(root, p); err != nil {
			t.Fatal(err)
		}
		specs = append(specs, p)
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".hoom", "approvals"))
	alt := ""
	for _, e := range entries {
		if len(e.Name()) > len("same_12345678.json") {
			alt = e.Name()
		}
	}
	if alt == "" {
		t.Fatalf("fixture: falta la aprobacion alternativa: %v", entries)
	}
	h27Archivar(t, root, true, alt)
	_, _, err := Approve(root, specs[1])
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("reaprobar con la alternativa archivada se niega como ante un suelto: %v", err)
	}
	if _, serr := os.Lstat(filepath.Join(root, ".hoom", "approvals", alt)); serr == nil {
		t.Fatalf("nada escribe un suelto en la ruta archivada %s", alt)
	}
}
