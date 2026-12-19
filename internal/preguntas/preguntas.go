// Package preguntas manages structured design questions that a spec-writing
// role (arquitecto, analista) can leave in .hoom/specs/<slug>.preguntas.yaml
// instead of guessing ambiguous requirements.
//
// Keeping questions as a small YAML artifact on disk solves three problems at
// once: it works identically across Claude Code, Codex and any future CLI
// (no proprietary interactive protocol), it keeps .hoom/runs/*.jsonl light
// (clip(300) stays untouched), and it bounds interaction to a single round so
// token and time optimizations are preserved.
package preguntas

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"gopkg.in/yaml.v3"
)

const (
	// MaxRonda caps question rounds per card by default to prevent unbounded back-and-forth.
	MaxRonda = 1
	// MaxRondaAmpliada is the cap when a person explicitly authorizes one extra
	// clarification round (permitir_otra_ronda: true).
	MaxRondaAmpliada = 2
	// MaxPreguntas caps how many questions one round may ask.
	MaxPreguntas = 6
	// CacheCaliente is the window during which --resume reuses a warm prompt cache.
	CacheCaliente = 4 * time.Minute
)

// Pregunta is one closed (or open-with-options) design decision for the human.
type Pregunta struct {
	ID          string   `yaml:"id" json:"id"`
	Texto       string   `yaml:"texto" json:"texto"`
	Opciones    []string `yaml:"opciones,omitempty" json:"opciones"`
	Recomendada string   `yaml:"recomendada,omitempty" json:"recomendada,omitempty"`
	Respuesta   string   `yaml:"respuesta,omitempty" json:"respuesta,omitempty"`
}

// SubtareaPropuesta is an optional split suggestion the role proposes for the
// person to turn into child items via the board or CLI.
type SubtareaPropuesta struct {
	Slug      string   `yaml:"slug,omitempty" json:"slug,omitempty"`
	Titulo    string   `yaml:"titulo" json:"titulo"`
	Tipo      string   `yaml:"tipo,omitempty" json:"tipo,omitempty"`
	Prioridad string   `yaml:"prioridad,omitempty" json:"prioridad,omitempty"`
	Riesgo    string   `yaml:"riesgo,omitempty" json:"riesgo,omitempty"`
	Pedido    string   `yaml:"pedido,omitempty" json:"pedido,omitempty"`
	DependeDe []string `yaml:"depende_de,omitempty" json:"depende_de,omitempty"`
}

// Documento is the full contents of .hoom/specs/<slug>.preguntas.yaml.
type Documento struct {
	Ronda               int                 `yaml:"ronda" json:"ronda"`
	Rol                 string              `yaml:"rol,omitempty" json:"rol,omitempty"`
	Resumen             string              `yaml:"resumen,omitempty" json:"resumen,omitempty"`
	Preguntas           []Pregunta          `yaml:"preguntas" json:"preguntas"`
	SubtareasPropuestas []SubtareaPropuesta `yaml:"subtareas_propuestas,omitempty" json:"subtareas_propuestas,omitempty"`
	Nota                string              `yaml:"nota,omitempty" json:"nota,omitempty"`
	PermitirOtraRonda   bool                `yaml:"permitir_otra_ronda,omitempty" json:"permitir_otra_ronda,omitempty"`
	RespondidaPor       string              `yaml:"respondida_por,omitempty" json:"respondida_por,omitempty"`
	RespondidaEn        *time.Time          `yaml:"respondida_en,omitempty" json:"respondida_en,omitempty"`
}

// RelPath is the path relative to the tree root, with slashes.
func RelPath(slug string) string {
	return ".hoom/specs/" + slug + ".preguntas.yaml"
}

// Path is the absolute/joined path under dir.
func Path(dir, slug string) string {
	return filepath.Join(dir, ".hoom", "specs", slug+".preguntas.yaml")
}

// Parse validates a questions document strictly.
func Parse(raw []byte) (Documento, error) {
	var doc Documento
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return Documento{}, fmt.Errorf("preguntas ilegibles: %v", err)
	}
	if doc.Ronda == 0 {
		doc.Ronda = 1
	}
	maxRonda := MaxRonda
	if doc.PermitirOtraRonda {
		maxRonda = MaxRondaAmpliada
	}
	if doc.Ronda < 1 || doc.Ronda > maxRonda {
		return Documento{}, fmt.Errorf("ronda %d fuera de rango (maximo %d ronda por spec)", doc.Ronda, maxRonda)
	}
	doc.Rol = strings.TrimSpace(doc.Rol)
	if len(doc.Preguntas) == 0 && len(doc.SubtareasPropuestas) == 0 {
		return Documento{}, fmt.Errorf("el archivo de preguntas no contiene preguntas ni subtareas_propuestas")
	}
	if len(doc.Preguntas) > MaxPreguntas {
		return Documento{}, fmt.Errorf("demasiadas preguntas (%d; maximo %d por ronda)", len(doc.Preguntas), MaxPreguntas)
	}
	doc.Resumen = strings.TrimSpace(doc.Resumen)
	doc.Nota = strings.TrimSpace(doc.Nota)
	seen := map[string]bool{}
	for i := range doc.Preguntas {
		p := &doc.Preguntas[i]
		p.ID = strings.TrimSpace(p.ID)
		p.Texto = strings.TrimSpace(p.Texto)
		p.Recomendada = strings.TrimSpace(p.Recomendada)
		p.Respuesta = strings.TrimSpace(p.Respuesta)
		if p.ID == "" {
			p.ID = fmt.Sprintf("P-%d", i+1)
		}
		if seen[p.ID] {
			return Documento{}, fmt.Errorf("pregunta repetida: %s", p.ID)
		}
		seen[p.ID] = true
		if p.Texto == "" {
			return Documento{}, fmt.Errorf("pregunta %s sin texto", p.ID)
		}
		var opts []string
		for _, o := range p.Opciones {
			if o = strings.TrimSpace(o); o != "" {
				opts = append(opts, o)
			}
		}
		if opts == nil {
			opts = []string{}
		}
		p.Opciones = opts
	}
	for i := range doc.SubtareasPropuestas {
		s := &doc.SubtareasPropuestas[i]
		s.Titulo = strings.TrimSpace(s.Titulo)
		s.Slug = strings.TrimSpace(s.Slug)
		s.Pedido = strings.TrimSpace(s.Pedido)
		if s.Titulo == "" {
			return Documento{}, fmt.Errorf("subtareas_propuestas[%d]: falta titulo", i)
		}
		if s.Slug != "" && !item.ValidSlug(s.Slug) {
			return Documento{}, fmt.Errorf("subtareas_propuestas[%d]: slug invalido %q", i, s.Slug)
		}
	}
	if doc.RespondidaEn != nil {
		t := doc.RespondidaEn.UTC()
		doc.RespondidaEn = &t
	}
	return doc, nil
}

// Load reads .hoom/specs/<slug>.preguntas.yaml under dir. When the file does
// not exist it returns (zero, false, nil).
func Load(dir, slug string) (Documento, bool, error) {
	if !item.ValidSlug(slug) {
		return Documento{}, false, nil
	}
	raw, err := os.ReadFile(Path(dir, slug))
	if errors.Is(err, os.ErrNotExist) {
		return Documento{}, false, nil
	}
	if err != nil {
		return Documento{}, true, err
	}
	doc, err := Parse(raw)
	if err != nil {
		return Documento{}, true, err
	}
	return doc, true, nil
}

// Esperando reports whether the document is still waiting for the person's
// answers.
func (d Documento) Esperando() bool {
	return d.RespondidaEn == nil && (len(d.Preguntas) > 0 || len(d.SubtareasPropuestas) > 0)
}

// Respondida reports whether a person has already submitted answers.
func (d Documento) Respondida() bool {
	return d.RespondidaEn != nil
}

// Pendientes counts unanswered questions (0 once the document is answered).
func (d Documento) Pendientes() int {
	if d.RespondidaEn != nil {
		return 0
	}
	n := 0
	for _, p := range d.Preguntas {
		if strings.TrimSpace(p.Respuesta) == "" {
			n++
		}
	}
	return n
}

// Responder records a human's answers to .hoom/specs/<slug>.preguntas.yaml.
// It refuses when invoked inside a role's run (rol != "") and requires an
// answer for every question in the document.
func Responder(dir, slug string, respuestas map[string]string, nota, rol string) (Documento, error) {
	return ResponderConOpciones(dir, slug, respuestas, nota, rol, false)
}

// ResponderConOpciones is Responder with the explicit human opt-in to allow
// one additional clarification round (ronda 2, PermitirOtraRonda).
func ResponderConOpciones(dir, slug string, respuestas map[string]string, nota, rol string, permitirOtraRonda bool) (Documento, error) {
	if strings.TrimSpace(rol) != "" {
		return Documento{}, fmt.Errorf("las preguntas las responde una persona, no un rol")
	}
	if !item.ValidSlug(slug) {
		return Documento{}, fmt.Errorf("slug invalido %q: minusculas, numeros y guiones", slug)
	}
	doc, ok, err := Load(dir, slug)
	if err != nil {
		return Documento{}, err
	}
	if !ok {
		return Documento{}, fmt.Errorf("no hay preguntas pendientes para %q (%s)", slug, RelPath(slug))
	}
	for i := range doc.Preguntas {
		p := &doc.Preguntas[i]
		v := strings.TrimSpace(respuestas[p.ID])
		if v == "" {
			return Documento{}, fmt.Errorf("falta respuesta para %s (%s)", p.ID, p.Texto)
		}
		p.Respuesta = v
	}
	if strings.TrimSpace(nota) != "" {
		doc.Nota = strings.TrimSpace(nota)
	}
	if permitirOtraRonda && doc.Ronda < MaxRondaAmpliada {
		doc.PermitirOtraRonda = true
	}
	now := time.Now().UTC().Truncate(time.Second)
	doc.RespondidaPor = gitx.Identity(dir)
	doc.RespondidaEn = &now
	raw, err := encode(doc)
	if err != nil {
		return Documento{}, err
	}
	if err := hoomfs.AtomicWrite(Path(dir, slug), raw, 0o644); err != nil {
		return Documento{}, err
	}
	return doc, nil
}

// BloqueRespuestas formats the answered decisions compactly to inject into the
// architect's next prompt without wasting tokens.
func (d Documento) BloqueRespuestas() string {
	if !d.Respondida() {
		return ""
	}
	var b strings.Builder
	b.WriteString("Decisiones respondidas por la persona (ronda ")
	fmt.Fprintf(&b, "%d):\n", d.Ronda)
	for _, p := range d.Preguntas {
		fmt.Fprintf(&b, "- %s (%s): %s\n", p.ID, p.Texto, p.Respuesta)
	}
	if d.Nota != "" {
		fmt.Fprintf(&b, "Nota de la persona: %s\n", d.Nota)
	}
	return strings.TrimRight(b.String(), "\n")
}

func encode(doc Documento) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
