package reviewcmd

import (
	"reflect"
	"testing"

	"github.com/hoomdev/hoomai/internal/entorno"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/riesgo"
)

func TestReglaDeLentesConUmbral(t *testing.T) {
	files := []string{"app/service.go"}

	// Con umbral 800, 600 lineas siguen con 1 lente.
	l, mot, err := ReglaDeLentesConUmbral(files, 600, riesgo.Normal, "", 800)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(l, []string{LenteDominante}) || mot != MotivoEstandar {
		t.Fatalf("600 <= 800 debio dar 1 lente estandar, got %v (%q)", l, mot)
	}

	// Con umbral 800, 850 lineas pasan a 2 lentes nombrando >800.
	l, mot, err = ReglaDeLentesConUmbral(files, 850, riesgo.Normal, "", 800)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(l, LentesNormalGrande) || mot != "850 lineas de producto (>800): risk y reliability" {
		t.Fatalf("850 > 800 inesperado: %v (%q)", l, mot)
	}

	// Con umbral por defecto (400), mantiene MotivoProductoGrande exacto.
	l, mot, err = ReglaDeLentesConUmbral(files, 450, riesgo.Normal, "", 400)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(l, LentesNormalGrande) || mot != "450 lineas de producto (>400): risk y reliability" {
		t.Fatalf("default 400 inesperado: %v (%q)", l, mot)
	}
}

func TestIndependenciaDe(t *testing.T) {
	cases := []struct {
		cross, wModel, rModel, want string
	}{
		{CrossYes, "sonnet", "gpt-5", IndepCruzada},
		{CrossDeclared, "", "gpt-5", IndepCruzadaDeclarada},
		{CrossNo, "sonnet", "opus", IndepMismoProviderOtroModelo},
		{CrossNo, "sonnet", "sonnet", IndepMismoProviderMismoModelo},
		{CrossNo, "", "", IndepMismoProviderMismoModelo},
		{CrossUnknown, "", "opus", IndepDesconocida},
	}
	for _, tc := range cases {
		if got := independenciaDe(tc.cross, tc.wModel, tc.rModel); got != tc.want {
			t.Errorf("independenciaDe(%q,%q,%q)=%q, want %q", tc.cross, tc.wModel, tc.rModel, got, tc.want)
		}
	}
}

func TestResolveOptions_Precedencia(t *testing.T) {
	tr := true
	fl := false
	loc := &entorno.ReviewLocal{Provider: "gemini", Model: "local-mod", SameProvider: &tr}
	base := &manifest.ReviewPolicy{Provider: "codex", Model: "base-mod", SameProvider: &fl}

	// local.yaml aplica cuando ni explicit ni card ni base lo fijan.
	got := resolveOptions(Options{}, "", "", nil, loc)
	if got.Provider != "gemini" || got.Model != "local-mod" || !got.SameProvider {
		t.Fatalf("solo local.yaml inesperado: %+v", got)
	}

	// base hoom.yaml gana a local.yaml (incluyendo same_provider: false).
	got = resolveOptions(Options{}, "", "", base, loc)
	if got.Provider != "codex" || got.Model != "base-mod" || got.SameProvider {
		t.Fatalf("base > local inesperado: %+v", got)
	}

	// tarjeta gana a base hoom.yaml (y si base no prohibio same_provider, autoriza el pin).
	got = resolveOptions(Options{}, "claude", "opus", &manifest.ReviewPolicy{Provider: "codex", Model: "base-mod"}, loc)
	if got.Provider != "claude" || got.Model != "opus" || !got.SameProvider {
		t.Fatalf("card > base inesperado: %+v", got)
	}

	// explicit gana a todo.
	got = resolveOptions(Options{Provider: "opencode", Model: "exp-mod", SameProvider: false, SameProviderSet: true}, "claude", "opus", base, loc)
	if got.Provider != "opencode" || got.Model != "exp-mod" || got.SameProvider {
		t.Fatalf("explicit > card inesperado: %+v", got)
	}
}
