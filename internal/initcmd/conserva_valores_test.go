package initcmd

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/providers"
)

const cvCabecera = `schema: hoom/v1
project: demo
profile: go
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "go test ./..."
`

func cvUpgrade(t *testing.T, yaml string, opt UpgradeOptions) (string, UpgradeResult, *manifest.Manifest) {
	t.Helper()
	dir := t.TempDir()
	veeEscribir(t, dir, "hoom.yaml", yaml, 0o644)
	opt.DetectProviders = func() []providers.Info { return nil }
	res, err := Upgrade(dir, opt)
	if err != nil {
		t.Fatalf("Upgrade %+v: %v", opt, err)
	}
	return dir, res, cargarManifiesto(t, dir)
}

// Los dos comandos conservan TODO lo que el proyecto ya declaro en agents y
// review, y avisan cada valor distinto del recomendado.
func TestUpgrade_ConservaAgentsYReviewYAvisaDiferencias(t *testing.T) {
	yaml := cvCabecera + `agents:
  arquitecto: { model: fuerte, effort: high, bajo: { model: medio, effort: medium } }
  designer: { model: fuerte, effort: high }
  writer: { provider: claude, model: medio, effort: high, budget_usd: 5, timeout: 1h, alto: { model: fuerte, effort: xhigh } }
  reviewer: { write: { allow: ["docs/**"] } }
review:
  model: fuerte
  effort: medium
  concurrencia: 2
  umbral_producto: 500
  max_evidence_kib: 576
`
	for nombre, opt := range map[string]UpgradeOptions{"defaults": {Defaults: true}, "rapido": {Rapido: true}} {
		t.Run(nombre, func(t *testing.T) {
			dir, res, m := cvUpgrade(t, yaml, opt)

			arq := m.RoleDefaults("arquitecto")
			if arq.Effort != "high" || arq.PorRiesgo["bajo"].Model != "medio" || arq.PorRiesgo["bajo"].Effort != "medium" {
				t.Fatalf("arquitecto debia conservarse con su nivel bajo: %+v", arq)
			}
			if d := m.RoleDefaults("designer"); d.Model != "fuerte" || d.Effort != "high" {
				t.Fatalf("designer debia conservarse: %+v", d)
			}
			w := m.Agents["writer"]
			if w.Provider != "claude" || w.Model != "medio" || w.Effort != "high" || w.BudgetUSD == nil || *w.BudgetUSD != 5 || w.Timeout != time.Hour {
				t.Fatalf("writer perdio valores: %+v", w)
			}
			if a := w.PorRiesgo["alto"]; a.Model != "fuerte" || a.Effort != "xhigh" {
				t.Fatalf("writer.alto debia conservarse: %+v", a)
			}
			if r := m.Agents["reviewer"]; !slices.Equal(r.Write.Allow, []string{"docs/**"}) {
				t.Fatalf("reviewer.write debia conservarse: %+v", r)
			}
			rv := m.Review
			if rv.Model != "fuerte" || rv.Effort != "medium" || rv.ConcurrenciaOrDefault() != 2 || rv.UmbralProductoOrDefault() != 500 || rv.MaxEvidenceKiBOrDefault() != 576 {
				t.Fatalf("review perdio valores: %+v", rv)
			}

			want := []string{
				"agents.designer.model: tienes fuerte, recomendado medio",
				"agents.designer.effort: tienes high, recomendado medium",
				"agents.writer.effort: tienes high, recomendado medium",
				"agents.writer.alto.effort: tienes xhigh, recomendado high",
				"review.model: tienes fuerte, recomendado medio",
				"review.effort: tienes medium, recomendado high",
				"review.concurrencia: tienes 2, recomendado 4",
			}
			if nombre == "rapido" {
				want = append(want, "review.umbral_producto: tienes 500, recomendado 750")
			}
			if !slices.Equal(res.Diferencias, want) {
				t.Fatalf("diferencias:\n got %q\nwant %q", res.Diferencias, want)
			}

			// Segunda corrida: nada cambia, y el aviso se repite.
			antes := veeLeer(t, filepath.Join(dir, "hoom.yaml"))
			res2, err := Upgrade(dir, UpgradeOptions{Defaults: opt.Defaults, Rapido: opt.Rapido, DetectProviders: func() []providers.Info { return nil }})
			if err != nil {
				t.Fatal(err)
			}
			if len(res2.Added)+len(res2.Updated) != 0 || veeLeer(t, filepath.Join(dir, "hoom.yaml")) != antes {
				t.Fatalf("debia ser idempotente: added=%v updated=%v", res2.Added, res2.Updated)
			}
			if !slices.Equal(res2.Diferencias, want) {
				t.Fatalf("la segunda corrida debia repetir las diferencias: %q", res2.Diferencias)
			}
		})
	}
}

// Un hoom.yaml como el que escribia v0.19.1 (niveles sin effort) recibe el
// effort de cada rol, sin diferencias que avisar.
func TestUpgrade_FijaElEffortQueFalta(t *testing.T) {
	_, res, m := cvUpgrade(t, cvCabecera+`agents:
  arquitecto: {model: fuerte}
  designer: {model: medio}
  scout: {model: barato}
  writer: {model: medio, alto: {model: fuerte}}
  test-writer: {model: medio, alto: {model: fuerte}}
  characterizer: {model: medio, alto: {model: fuerte}}
  analista: {model: medio}
  refutador: {model: medio, alto: {model: fuerte}}
`, UpgradeOptions{Rapido: true})
	cvEffortRecomendado(t, m)
	if len(res.Diferencias) != 0 {
		t.Fatalf("no habia nada distinto: %q", res.Diferencias)
	}
	if !slices.Contains(res.Updated, "agents") {
		t.Fatalf("debia reportar agents: %v", res.Updated)
	}
}

// hoom init y la seccion que agrega hoom upgrade traen el mismo effort.
func TestInitYUpgrade_EscribenElEffortPorRol(t *testing.T) {
	dir := t.TempDir()
	if _, err := veeCorrer(t, dir, "go"); err != nil {
		t.Fatal(err)
	}
	cvEffortRecomendado(t, cargarManifiesto(t, dir))
	for _, opt := range []UpgradeOptions{{}, {Defaults: true}, {Rapido: true}} {
		_, _, m := cvUpgrade(t, cvCabecera, opt)
		cvEffortRecomendado(t, m)
	}
}

func cvEffortRecomendado(t *testing.T, m *manifest.Manifest) {
	t.Helper()
	base := map[string]string{"arquitecto": "high", "designer": "medium", "scout": "low", "writer": "medium",
		"test-writer": "medium", "characterizer": "medium", "analista": "medium", "refutador": "medium"}
	for rol, want := range base {
		if got := m.RoleDefaults(rol).Effort; got != want {
			t.Errorf("%s.effort = %q, want %q", rol, got, want)
		}
	}
	for _, rol := range []string{"writer", "test-writer", "characterizer", "refutador"} {
		if a := m.RoleDefaults(rol).PorRiesgo["alto"]; a.Model != "fuerte" || a.Effort != "high" {
			t.Errorf("%s.alto = %+v, want fuerte/high", rol, a)
		}
	}
}

// Un valor propio del rol vale para todos los riesgos: completar `alto` con
// el recomendado lo cambiaria en silencio.
func TestUpgrade_NoCambiaEnRiesgoAltoElValorPropioDelRol(t *testing.T) {
	_, _, m := cvUpgrade(t, cvCabecera+`agents:
  writer: { model: mi-modelo }
  refutador: { model: medio, effort: max }
`, UpgradeOptions{Defaults: true})
	w := m.RoleDefaults("writer")
	if w.Model != "mi-modelo" || w.Effort != "medium" || w.PorRiesgo["alto"].Model != "" || w.PorRiesgo["alto"].Effort != "high" {
		t.Fatalf("writer: %+v", w)
	}
	r := m.RoleDefaults("refutador")
	if r.Effort != "max" || r.PorRiesgo["alto"].Effort != "" || r.PorRiesgo["alto"].Model != "fuerte" {
		t.Fatalf("refutador: %+v", r)
	}
}

// Secciones y roles vacios valen como ausentes, un alias no se toca por
// dentro y los comentarios del proyecto siguen ahi.
func TestUpgrade_VaciosAliasYComentarios(t *testing.T) {
	_, _, m := cvUpgrade(t, cvCabecera+"agents:\nreview:\n", UpgradeOptions{Defaults: true})
	cvEffortRecomendado(t, m)
	if m.Review == nil || m.Review.Model != "medio" || m.Review.ConcurrenciaOrDefault() != 4 {
		t.Fatalf("review vacia debia completarse: %+v", m.Review)
	}

	dir, res, m := cvUpgrade(t, cvCabecera+`agents:
  # el writer cuida pagos
  writer:
    model: &propio opus # elegido a mano
    effort:
  scout: null
  analista: { model: *propio }
`, UpgradeOptions{Defaults: true})
	if w := m.RoleDefaults("writer"); w.Model != "opus" || w.Effort != "medium" {
		t.Fatalf("writer: %+v", w)
	}
	if s := m.RoleDefaults("scout"); s.Model != "barato" || s.Effort != "low" {
		t.Fatalf("scout null debia completarse: %+v", s)
	}
	if a := m.RoleDefaults("analista"); a.Model != "opus" {
		t.Fatalf("analista: %+v", a)
	}
	if !slices.Contains(res.Diferencias, "agents.analista.model: tienes opus, recomendado medio") {
		t.Fatalf("diferencias: %q", res.Diferencias)
	}
	y := veeLeer(t, filepath.Join(dir, "hoom.yaml"))
	for _, c := range []string{"# el writer cuida pagos", "# elegido a mano"} {
		if !strings.Contains(y, c) {
			t.Fatalf("se perdio el comentario %q:\n%s", c, y)
		}
	}
}
