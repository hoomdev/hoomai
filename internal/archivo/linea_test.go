package archivo

import (
	"strings"
	"testing"
)

// La linea que escribe EscribirLinea es la que lee LeerLineas, con los mismos
// bytes, aunque el texto traiga caracteres que JSON escapa.
func TestEscribirYLeerLinea(t *testing.T) {
	texto := []byte("{\n  \"a\": \"<b> & \\\"c\\\" ñ\"\n}\n")
	l, err := EscribirLinea(".hoom/findings/x.json", texto)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(l), "\n") || strings.Count(string(l), "\n") != 1 {
		t.Fatalf("una sola linea terminada en \\n: %q", l)
	}
	regs, ileg := LeerLineas(append(append([]byte{}, l...), l...))
	if len(ileg) != 0 || len(regs) != 2 {
		t.Fatalf("dos registros, ninguna ilegible: %+v %v", regs, ileg)
	}
	for i, r := range regs {
		if r.Num != i+1 || r.Ruta != ".hoom/findings/x.json" || string(r.Texto) != string(texto) || !r.Sano {
			t.Fatalf("registro %d: %+v", i, r)
		}
	}
}

// EscribirLinea no escribe una ruta que no es de un registro ni un texto que
// no es UTF-8: JSON no lo devolveria byte a byte.
func TestEscribirLineaSeNiega(t *testing.T) {
	if _, err := EscribirLinea(".hoom/items/x.yaml", []byte("x")); err == nil {
		t.Fatal("una ruta que no es de un registro es un error")
	}
	if _, err := EscribirLinea(".hoom/findings/x.json", []byte{0xff, 0xfe}); err == nil {
		t.Fatal("un texto que no es UTF-8 es un error")
	}
}

// LeerLineas da los numeros de las lineas que no son registro y marca la de
// un sha256 que no es el de su texto.
func TestLeerLineasIlegiblesYDanadas(t *testing.T) {
	raw := `{basura` + "\n" +
		`{"ruta":".hoom/reviews/r.json","sha256":"00","texto":"x"}` + "\n\n"
	regs, ileg := LeerLineas([]byte(raw))
	if len(ileg) != 1 || ileg[0] != 1 {
		t.Fatalf("la linea 1 es ilegible: %v", ileg)
	}
	if len(regs) != 1 || regs[0].Num != 2 || regs[0].Sano {
		t.Fatalf("la linea 2 es un registro danado: %+v", regs)
	}
}

// EnDir antepone el directorio a la ruta, y a las dos rutas de un registro
// que solo existe archivado.
func TestEnDir(t *testing.T) {
	casos := map[[2]string]string{
		{"", ".hoom/findings/x.json"}:                                                 ".hoom/findings/x.json",
		{".", ".hoom/findings/x.json"}:                                                ".hoom/findings/x.json",
		{".hoom/worktrees/t", ".hoom/findings/x.json"}:                                ".hoom/worktrees/t/.hoom/findings/x.json",
		{".hoom/worktrees/t", ".hoom/archivo/2026/t.jsonl:3 (.hoom/findings/x.json)"}: ".hoom/worktrees/t/.hoom/archivo/2026/t.jsonl:3 (.hoom/worktrees/t/.hoom/findings/x.json)",
	}
	for in, want := range casos {
		if got := EnDir(in[0], in[1]); got != want {
			t.Fatalf("EnDir(%q, %q) = %q, quiero %q", in[0], in[1], got, want)
		}
	}
}
