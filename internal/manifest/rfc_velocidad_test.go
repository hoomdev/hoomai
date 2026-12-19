package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRFCVelocidad_ManifestExtensions(t *testing.T) {
	dir := t.TempDir()
	yml := `schema: hoom/v1
project: demo
profile: go
policy: strict
base_branch: main
gates:
  test:
    cmd: "go test ./..."
  lint:
    cmd: "golangci-lint run"
    exclusivo: true
  mutation:
    cmd: "echo mut"
    exclusivo: false
rutas:
  de_riesgo:
    - "**/auth/**"
  excluir_de_riesgo:
    - "**/auth/ui/**"
findings:
  block_on: high
autonomia:
  reintentos_ante_rojo: 1
  rondas_de_hallazgos: 2
  concurrencia: 3
  preparar_specs: true
  ronda_ligera_normal: true
review:
  umbral_producto: 800
`
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := LoadWithoutBaseCheck(dir, nil)
	if err != nil {
		t.Fatalf("Load fallo: %v", err)
	}
	if m.Gates["test"].IsExclusivo("test") {
		t.Fatal("test debe ser no exclusivo por defecto")
	}
	if !m.Gates["lint"].IsExclusivo("lint") {
		t.Fatal("lint con exclusivo: true debe ser exclusivo")
	}
	if m.Gates["mutation"].IsExclusivo("mutation") {
		t.Fatal("mutation con exclusivo: false debe respetar false")
	}
	if !(Gate{}).IsExclusivo("mutation") {
		t.Fatal("mutation sin exclusivo debe ser exclusivo por defecto")
	}
	if m.Rutas == nil || len(m.Rutas.ExcluirDeRiesgo) != 1 || m.Rutas.ExcluirDeRiesgo[0] != "**/auth/ui/**" {
		t.Fatalf("excluir_de_riesgo inesperado: %+v", m.Rutas)
	}
	aut := m.AutonomiaOrDefault()
	if aut.Concurrencia != 3 || !aut.PrepararSpecs || !aut.RondaLigeraNormal {
		t.Fatalf("autonomia inesperada: %+v", aut)
	}
	if got := m.Review.UmbralProductoOrDefault(); got != 800 {
		t.Fatalf("umbral_producto=%d, want 800", got)
	}
	if got := (*ReviewPolicy)(nil).UmbralProductoOrDefault(); got != 400 {
		t.Fatalf("umbral por defecto=%d, want 400", got)
	}
}

func TestRFCVelocidad_UmbralProductoInvalido(t *testing.T) {
	if _, err := ParseReview([]byte("review:\n  umbral_producto: 0\n")); err == nil {
		t.Fatal("esperaba error con umbral_producto: 0")
	}
	if _, err := ParseReview([]byte("review:\n  umbral_producto: -5\n")); err == nil {
		t.Fatal("esperaba error con umbral_producto negativo")
	}
}
