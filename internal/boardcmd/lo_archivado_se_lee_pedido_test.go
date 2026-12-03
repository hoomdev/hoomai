package boardcmd

import (
	"testing"

	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/verdict"
)

// CA-848 (test del writer): con el veredicto rojo solo archivado
// (Estado.Archivados), el pedido de intento 2 nombra su ruta como
// `<archivo>:<linea> (<ruta>)`; sin entrada, como hoy.
func TestCA848_PedidoReintentoConElVeredictoArchivado(t *testing.T) {
	c := wpTarjeta(ColWriter, wpAccion(ActPedirWriter, "writer", wpClaude))
	rojo := wpVeredicto("v2", map[string]string{"test": verdict.StatusFail})
	e := Estado{Tarjeta: c, Politica: manifest.AutonomiaPolicy{ReintentosAnteRojo: 1},
		Sobres: []Sobre{wpSobre("writer", "claude", "verify", envelope.StatusNotDeliverable, ColWriter, rojo)}}
	if d := Piloto(e); d.Pedido != PedidoReintento("t", "v2", []string{"test"}) {
		t.Fatalf("sin archivo, el pedido de hoy: %q", d.Pedido)
	}
	const forma = ".hoom/archivo/2026/t.jsonl:3 (.hoom/verdicts/v2.json)"
	e.Archivados = map[string]string{".hoom/verdicts/v2.json": forma}
	want := "Intento 2 de t. El veredicto v2 quedo ROJO en: test. La salida de cada gate esta en " + forma +
		". Corrige sobre el arbol actual hasta que verify quede verde. No toques los tests del test-writer."
	if d := Piloto(e); !d.Launch || d.Regla != ReglaReintento || d.Pedido != want {
		t.Fatalf("con el veredicto archivado:\n%q\nquiero\n%q", d.Pedido, want)
	}
}
