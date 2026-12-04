// Tests adversariales del spec .hoom/specs/lo-archivado-se-lee.md sobre el
// pedido de intento 2 del piloto (CA-848), como consumidor externo
// (proyectos git reales, CLIs de IA falsos en un PATH minimo):
//
// con reintentos_ante_rojo: 1, el writer cierra en verify con un veredicto
// rojo; ese veredicto se mueve al archivo de tarea del espacio de trabajo
// (.hoom/archivo/2026/<nombre>.jsonl, en una linea que no es la primera) y
// `hoom piloto` lanza el intento 2 con el pedido del contrato, donde la ruta
// del veredicto es `<archivo>:<linea> (.hoom/verdicts/<id>.json)`. Con el
// veredicto suelto, el pedido es el de hoy. El veredicto nuevo del intento 2
// queda suelto y ninguno reaparece en la ruta archivada.
//
// Reusa los helpers de autonomia_entre_firmas_test.go y
// autonomia_entre_firmas_r1_test.go (apPATH, apProyecto, apr1Gate, apr1Fake,
// apr1Correr, apRun, apLanzo...). Escritos desde el spec, sin leer la
// implementacion. Todo identificador lleva el prefijo lam.
package pilotocmd_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/agentcmd"
	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/envelope"
)

type lamRegistro struct {
	Ruta   string `json:"ruta"`
	SHA256 string `json:"sha256"`
	Texto  string `json:"texto"`
}

// lamArchivar mueve los registros sueltos rels de dir al archivo de tarea
// archivo (relativo a dir), una linea por registro en ese orden, con sus
// bytes tal cual. Devuelve la linea (desde 1) de cada uno.
func lamArchivar(t *testing.T, dir, archivo string, rels ...string) map[string]int {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(archivo))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	lineas := map[string]int{}
	for i, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("fixture: el registro suelto %s existe: %v", rel, err)
		}
		sum := sha256.Sum256(raw)
		line, err := json.Marshal(lamRegistro{Ruta: rel, SHA256: hex.EncodeToString(sum[:]), Texto: string(raw)})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
		lineas[rel] = i + 1
	}
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range rels {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	return lineas
}

// lamWriterRojo arma la tarjeta en Writer (spec firmado, un test-writer real
// con su rojo esperado y su trabajo guardado) y corre al writer como lo
// lanzaria el piloto: escribe codigo a medias y el verify queda rojo en el
// gate test. Devuelve el veredicto del writer y el del test-writer ("" si
// el sobre no lo nombra).
func lamWriterRojo(t *testing.T, ca string, f *apFalsos) (root, wt, slug, vW, vTW string) {
	t.Helper()
	root = apProyecto(t, "autonomia:\n  reintentos_ante_rojo: 1\n")
	apr1Gate(t, root, "grep -q implementado app.go") // rojo hasta que haya codigo
	slug = "reintento"
	apItem(t, root, slug, apConAuto)
	wt = apTarea(t, root, slug)
	apEscribir(t, wt, apSpecRel(slug), apSpecTexto("- CA-1: el total redondea bien."))
	apFirmar(t, wt, slug)
	apCommit(t, wt, "spec aprobado")
	apColumna(t, ca, root, slug, boardcmd.ColTestWriter)
	apr1Fake(t, f, "claude", "printf 'package app\\n\\n// CA-1: el total redondea bien\\n' > precios_test.go\nexit 0\n")
	tw := apr1Correr(t, root, agentcmd.Options{Role: "test-writer", Provider: "claude", Task: slug, Prompt: "escribi los tests de CA-1"})
	apGit(t, wt, "add", "-A")
	apGit(t, wt, "commit", "-q", "--allow-empty", "-m", apGuardaMs+slug)
	apColumna(t, ca, root, slug, boardcmd.ColWriter)

	apr1Fake(t, f, "claude", "printf 'package app // a medias\\n' > app.go\nexit 0\n")
	w := apr1Correr(t, root, agentcmd.Options{Role: "writer", Provider: "claude", Task: slug, Prompt: "implementa el spec",
		Pilot: true, Columna: boardcmd.ColWriter, Regla: boardcmd.ReglaCadena})
	rec := apRegistro(t, ca, root, w.EnvelopeID)
	if w.Status == envelope.StatusDeliverable || rec.Stage != "verify" || rec.VerdictID == "" || rec.Verdict == "green" {
		t.Fatalf("%s: fixture: el writer cierra en verify con un veredicto rojo: %+v %+v", ca, w, rec)
	}
	if _, err := os.Stat(filepath.Join(wt, ".hoom", "verdicts", rec.VerdictID+".json")); err != nil {
		t.Fatalf("%s: fixture: el veredicto del writer queda suelto en el espacio de trabajo: %v", ca, err)
	}
	vTW = apRegistro(t, ca, root, tw.EnvelopeID).VerdictID
	return root, wt, slug, rec.VerdictID, vTW
}

// lamPedidoIntento2 corre el piloto con un claude falso que se registra y
// despues ejecuta cuerpo (sh, en el espacio de trabajo), y devuelve el sobre
// del intento 2 que lanza por la regla de reintento. Con cuerpo "exit 0\n" el
// claude solo se registra y el sobre del intento 2 termina sin entrega, antes
// de verify; para que llegue a verify, cuerpo tiene que escribir un archivo.
func lamPedidoIntento2(t *testing.T, ca, root, slug string, f *apFalsos, cuerpo string) envelope.Record {
	t.Helper()
	apr1Fake(t, f, "claude", cuerpo)
	s := apRun(t, ca, root, slug)
	ls := apSoloLineasDelPiloto(t, ca, s)
	// autonomia-entre-firmas: "antes de cada lanzamiento: `piloto automatico:
	// regla <regla>`, seguida de ` intento <n>` o ` ronda <n>` cuando aplica":
	// el intento 2 es `piloto automatico: regla reintento intento 2`.
	pide := apLanzo(t, ca, ls, boardcmd.ReglaReintento+" intento 2")
	m := apPide.FindStringSubmatch(pide)
	if m == nil || m[1] != "writer" || m[2] != "claude" {
		t.Fatalf("%s: el piloto pide al writer con claude el intento 2: %q\n%s", ca, pide, s)
	}
	rec := apRegistro(t, ca, root, m[4])
	if rec.Intento != 2 || rec.Regla != boardcmd.ReglaReintento || rec.Role != "writer" {
		t.Fatalf("%s: el sobre lanzado es el intento 2 del writer por la regla de reintento: %+v", ca, rec)
	}
	return rec
}

// lamPedidoPartes es el pedido de intento 2 del contrato con la ruta dada; el
// tramo de los gates en rojo no se fija (sale del veredicto).
func lamPedidoPartes(slug, id, ruta string) (pre, medio, post string) {
	return "Intento 2 de " + slug + ". El veredicto " + id + " quedo ROJO en: ",
		". La salida de cada gate esta en " + ruta + ". ",
		"Corrige sobre el arbol actual hasta que verify quede verde. No toques los tests del test-writer."
}

func lamPedidoOK(pedido, slug, id, ruta string) bool {
	pre, medio, post := lamPedidoPartes(slug, id, ruta)
	if !strings.HasPrefix(pedido, pre) || !strings.HasSuffix(pedido, medio+post) {
		return false
	}
	gates := strings.TrimSuffix(strings.TrimPrefix(pedido, pre), medio+post)
	return strings.Contains(gates, "test") && !strings.Contains(gates, ". ")
}

// CA-848: con el veredicto rojo del writer suelto, el pedido de intento 2
// nombra `.hoom/verdicts/<id>.json`, como hoy.
func TestCA848_PedidoDeIntento2ConElVeredictoSuelto(t *testing.T) {
	const ca = "CA-848"
	f := apPATH(t)
	root, _, slug, vW, _ := lamWriterRojo(t, ca, f)
	rec := lamPedidoIntento2(t, ca, root, slug, f, "exit 0\n")
	ruta := ".hoom/verdicts/" + vW + ".json"
	if !lamPedidoOK(rec.Pedido, slug, vW, ruta) {
		t.Fatalf("%s: con el veredicto suelto el pedido de intento 2 es el de hoy, con %s:\n%q", ca, ruta, rec.Pedido)
	}
	if strings.Contains(rec.Pedido, ".jsonl") {
		t.Fatalf("%s: sin archivo de tarea el pedido no nombra uno: %q", ca, rec.Pedido)
	}
}

// CA-848: con el veredicto rojo del writer solo archivado (en la linea 2 del
// archivo de tarea del espacio de trabajo, despues del veredicto del
// test-writer), el pedido de intento 2 nombra `<archivo>:<linea>
// (.hoom/verdicts/<id>.json)`. El intento 2 deja su veredicto suelto y
// ninguno reaparece en una ruta archivada.
func TestCA848_PedidoDeIntento2ConElVeredictoArchivado(t *testing.T) {
	const ca = "CA-848"
	f := apPATH(t)
	root, wt, slug, vW, vTW := lamWriterRojo(t, ca, f)
	rel := ".hoom/verdicts/" + vW + ".json"
	rels := []string{rel}
	if vTW != "" && vTW != vW {
		rels = []string{".hoom/verdicts/" + vTW + ".json", rel}
	}
	const archivo = ".hoom/archivo/2026/reintento.jsonl"
	lineas := lamArchivar(t, wt, archivo, rels...)
	antes := map[string]bool{}
	entradas, _ := os.ReadDir(filepath.Join(wt, ".hoom", "verdicts"))
	for _, e := range entradas {
		antes[e.Name()] = true
	}

	// El intento 2 escribe codigo todavia a medias (sin "implementado"): hay
	// arbol nuevo que certificar, su verify corre y queda rojo, y como
	// reintentos_ante_rojo es 1 el piloto no lanza un intento 3.
	rec := lamPedidoIntento2(t, ca, root, slug, f, "printf 'package app // intento 2, a medias\\n' > app.go\nexit 0\n")
	ruta := fmt.Sprintf("%s:%d (%s)", archivo, lineas[rel], rel)
	if !lamPedidoOK(rec.Pedido, slug, vW, ruta) {
		t.Fatalf("%s: con el veredicto solo archivado el pedido de intento 2 nombra %q:\n%q", ca, ruta, rec.Pedido)
	}
	for _, r := range rels {
		if _, err := os.Stat(filepath.Join(wt, filepath.FromSlash(r))); err == nil {
			t.Fatalf("%s: nada escribe un suelto en una ruta archivada: reaparecio %s", ca, r)
		}
	}
	nuevos := 0
	entradas, _ = os.ReadDir(filepath.Join(wt, ".hoom", "verdicts"))
	for _, e := range entradas {
		if !antes[e.Name()] && strings.HasSuffix(e.Name(), ".json") {
			nuevos++
		}
	}
	if nuevos == 0 {
		t.Fatalf("%s: el verify del intento 2 deja su veredicto suelto en .hoom/verdicts/ del espacio de trabajo", ca)
	}
}
