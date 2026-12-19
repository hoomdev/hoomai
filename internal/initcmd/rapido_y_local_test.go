package initcmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/entorno"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/providers"
)

func TestInit_IncluyeAutonomiaRutasUIyDDEVExclusivo(t *testing.T) {
	dir := t.TempDir()
	veeEscribir(t, dir, "artisan", "#!/usr/bin/env php\n", 0o644)
	veeEscribir(t, dir, ".ddev/config.yaml", "name: demo\n", 0o644)
	veeEscribir(t, dir, "composer.json", `{"require-dev":{"pestphp/pest":"^3.0"}}`, 0o644)

	if _, err := veeCorrer(t, dir, "laravel"); err != nil {
		t.Fatalf("init laravel con ddev: %v", err)
	}
	m, err := manifest.Load(dir, profiles.Resolve)
	if err != nil {
		t.Fatalf("manifest.Load: %v", err)
	}
	aut := m.AutonomiaOrDefault()
	if aut.Concurrencia != 2 || !aut.RondaLigeraNormal {
		t.Fatalf("init debio escribir autonomia rapida (concurrencia=2, ronda_ligera_normal=true), got %+v", aut)
	}
	if m.Rutas == nil || len(m.Rutas.ExcluirDeRiesgo) == 0 {
		t.Fatalf("init laravel debio incluir rutas.excluir_de_riesgo UI, got %+v", m.Rutas)
	}
	if !m.Gates["test"].IsExclusivo("test") {
		t.Fatalf("con .ddev/, gates.test debio quedar exclusivo: true, got %+v", m.Gates["test"])
	}
	// Consistencia con Upgrade --defaults: 0 cambios tras init.
	res, err := Upgrade(dir, UpgradeOptions{Defaults: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Added) != 0 || len(res.Updated) != 0 {
		t.Fatalf("init laravel+ddev debe ser consistente con upgrade --defaults, got added=%v updated=%v", res.Added, res.Updated)
	}
}

func TestUpgradeRapido_Umbral750LocalSingleCLIYCodexVentana(t *testing.T) {
	soloCodex := func() []providers.Info {
		return []providers.Info{
			{Name: "codex", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true, Budget: false}},
		}
	}
	dosCLIs := func() []providers.Info {
		return []providers.Info{
			{Name: "claude", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true, Budget: true}},
			{Name: "codex", Installed: true, Capabilities: providers.Capabilities{SystemPrompt: true, Budget: false}},
		}
	}

	t.Run("solo_codex_rapido_configura_todo_y_respeta_dry_run", func(t *testing.T) {
		dir := t.TempDir()
		original := `schema: hoom/v1
project: oceanbuild
profile: laravel
base_branch: main
policy: strict
review:
  provider: codex
  max_evidence_kib: 512
gates:
  test:
    required: true
    cmd: "vendor/bin/pest"
`
		veeEscribir(t, dir, "hoom.yaml", original, 0o644)
		veeEscribir(t, dir, ".ddev/config.yaml", "name: oceanbuild\n", 0o644)

		// Dry-run no toca hoom.yaml ni crea .hoom/local.yaml.
		dry, err := Upgrade(dir, UpgradeOptions{Rapido: true, DryRun: true, DetectProviders: soloCodex})
		if err != nil {
			t.Fatalf("dry-run rapido: %v", err)
		}
		if !dry.LocalUpdated || len(dry.LocalNotes) == 0 {
			t.Fatalf("dry-run debio reportar configuracion local: %+v", dry)
		}
		if _, err := os.Stat(filepath.Join(dir, ".hoom", "local.yaml")); !os.IsNotExist(err) {
			t.Fatalf("dry-run no debio crear .hoom/local.yaml")
		}
		if got := veeLeer(t, filepath.Join(dir, "hoom.yaml")); got != original {
			t.Fatalf("dry-run no debio modificar hoom.yaml")
		}

		// Corrida real con --rapido.
		res, err := Upgrade(dir, UpgradeOptions{Rapido: true, DetectProviders: soloCodex})
		if err != nil {
			t.Fatalf("Upgrade --rapido: %v", err)
		}
		if !res.LocalUpdated || !res.AgentsUpdated {
			t.Fatalf("esperaba LocalUpdated y AgentsUpdated: %+v", res)
		}
		m, err := manifest.Load(dir, profiles.Resolve)
		if err != nil {
			t.Fatalf("manifest.Load tras --rapido: %v", err)
		}
		if m.Review == nil || m.Review.UmbralProductoOrDefault() != 750 || m.Review.Provider != "codex" || m.Review.MaxEvidenceKiBOrDefault() != 512 {
			t.Fatalf("review debio fijar umbral_producto=750 preservando provider y max_evidence_kib: %+v", m.Review)
		}
		aut := m.AutonomiaOrDefault()
		if aut.Concurrencia != 2 || !aut.RondaLigeraNormal || aut.VentanaMax == nil || *aut.VentanaMax != 80 {
			t.Fatalf("autonomia con solo codex inesperada: %+v", aut)
		}
		if !m.Gates["test"].IsExclusivo("test") {
			t.Fatalf("gates.test con .ddev/ debio ser exclusivo: true")
		}
		if m.Rutas == nil || len(m.Rutas.ExcluirDeRiesgo) == 0 {
			t.Fatalf("rutas.excluir_de_riesgo faltante en laravel")
		}
		loc, err := entorno.LeerReview(dir)
		if err != nil || loc == nil || loc.SameProvider == nil || !*loc.SameProvider {
			t.Fatalf(".hoom/local.yaml debio quedar con review.same_provider=true, got %+v err=%v", loc, err)
		}

		// Idempotencia: segunda corrida no cambia nada.
		res2, err := Upgrade(dir, UpgradeOptions{Rapido: true, DetectProviders: soloCodex})
		if err != nil {
			t.Fatal(err)
		}
		if len(res2.Added) != 0 || len(res2.Updated) != 0 || res2.LocalUpdated {
			t.Fatalf("segundo --rapido debio ser idempotente, got added=%v updated=%v local=%v", res2.Added, res2.Updated, res2.LocalUpdated)
		}
	})

	t.Run("dos_clis_no_toca_local_yaml_ni_ventana_max", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "hoom.yaml", "schema: hoom/v1\nproject: demo\nprofile: go\nbase_branch: main\npolicy: strict\ngates:\n  test:\n    required: true\n    cmd: \"go test ./...\"\n", 0o644)

		res, err := Upgrade(dir, UpgradeOptions{Rapido: true, DetectProviders: dosCLIs})
		if err != nil {
			t.Fatalf("Upgrade --rapido con 2 CLIs: %v", err)
		}
		if res.LocalUpdated {
			t.Fatalf("con 2 CLIs no debio escribir .hoom/local.yaml: %+v", res)
		}
		if _, err := os.Stat(filepath.Join(dir, ".hoom", "local.yaml")); !os.IsNotExist(err) {
			t.Fatalf("con 2 CLIs no debio crear .hoom/local.yaml")
		}
		m, err := manifest.Load(dir, profiles.Resolve)
		if err != nil {
			t.Fatal(err)
		}
		if m.Review.UmbralProductoOrDefault() != 750 {
			t.Fatalf("umbral_producto=%d, want 750", m.Review.UmbralProductoOrDefault())
		}
		if m.Autonomia != nil && m.Autonomia.VentanaMax != nil {
			t.Fatalf("con 2 CLIs no debio forzar ventana_max: %+v", m.Autonomia)
		}
		if strings.Contains(veeLeer(t, filepath.Join(dir, "hoom.yaml")), "exclusivo: true") {
			t.Fatalf("en Go sin .ddev/, test no debio quedar exclusivo: true")
		}
	})
}
