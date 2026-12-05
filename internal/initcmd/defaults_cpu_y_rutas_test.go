package initcmd

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/riesgo"
)

func assertAplicaEn(t *testing.T, gateName string, patrones, debenCoincidir, noDebenCoincidir []string) {
	t.Helper()
	if len(patrones) == 0 {
		t.Fatalf("gate %q: aplica_en no debe estar vacio", gateName)
	}
	for _, ruta := range debenCoincidir {
		if !riesgo.CoincideAlguno(patrones, ruta) {
			t.Errorf("gate %q: aplica_en %v deberia coincidir con %q", gateName, patrones, ruta)
		}
	}
	for _, ruta := range noDebenCoincidir {
		if riesgo.CoincideAlguno(patrones, ruta) {
			t.Errorf("gate %q: aplica_en %v NO deberia coincidir con %q", gateName, patrones, ruta)
		}
	}
}

func assertAusentesSinAplicaEn(t *testing.T, m *manifest.Manifest) {
	t.Helper()
	for name, g := range m.Gates {
		if g.CmdStr() == "" && len(g.AplicaEn) != 0 {
			t.Errorf("gate ausente %q (cmd == \"\") deberia tener aplica_en vacio, got %v", name, g.AplicaEn)
		}
	}
}

func cargarManifiesto(t *testing.T, dir string) *manifest.Manifest {
	t.Helper()
	m, err := manifest.Load(dir, profiles.Resolve)
	if err != nil {
		t.Fatalf("manifest.Load(%s): %v", dir, err)
	}
	return m
}

func TestInit_ConfiguraAplicaEnYHilosEnTodosLosStacks(t *testing.T) {
	t.Run("go", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "go.mod", "module example.com/demo\n\ngo 1.22\n", 0o644)
		veeEscribir(t, dir, ".golangci.yml", "linters:\n  enable:\n    - errcheck\n", 0o644)

		if _, err := veeCorrer(t, dir, "go"); err != nil {
			t.Fatalf("init go: %v", err)
		}
		m := cargarManifiesto(t, dir)

		testGate := m.Gates["test"]
		if !strings.Contains(testGate.CmdStr(), "-p {threads}") {
			t.Fatalf("test.cmd = %q, esperaba -p {threads}", testGate.CmdStr())
		}
		if diff := testGate.DiffCmdStr(); !strings.Contains(diff, "-p {threads}") || !strings.Contains(diff, "{packages}") {
			t.Fatalf("test.diff_cmd = %q, esperaba -p {threads} y {packages}", diff)
		}

		for _, name := range []string{"test", "static", "lint", "build"} {
			g, ok := m.Gates[name]
			if !ok || g.CmdStr() == "" {
				t.Fatalf("gate activo %q faltante o vacio: %+v", name, g)
			}
			assertAplicaEn(t, name, g.AplicaEn,
				[]string{"main.go", "internal/a/b.go", "go.mod"},
				[]string{"README.md", ".hoom/specs/x.md"},
			)
		}
		assertAusentesSinAplicaEn(t, m)
	})

	t.Run("laravel", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "artisan", "#!/usr/bin/env php\n", 0o644)
		veeEscribir(t, dir, "composer.json", `{
  "require-dev": {
    "pestphp/pest": "^3.0",
    "phpstan/phpstan": "^1.0",
    "laravel/pint": "^1.0"
  }
}`, 0o644)
		veeEscribir(t, dir, "tests/Arch/A.php", "<?php\n", 0o644)
		veeEscribir(t, dir, "package.json", `{
  "scripts": { "build": "vite build", "test": "vitest run" },
  "dependencies": { "vue": "^3.4.0" }
}`, 0o644)

		if _, err := veeCorrer(t, dir, "laravel"); err != nil {
			t.Fatalf("init laravel: %v", err)
		}
		m := cargarManifiesto(t, dir)

		for _, name := range []string{"test", "arch"} {
			assertAplicaEn(t, name, m.Gates[name].AplicaEn,
				[]string{"app/Models/User.php", "tests/Feature/A.php", "composer.json"},
				[]string{"README.md", ".hoom/specs/x.md", "resources/js/App.vue"},
			)
		}
		assertAplicaEn(t, "test", m.Gates["test"].AplicaEn,
			[]string{"resources/views/home.blade.php", "bootstrap/app.php"},
			nil,
		)
		assertAplicaEn(t, "build", m.Gates["build"].AplicaEn,
			[]string{"resources/js/App.vue", "package.json", "vite.config.ts"},
			[]string{"README.md", "app/Models/User.php"},
		)
		assertAusentesSinAplicaEn(t, m)
	})

	t.Run("node", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "package.json", `{
  "scripts": { "test": "vitest run", "build": "tsc && vite build" }
}`, 0o644)
		veeEscribir(t, dir, "tsconfig.json", "{}\n", 0o644)

		if _, err := veeCorrer(t, dir, "node"); err != nil {
			t.Fatalf("init node: %v", err)
		}
		m := cargarManifiesto(t, dir)

		if got := m.Gates["test"].CmdStr(); got != "npm test" {
			t.Fatalf("node test.cmd = %q, esperaba \"npm test\" sin --maxWorkers", got)
		}
		for _, name := range []string{"test", "static", "build"} {
			assertAplicaEn(t, name, m.Gates[name].AplicaEn,
				[]string{"src/app.ts", "lib/util.js", "package.json", "tsconfig.json"},
				[]string{"README.md", ".hoom/specs/x.md"},
			)
		}
		assertAusentesSinAplicaEn(t, m)
	})

	t.Run("python", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "pyproject.toml", `[project]
name = "demo"
version = "0.1.0"

[project.optional-dependencies]
dev = ["pytest", "mypy", "ruff"]

[tool.mypy]
strict = true

[tool.ruff]
line-length = 100
`, 0o644)

		if _, err := veeCorrer(t, dir, "python"); err != nil {
			t.Fatalf("init python: %v", err)
		}
		m := cargarManifiesto(t, dir)

		for _, name := range []string{"test", "static", "lint"} {
			assertAplicaEn(t, name, m.Gates[name].AplicaEn,
				[]string{"app.py", "src/pkg/mod.py", "pyproject.toml"},
				[]string{"README.md", ".hoom/specs/x.md"},
			)
		}
		assertAusentesSinAplicaEn(t, m)
	})

	t.Run("kmp-compose", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "settings.gradle.kts", "rootProject.name = \"demo\"\n", 0o644)
		veeEscribir(t, dir, "build.gradle.kts", `plugins {
    kotlin("multiplatform")
    id("org.jetbrains.compose")
    id("io.gitlab.arturbosch.detekt")
}
dependencies {
    // konsist
}
`, 0o644)

		if _, err := veeCorrer(t, dir, "kmp-compose"); err != nil {
			t.Fatalf("init kmp-compose: %v", err)
		}
		m := cargarManifiesto(t, dir)

		for _, name := range []string{"test", "build"} {
			if got := m.Gates[name].CmdStr(); !strings.Contains(got, "--max-workers={threads}") {
				t.Fatalf("kmp-compose %s.cmd = %q, esperaba --max-workers={threads}", name, got)
			}
		}
		for _, name := range []string{"test", "static", "arch", "build", "compose_lint"} {
			g, ok := m.Gates[name]
			if !ok || g.CmdStr() == "" {
				t.Fatalf("gate activo %q faltante o vacio: %+v", name, g)
			}
			assertAplicaEn(t, name, g.AplicaEn,
				[]string{"shared/src/commonMain/kotlin/App.kt", "build.gradle.kts", "gradle/libs.versions.toml"},
				[]string{"README.md", ".hoom/specs/x.md"},
			)
		}
		assertAusentesSinAplicaEn(t, m)
	})
}

func TestInit_ConsistenteConUpgradeDefaults(t *testing.T) {
	casos := []struct {
		nombre string
		perfil string
		setup  func(t *testing.T, dir string)
	}{
		{
			nombre: "go",
			perfil: "go",
			setup: func(t *testing.T, dir string) {
				veeEscribir(t, dir, "go.mod", "module example.com/demo\n\ngo 1.22\n", 0o644)
				veeEscribir(t, dir, ".golangci.yml", "linters:\n  enable:\n    - errcheck\n", 0o644)
			},
		},
		{
			nombre: "kmp-compose",
			perfil: "kmp-compose",
			setup: func(t *testing.T, dir string) {
				veeEscribir(t, dir, "settings.gradle.kts", "rootProject.name = \"demo\"\n", 0o644)
				veeEscribir(t, dir, "build.gradle.kts", `plugins {
    kotlin("multiplatform")
    id("org.jetbrains.compose")
    id("io.gitlab.arturbosch.detekt")
}
dependencies {
    // konsist
}
`, 0o644)
			},
		},
	}

	for _, tc := range casos {
		t.Run(tc.nombre, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			if _, err := veeCorrer(t, dir, tc.perfil); err != nil {
				t.Fatalf("init %s: %v", tc.perfil, err)
			}
			res, err := Upgrade(dir, UpgradeOptions{Defaults: true})
			if err != nil {
				t.Fatalf("Upgrade --defaults tras init %s: %v", tc.perfil, err)
			}
			if len(res.Added) != 0 || len(res.Updated) != 0 {
				t.Fatalf("init %s no es consistente con Upgrade --defaults: added=%v updated=%v", tc.perfil, res.Added, res.Updated)
			}
		})
	}
}

func TestUpgradeDefaults_GoHilosDiffCmdYAplicaEn(t *testing.T) {
	t.Run("optimiza_hilos_diff_cmd_y_aplica_en", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "hoom.yaml", `schema: hoom/v1
project: demo
profile: go
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "go test -race -timeout 20m ./..."
    diff_cmd: "go test -timeout 20m {packages}"
  lint:
    required: true
    cmd: "golangci-lint run ./..."
  build:
    required: true
    cmd: "go build ./..."
  security:
    required: true
    cmd: "sh .hoom/semgrep/gate.sh"
  mutation:
    required: false
    cmd: ""
`, 0o644)

		if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
			t.Fatalf("Upgrade --defaults: %v", err)
		}
		m := cargarManifiesto(t, dir)

		if got := m.Gates["test"].CmdStr(); !strings.Contains(got, "-p {threads}") {
			t.Fatalf("test.cmd = %q, esperaba -p {threads}", got)
		}
		if got := m.Gates["test"].DiffCmdStr(); !strings.Contains(got, "-p {threads}") || !strings.Contains(got, "{packages}") {
			t.Fatalf("test.diff_cmd = %q, esperaba -p {threads} y {packages}", got)
		}
		for _, name := range []string{"test", "lint", "build"} {
			if len(m.Gates[name].AplicaEn) == 0 {
				t.Fatalf("gate %q debia recibir aplica_en", name)
			}
		}
		if len(m.Gates["mutation"].AplicaEn) != 0 {
			t.Fatalf("gate ausente mutation no debia recibir aplica_en: %v", m.Gates["mutation"].AplicaEn)
		}
		if len(m.Gates["security"].AplicaEn) != 0 {
			t.Fatalf("gate security (sh .hoom/semgrep/gate.sh) no debia recibir aplica_en: %v", m.Gates["security"].AplicaEn)
		}

		res2, err := Upgrade(dir, UpgradeOptions{Defaults: true})
		if err != nil {
			t.Fatalf("segundo Upgrade --defaults: %v", err)
		}
		if len(res2.Added) != 0 || len(res2.Updated) != 0 {
			t.Fatalf("esperaba idempotencia, got added=%v updated=%v", res2.Added, res2.Updated)
		}
	})

	t.Run("crea_diff_cmd_cuando_falta", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "hoom.yaml", `schema: hoom/v1
project: demo
profile: go
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "go test -race ./..."
`, 0o644)

		if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
			t.Fatalf("Upgrade --defaults: %v", err)
		}
		m := cargarManifiesto(t, dir)

		if got := m.Gates["test"].CmdStr(); !strings.Contains(got, "-p {threads}") {
			t.Fatalf("test.cmd = %q, esperaba -p {threads}", got)
		}
		if got := m.Gates["test"].DiffCmdStr(); !strings.Contains(got, "-p {threads}") || !strings.Contains(got, "{packages}") {
			t.Fatalf("test.diff_cmd = %q, esperaba creacion con -p {threads} y {packages}", got)
		}

		res2, err := Upgrade(dir, UpgradeOptions{Defaults: true})
		if err != nil {
			t.Fatalf("segundo Upgrade --defaults: %v", err)
		}
		if len(res2.Added) != 0 || len(res2.Updated) != 0 {
			t.Fatalf("esperaba idempotencia, got added=%v updated=%v", res2.Added, res2.Updated)
		}
	})

	t.Run("preserva_existentes_compuestos_custom_y_comillas", func(t *testing.T) {
		casosCmd := []struct {
			nombre   string
			cmd      string
			checkCmd func(t *testing.T, got string)
		}{
			{
				nombre: "preserva_p_4_espacio",
				cmd:    "go test -p 4 -race ./...",
				checkCmd: func(t *testing.T, got string) {
					if got != "go test -p 4 -race ./..." || strings.Contains(got, "{threads}") {
						t.Fatalf("debia preservar -p 4: %q", got)
					}
				},
			},
			{
				nombre: "preserva_p_4_igual",
				cmd:    "go test -p=4 ./...",
				checkCmd: func(t *testing.T, got string) {
					if got != "go test -p=4 ./..." || strings.Contains(got, "{threads}") {
						t.Fatalf("debia preservar -p=4: %q", got)
					}
				},
			},
			{
				nombre: "preserva_compuesto",
				cmd:    "go test ./... && echo ok",
				checkCmd: func(t *testing.T, got string) {
					if got != "go test ./... && echo ok" || strings.Contains(got, "{threads}") {
						t.Fatalf("debia preservar comando compuesto: %q", got)
					}
				},
			},
			{
				nombre: "inserta_en_flags_con_comillas",
				cmd:    `go test -ldflags "-X main.ver=1" ./...`,
				checkCmd: func(t *testing.T, got string) {
					if !strings.Contains(got, "-p {threads}") {
						t.Fatalf("debia insertar -p {threads}: %q", got)
					}
					if !strings.Contains(got, `"-X main.ver=1"`) {
						t.Fatalf("debia preservar las comillas de -ldflags intactas: %q", got)
					}
				},
			},
		}

		for _, tc := range casosCmd {
			t.Run(tc.nombre, func(t *testing.T) {
				dir := t.TempDir()
				veeEscribir(t, dir, "hoom.yaml", fmt.Sprintf(`schema: hoom/v1
project: demo
profile: go
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: %q
    aplica_en: ["custom/**"]
`, tc.cmd), 0o644)

				if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
					t.Fatalf("Upgrade --defaults: %v", err)
				}
				m := cargarManifiesto(t, dir)
				tc.checkCmd(t, m.Gates["test"].CmdStr())
				if !slices.Equal(m.Gates["test"].AplicaEn, []string{"custom/**"}) {
					t.Fatalf("aplica_en custom debia preservarse, got %v", m.Gates["test"].AplicaEn)
				}
			})
		}
	})
}

func TestUpgradeDefaults_KMP_Laravel_Node_Python(t *testing.T) {
	t.Run("kmp", func(t *testing.T) {
		dir := t.TempDir()
		veeEscribir(t, dir, "hoom.yaml", `schema: hoom/v1
project: demo
profile: kmp-compose
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "./gradlew allTests --console=plain -q"
  build:
    required: true
    cmd: "./gradlew build --max-workers=4"
    aplica_en: ["shared/**"]
`, 0o644)

		if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
			t.Fatalf("Upgrade --defaults kmp: %v", err)
		}
		m := cargarManifiesto(t, dir)

		if got := m.Gates["test"].CmdStr(); !strings.Contains(got, "--max-workers={threads}") {
			t.Fatalf("kmp test.cmd = %q, esperaba --max-workers={threads}", got)
		}
		if len(m.Gates["test"].AplicaEn) == 0 {
			t.Fatalf("kmp test debia recibir aplica_en")
		}
		if got := m.Gates["build"].CmdStr(); got != "./gradlew build --max-workers=4" || strings.Contains(got, "{threads}") {
			t.Fatalf("kmp build debia preservar --max-workers=4: %q", got)
		}
		if !slices.Equal(m.Gates["build"].AplicaEn, []string{"shared/**"}) {
			t.Fatalf("kmp build debia preservar aplica_en custom: %v", m.Gates["build"].AplicaEn)
		}

		res2, err := Upgrade(dir, UpgradeOptions{Defaults: true})
		if err != nil {
			t.Fatalf("segundo Upgrade --defaults kmp: %v", err)
		}
		if len(res2.Added) != 0 || len(res2.Updated) != 0 {
			t.Fatalf("esperaba idempotencia kmp, got added=%v updated=%v", res2.Added, res2.Updated)
		}
	})

	t.Run("laravel", func(t *testing.T) {
		t.Run("pest_parallel_y_npm_build", func(t *testing.T) {
			dir := t.TempDir()
			veeEscribir(t, dir, "hoom.yaml", `schema: hoom/v1
project: demo
profile: laravel
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "vendor/bin/pest --parallel --colors=never"
  build:
    required: true
    cmd: "npm run build"
`, 0o644)
			if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
				t.Fatalf("Upgrade --defaults: %v", err)
			}
			m := cargarManifiesto(t, dir)
			if got := m.Gates["test"].CmdStr(); !strings.Contains(got, "--processes={threads}") {
				t.Fatalf("pest parallel debia recibir --processes={threads}: %q", got)
			}
			if len(m.Gates["test"].AplicaEn) == 0 || len(m.Gates["build"].AplicaEn) == 0 {
				t.Fatalf("test y build debian recibir aplica_en: test=%v build=%v", m.Gates["test"].AplicaEn, m.Gates["build"].AplicaEn)
			}
		})

		t.Run("artisan_parallel_y_composer_validate", func(t *testing.T) {
			dir := t.TempDir()
			veeEscribir(t, dir, "hoom.yaml", `schema: hoom/v1
project: demo
profile: laravel
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "php artisan test --parallel"
  build:
    required: true
    cmd: "composer validate"
`, 0o644)
			if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
				t.Fatalf("Upgrade --defaults: %v", err)
			}
			m := cargarManifiesto(t, dir)
			if got := m.Gates["test"].CmdStr(); !strings.Contains(got, "--processes={threads}") {
				t.Fatalf("artisan test --parallel debia recibir --processes={threads}: %q", got)
			}
			if len(m.Gates["test"].AplicaEn) == 0 || len(m.Gates["build"].AplicaEn) == 0 {
				t.Fatalf("test y build (composer validate) debian recibir aplica_en: test=%v build=%v", m.Gates["test"].AplicaEn, m.Gates["build"].AplicaEn)
			}
		})

		t.Run("no_duplica_processes_ni_altera_secuencial", func(t *testing.T) {
			dir := t.TempDir()
			veeEscribir(t, dir, "hoom.yaml", `schema: hoom/v1
project: demo
profile: laravel
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "vendor/bin/pest --parallel --processes=2"
  integration:
    required: false
    cmd: "vendor/bin/pest --colors=never"
`, 0o644)
			if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
				t.Fatalf("Upgrade --defaults: %v", err)
			}
			m := cargarManifiesto(t, dir)
			if got := m.Gates["test"].CmdStr(); got != "vendor/bin/pest --parallel --processes=2" || strings.Contains(got, "{threads}") {
				t.Fatalf("no debia duplicar --processes=2: %q", got)
			}
			if got := m.Gates["integration"].CmdStr(); got != "vendor/bin/pest --colors=never" {
				t.Fatalf("no debia alterar pest secuencial: %q", got)
			}
		})
	})

	t.Run("node", func(t *testing.T) {
		casos := []struct {
			nombre string
			cmd    string
			espera func(t *testing.T, got string)
		}{
			{
				nombre: "npx_vitest",
				cmd:    "npx vitest run",
				espera: func(t *testing.T, got string) {
					if !strings.Contains(got, "--maxWorkers={threads}") {
						t.Fatalf("debia agregar --maxWorkers={threads}: %q", got)
					}
				},
			},
			{
				nombre: "npx_no_install_vitest",
				cmd:    "npx --no-install vitest run",
				espera: func(t *testing.T, got string) {
					if !strings.Contains(got, "--maxWorkers={threads}") {
						t.Fatalf("debia agregar --maxWorkers={threads}: %q", got)
					}
				},
			},
			{
				nombre: "jest_bin",
				cmd:    "node_modules/.bin/jest",
				espera: func(t *testing.T, got string) {
					if !strings.Contains(got, "--maxWorkers={threads}") {
						t.Fatalf("debia agregar --maxWorkers={threads}: %q", got)
					}
				},
			},
			{
				nombre: "skip_maxWorkers_igual",
				cmd:    "npx vitest run --maxWorkers=2",
				espera: func(t *testing.T, got string) {
					if got != "npx vitest run --maxWorkers=2" {
						t.Fatalf("no debia modificar --maxWorkers=2: %q", got)
					}
				},
			},
			{
				nombre: "skip_max_workers_espacio",
				cmd:    "npx vitest run --max-workers 2",
				espera: func(t *testing.T, got string) {
					if got != "npx vitest run --max-workers 2" {
						t.Fatalf("no debia modificar --max-workers 2: %q", got)
					}
				},
			},
			{
				nombre: "skip_w_2",
				cmd:    "node_modules/.bin/jest -w 2",
				espera: func(t *testing.T, got string) {
					if got != "node_modules/.bin/jest -w 2" {
						t.Fatalf("no debia modificar -w 2: %q", got)
					}
				},
			},
			{
				nombre: "nunca_npm_test",
				cmd:    "npm test",
				espera: func(t *testing.T, got string) {
					if got != "npm test" {
						t.Fatalf("NUNCA debe modificar npm test: %q", got)
					}
				},
			},
			{
				nombre: "nunca_wrapper_npm_test",
				cmd:    "sh scripts/with-node.sh npm test",
				espera: func(t *testing.T, got string) {
					if got != "sh scripts/with-node.sh npm test" {
						t.Fatalf("NUNCA debe modificar wrapper de npm test: %q", got)
					}
				},
			},
		}

		for _, tc := range casos {
			t.Run(tc.nombre, func(t *testing.T) {
				dir := t.TempDir()
				veeEscribir(t, dir, "hoom.yaml", fmt.Sprintf(`schema: hoom/v1
project: demo
profile: node
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: %q
`, tc.cmd), 0o644)

				if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
					t.Fatalf("Upgrade --defaults node: %v", err)
				}
				m := cargarManifiesto(t, dir)
				tc.espera(t, m.Gates["test"].CmdStr())
			})
		}
	})

	t.Run("python", func(t *testing.T) {
		casos := []struct {
			nombre string
			cmd    string
			espera func(t *testing.T, got string)
		}{
			{
				nombre: "pytest_n_auto",
				cmd:    "pytest -n auto",
				espera: func(t *testing.T, got string) {
					if !strings.Contains(got, "-n {threads}") || strings.Contains(got, "auto") {
						t.Fatalf("debia reescribir -n auto a -n {threads}: %q", got)
					}
				},
			},
			{
				nombre: "uv_run_pytest_numprocesses_auto",
				cmd:    "uv run pytest --numprocesses=auto",
				espera: func(t *testing.T, got string) {
					if !strings.Contains(got, "--numprocesses={threads}") || strings.Contains(got, "auto") {
						t.Fatalf("debia reescribir --numprocesses=auto a --numprocesses={threads}: %q", got)
					}
				},
			},
			{
				nombre: "pytest_simple_intacto",
				cmd:    "pytest",
				espera: func(t *testing.T, got string) {
					if got != "pytest" {
						t.Fatalf("debia dejar pytest intacto: %q", got)
					}
				},
			},
			{
				nombre: "pytest_n_4_intacto",
				cmd:    "pytest -n 4",
				espera: func(t *testing.T, got string) {
					if got != "pytest -n 4" {
						t.Fatalf("debia dejar pytest -n 4 intacto: %q", got)
					}
				},
			},
		}

		for _, tc := range casos {
			t.Run(tc.nombre, func(t *testing.T) {
				dir := t.TempDir()
				veeEscribir(t, dir, "hoom.yaml", fmt.Sprintf(`schema: hoom/v1
project: demo
profile: python
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: %q
`, tc.cmd), 0o644)

				if _, err := Upgrade(dir, UpgradeOptions{Defaults: true}); err != nil {
					t.Fatalf("Upgrade --defaults python: %v", err)
				}
				m := cargarManifiesto(t, dir)
				tc.espera(t, m.Gates["test"].CmdStr())
			})
		}
	})

	t.Run("dry_run", func(t *testing.T) {
		dir := t.TempDir()
		original := `schema: hoom/v1
project: demo
profile: go
base_branch: main
policy: strict
gates:
  test:
    required: true
    cmd: "go test -race ./..."
`
		veeEscribir(t, dir, "hoom.yaml", original, 0o644)

		dry, err := Upgrade(dir, UpgradeOptions{Defaults: true, DryRun: true})
		if err != nil {
			t.Fatalf("Upgrade --defaults --dry-run: %v", err)
		}
		if len(dry.Updated) == 0 && len(dry.Added) == 0 {
			t.Fatalf("dry-run debia reportar cambios: %+v", dry)
		}
		if got := veeLeer(t, dir+"/hoom.yaml"); got != original {
			t.Fatalf("dry-run no debia modificar hoom.yaml")
		}
	})
}
