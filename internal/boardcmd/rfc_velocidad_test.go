package boardcmd

import (
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/envelope"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/taskcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
)

func TestRFCVelocidad_SingleCLISameProviderYPin(t *testing.T) {
	soloClaude := []providers.Info{
		{Name: "claude", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true, Budget: true}},
	}
	ev := Evidence{
		Item:        item.Item{Slug: "s1", Titulo: "Uno", Tipo: "feature", Riesgo: riesgo.Normal},
		Source:      SourceWorktree,
		SpecExists:  true,
		Criteria:    []string{"CA-1"},
		Approval:    approval.StatusApproved,
		Fingerprint: "fp1",
		Verdict: &verdict.Verdict{
			ID:      "v1",
			Verdict: "green",
			Git:     gitx.Info{ChangeFingerprint: "fp1", ChangedFiles: []string{"a.go"}, Insertions: 500},
			Gates: []verdict.GateResult{
				{Name: "spec_approved", Required: true, Status: verdict.StatusPass},
				{Name: finding.GateName, Required: true, Status: verdict.StatusPass},
			},
		},
		Envelopes: []EnvelopeState{
			{Record: envelope.Record{ID: "e1", Role: "writer", Provider: "claude", Status: envelope.StatusDeliverable, EndedAt: time.Now()}},
		},
		Providers: soloClaude,
	}

	// Sin autorizacion, claude (writer) queda deshabilitado para review.
	cSin := Derive(ev)
	actRev, ok := cSin.Action(ActPedirReviewer)
	if !ok {
		t.Fatal("esperaba accion pedir-reviewer")
	}
	if actRev.Enabled {
		t.Fatal("sin same_provider ni pin, claude no deberia habilitarse como reviewer")
	}

	// Con ReviewSameProvider: true, claude se habilita marcado SameProvider=true.
	ev.ReviewSameProvider = true
	cCon := Derive(ev)
	actRev, ok = cCon.Action(ActPedirReviewer)
	if !ok || !actRev.Enabled || len(actRev.Providers) != 1 || !actRev.Providers[0].SameProvider {
		t.Fatalf("con ReviewSameProvider esperaba claude habilitado con SameProvider=true, got %+v", actRev)
	}

	// Si la tarjeta fija un provider no instalado, da mensaje claro y deshabilita.
	ev.Item.ReviewerProvider = "codex"
	cPin := Derive(ev)
	actRev, _ = cPin.Action(ActPedirReviewer)
	if actRev.Enabled || !strings.Contains(actRev.Why, "codex") {
		t.Fatalf("pin no instalado debio deshabilitar nombrando codex, got enabled=%v why=%q", actRev.Enabled, actRev.Why)
	}
}

func TestRFCVelocidad_UmbralProductoConfigurable(t *testing.T) {
	ev := Evidence{
		Item:           item.Item{Slug: "u1", Titulo: "Grande", Tipo: "feature", Riesgo: riesgo.Normal},
		Source:         SourceWorktree,
		SpecExists:     true,
		Criteria:       []string{"CA-1"},
		Approval:       approval.StatusApproved,
		Fingerprint:    "fp1",
		UmbralProducto: 800,
		Verdict: &verdict.Verdict{
			ID:      "v1",
			Verdict: "green",
			Git:     gitx.Info{ChangeFingerprint: "fp1", ChangedFiles: []string{"a.go"}, Insertions: 600},
			Tamano:  &riesgo.Tamano{Producto: 600},
			Gates: []verdict.GateResult{
				{Name: "spec_approved", Required: true, Status: verdict.StatusPass},
				{Name: finding.GateName, Required: true, Status: verdict.StatusPass},
			},
		},
	}
	c := Derive(ev)
	if c.Evidence.ReviewRequired {
		t.Fatal("600 lineas con umbral_producto=800 no debe exigir review")
	}
	if c.Column != ColTuAceptacion {
		t.Fatalf("esperaba Tu aceptacion, got %s", c.Column)
	}

	ev.Verdict.Tamano.Producto = 850
	c2 := Derive(ev)
	if !c2.Evidence.ReviewRequired || c2.Column != ColReview {
		t.Fatalf("850 lineas con umbral_producto=800 debe exigir review en ColReview, got req=%v col=%s", c2.Evidence.ReviewRequired, c2.Column)
	}
}

func TestRFCVelocidad_PilotoVerifyCierreYRondaLigera(t *testing.T) {
	budget := 5.0
	provs := []providers.Info{
		{Name: "claude", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true, Budget: true}},
		{Name: "codex", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true, Budget: true}},
	}
	// 1) D1: PasoVerifyCierre cuando el unico pendiente es sin-cierre.
	cardCierre := Card{
		Slug:   "cierre",
		Column: ColReview,
		Item:   item.Item{Slug: "cierre", Auto: item.AutoHastaHumano, PresupuestoUSD: &budget},
		Evidence: CardEvidence{
			Source:           SourceWorktree,
			Verdict:          "green",
			FingerprintMatch: true,
			ReviewRequired:   true,
			ReviewID:         "rev-1",
			ReadyKind:        taskcmd.ReadySinCierre,
		},
		Missing: []string{"falta verify --cierre"},
	}
	d := Piloto(Estado{Tarjeta: cardCierre, Proveedores: provs})
	if d.Paso != PasoVerifyCierre || d.Regla != ReglaVerifyCierre {
		t.Fatalf("esperaba PasoVerifyCierre, got %+v", d)
	}

	// 2) C2: ronda_ligera_normal en tarjeta normal salta refutador/test-writer -> writer directo.
	actWriter := Action{
		ID: ActPedirWriter, Role: "writer", Enabled: true, BudgetUSD: &budget,
		Providers: []ProviderOption{{Name: "claude", OK: true, Budget: true, Default: true}},
	}
	actTW := Action{
		ID: ActPedirTestWriter, Role: "test-writer", Enabled: true, BudgetUSD: &budget,
		Providers: []ProviderOption{{Name: "claude", OK: true, Budget: true, Default: true}},
	}
	actRef := Action{
		ID: ActPedirRefutador, Role: "refutador", Enabled: true, BudgetUSD: &budget,
		Providers: []ProviderOption{{Name: "codex", OK: true, Budget: true, Default: true}},
	}
	bloq := []finding.Item{{Finding: finding.Finding{ID: "f1", Severity: "high", File: "a.go", Description: "bug"}}}
	sobres := []Sobre{
		{Record: envelope.Record{ID: "e1", Role: "writer", Provider: "claude", Status: envelope.StatusDeliverable}},
		{Record: envelope.Record{ID: "e2", Role: "reviewer", Provider: "codex", Status: envelope.StatusDeliverable}},
	}
	baseEstado := Estado{
		Tarjeta: Card{
			Slug:         "ligera",
			Column:       ColReview,
			Item:         item.Item{Slug: "ligera", Auto: item.AutoHastaHumano, PresupuestoUSD: &budget},
			Evidence:     CardEvidence{Source: SourceWorktree, Riesgo: riesgo.Normal},
			Actions:      []Action{actWriter},
			PilotActions: []Action{actRef, actTW, actWriter},
		},
		Sobres:      sobres,
		Reviews:     []reviewcmd.Record{{ID: "r1", Task: "ligera", Provider: "codex"}},
		Bloqueantes: bloq,
		Politica:    manifest.AutonomiaPolicy{RondasDeHallazgos: 2, RondaLigeraNormal: true},
		Proveedores: provs,
	}
	dLig := Piloto(baseEstado)
	if !dLig.Launch || dLig.Role != "writer" || dLig.Regla != ReglaRondaWriter || !strings.Contains(dLig.Pedido, "Ronda 1 (ligera)") {
		t.Fatalf("ronda ligera normal debio lanzar writer directo, got %+v", dLig)
	}

	// En riesgo alto, ronda_ligera_normal NUNCA se salta refutador/test-writer.
	altoEstado := baseEstado
	altoEstado.Tarjeta.Evidence.Riesgo = riesgo.Alto
	dAlto := Piloto(altoEstado)
	if !dAlto.Launch || dAlto.Role == "writer" {
		t.Fatalf("en riesgo alto nunca debe saltar al writer directo, got %+v", dAlto)
	}

	// Tras el writer de ronda ligera, writerDeRonda cierra hallazgos usando Citas.
	vRojoHallazgos := &verdict.Verdict{
		ID: "v-lig", Verdict: "red",
		Gates: []verdict.GateResult{
			{Name: "test", Required: true, Status: verdict.StatusPass},
			{Name: finding.GateName, Required: true, Status: verdict.StatusFail},
		},
	}
	cierreLigEstado := baseEstado
	cierreLigEstado.Sobres = append(sobres, Sobre{
		Record:    envelope.Record{ID: "e3", Role: "writer", Provider: "claude", Stage: "verify", Ronda: 1, Status: envelope.StatusNotDeliverable},
		Veredicto: vRojoHallazgos,
	})
	cierreLigEstado.Veredicto = vRojoHallazgos
	cierreLigEstado.Citas = map[string][]string{"f1": {"a_test.go"}}
	dCerrar := Piloto(cierreLigEstado)
	if dCerrar.Paso != PasoCerrarHallazgos || !strings.Contains(dCerrar.Evidencias["f1"], "ronda 1 (ligera)") {
		t.Fatalf("esperaba PasoCerrarHallazgos ligero, got %+v", dCerrar)
	}
	if sin := SinTestDeRonda(cierreLigEstado, 1); len(sin) != 0 {
		t.Fatalf("SinTestDeRonda debio ser vacio con cita en ronda ligera, got %v", sin)
	}
}

func TestRFCVelocidad_WriterPreguntasEnTablero(t *testing.T) {
	now := time.Now().UTC()
	ev := Evidence{
		Item:       item.Item{Slug: "wp1", Titulo: "Writer pausa", Tipo: "feature"},
		Source:     SourceWorktree,
		SpecExists: true,
		Criteria:   []string{"CA-1"},
		Approval:   approval.StatusApproved,
		Preguntas: &preguntas.Documento{
			Rol:          "writer",
			Ronda:        1,
			RespondidaEn: &now,
			Preguntas:    []preguntas.Pregunta{{ID: "P1", Texto: "Puerto?", Opciones: []string{"8080", "9090"}, Respuesta: "8080"}},
		},
		Providers: []providers.Info{{Name: "claude", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true}}},
	}
	c := Derive(ev)
	a, ok := c.Action(ActPedirWriter)
	if !ok {
		t.Fatalf("esperaba accion pedir-writer, got %+v", c.Actions)
	}
	if !strings.Contains(a.Pedido, "- P1 (Puerto?): 8080") {
		t.Fatalf("pedido del writer debio incluir respuestas de preguntas bloqueantes: %q", a.Pedido)
	}
}
