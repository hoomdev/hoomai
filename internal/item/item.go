// Package item is the card of the visual cabin as a FILE a person writes:
// .hoom/items/<slug>.yaml, one file per item, versioned in Git with the same
// pattern as .hoom/findings/ — two people adding items on two machines never
// write the same file. An item holds what a person decides (title, kind,
// priority, the request for the architect, a budget) and nothing that could
// move the card: its column is a function of the evidence (see boardcmd), so
// a key like `columna:` makes the file invalid instead of being obeyed.
//
// One key is not a person's: `historico`, which only `hoom item backfill`
// writes, on a card from before the cabin. It does not move the card
// either: it says which evidence to look at (a verdict, or the task's
// findings), and the card is in Hecho only while that evidence holds it.
//
// The slug is the file name and the card's only identity for its whole life:
// it is also the spec's name (.hoom/specs/<slug>.md) and the task's
// (`hoom task start <slug>`).
package item

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/riesgo"
	"github.com/hoomdev/hoomai/internal/tarjetas"
	"gopkg.in/yaml.v3"
)

// DirName is where the items live, under .hoom/.
const DirName = "items"

// MaxSlug bounds a slug's length.
const MaxSlug = 64

// Vocabularies, in the order the usage prints them.
var (
	Tipos       = []string{"feature", "bug", "refactor", "seguridad", "docs", "test", "prototipo"}
	Prioridades = []string{"alta", "media", "baja"}
)

// AutoHastaHumano is the only value of `auto`: the belt runs until a person
// has to act (a purple column), a red, or the end of the budget.
const AutoHastaHumano = "hasta-humano"

// Autos is the vocabulary of `auto`.
var Autos = []string{AutoHastaHumano}

// Defaults of `hoom item add`.
const (
	DefaultTipo      = "feature"
	DefaultPrioridad = "media"
)

// Item is one card. Slug is the file name: outside the YAML, inside the JSON.
// hecho_en and commit_final are written by `hoom task done`, never by an
// agent (the envelope's floor forbids any change under .hoom/items/).
type Item struct {
	Slug      string `yaml:"-" json:"slug"`
	Titulo    string `yaml:"titulo" json:"titulo"`
	Tipo      string `yaml:"tipo" json:"tipo"`
	Prioridad string `yaml:"prioridad" json:"prioridad"`
	// Riesgo is the riesgo a person declares for the card: one of
	// riesgo.Vocabulario (see package riesgo). The key is optional: Parse
	// gives riesgo.Normal when it is missing, and "" in an Item built by
	// hand reads as Normal too. Normal is the absence of the key: hoom never
	// writes `riesgo: normal` (Add, SetRiesgo and every rewrite of the file
	// leave the key out for it). Only a person changes it (`hoom item add
	// --riesgo`, `hoom item set`); the envelope's floor already forbids any
	// change under .hoom/items/ to a role.
	Riesgo string `yaml:"riesgo,omitempty" json:"riesgo,omitempty"`
	// RiesgoPor and RiesgoEn (riesgo-efectivo-y-tamano) say who changed the
	// riesgo last and when: the `user.name <user.email>` of git
	// (gitx.Identity, like CreadoPor) and the time in UTC, written as RFC
	// 3339. `hoom item set <slug> --riesgo r` writes both whenever it
	// changes the riesgo (SetRiesgo, Cambiar), also with r normal, which
	// leaves the file without `riesgo` but with them. Parse accepts both
	// keys; no other verb writes them.
	RiesgoPor string     `yaml:"riesgo_por,omitempty" json:"riesgo_por,omitempty"`
	RiesgoEn  *time.Time `yaml:"riesgo_en,omitempty" json:"riesgo_en,omitempty"`
	// TopePalabras and TopeCriterios (proporcion-por-riesgo) are the card's
	// own tope of its spec: the most words and the most criteria its spec
	// may have, over spec.topes.<riesgo> of hoom.yaml for this card only
	// (spec.Calibre). nil = the card has none (hoom.yaml's counts); 0 = sin
	// tope for this card, even when hoom.yaml has one. Parse accepts an
	// integer >= 0; anything else is the error
	// `tope_palabras tiene que ser un entero mayor o igual que 0` (or
	// `tope_criterios`).
	TopePalabras  *int `yaml:"tope_palabras,omitempty" json:"tope_palabras,omitempty"`
	TopeCriterios *int `yaml:"tope_criterios,omitempty" json:"tope_criterios,omitempty"`
	// TopeMotivo, TopePor and TopeEn say why, who and when a person last
	// changed the card's tope: the --motivo of `hoom item set`, the
	// `user.name <user.email>` of git (gitx.Identity, like RiesgoPor) and
	// the time in UTC, written as RFC 3339. Only Cambiar writes them, with
	// a tope; Parse accepts the three keys. The history of the tope is the
	// item's in git.
	TopeMotivo     string     `yaml:"tope_motivo,omitempty" json:"tope_motivo,omitempty"`
	TopePor        string     `yaml:"tope_por,omitempty" json:"tope_por,omitempty"`
	TopeEn         *time.Time `yaml:"tope_en,omitempty" json:"tope_en,omitempty"`
	Pedido         string     `yaml:"pedido,omitempty" json:"pedido"`
	CreadoPor      string     `yaml:"creado_por" json:"creado_por"`
	CreadoEn       time.Time  `yaml:"creado_en" json:"creado_en"`
	PresupuestoUSD *float64   `yaml:"presupuesto_usd,omitempty" json:"presupuesto_usd,omitempty"`
	HechoEn        *time.Time `yaml:"hecho_en,omitempty" json:"hecho_en,omitempty"`
	CommitFinal    string     `yaml:"commit_final,omitempty" json:"commit_final,omitempty"`
	// Sesiones are the interactive sessions opened on the card's workspace
	// (`hoom cockpit --task`, "Abrir sesion" in the Studio): the DECLARED
	// writers `hoom review` reads. Written by a person's tool, never by an
	// agent (the envelope's floor forbids .hoom/items/).
	Sesiones []Sesion `yaml:"sesiones,omitempty" json:"sesiones,omitempty"`
	// Auto turns on the cabin's belt for this card (only value:
	// AutoHastaHumano). It never moves the card: it lets the Studio ask the
	// next role of the fixed table after a successful envelope.
	Auto string `yaml:"auto,omitempty" json:"auto,omitempty"`
	// Historico says which evidence holds a card that predates the cabin:
	// "veredicto <id>" (the green complete verdict of its spec, integrated
	// in the base) or "hallazgos" (a task without spec whose blocking
	// findings are all closed). Only `hoom item backfill` writes it. It never
	// moves the card by itself: the board puts the card in Hecho while that
	// evidence still holds (historia-en-el-tablero).
	Historico string `yaml:"historico,omitempty" json:"historico,omitempty"`
	// DependeDe lists slugs of items that should reach Hecho before this card
	// starts. Pure metadata computed deterministically by the board (0 tokens).
	DependeDe []string `yaml:"depende_de,omitempty" json:"depende_de,omitempty"`
	// Padre optionally names the parent item slug this subtask was split from.
	Padre string `yaml:"padre,omitempty" json:"padre,omitempty"`
	// ReviewerProvider and ReviewerModel optionally pin the reviewer CLI and
	// model/level for this card. Empty means automatic (another provider when
	// installed, or hoom.yaml / .hoom/local.yaml). Only a person sets them;
	// reviewcmd and boardcmd always read them from the main checkout.
	ReviewerProvider string `yaml:"reviewer_provider,omitempty" json:"reviewer_provider,omitempty"`
	ReviewerModel    string `yaml:"reviewer_model,omitempty" json:"reviewer_model,omitempty"`
}

// MarshalJSON emits the item with its riesgo left out when it is
// riesgo.Normal: normal is the absence of the key, in JSON as in the file.
func (it Item) MarshalJSON() ([]byte, error) {
	type plano Item // sin el metodo: evita la recursion
	if it.Riesgo == riesgo.Normal {
		it.Riesgo = ""
	}
	return json.Marshal(plano(it))
}

// HistoricoHallazgos is the Historico of a task without spec held by its
// closed findings.
const HistoricoHallazgos = "hallazgos"

// HistoricoVeredicto is the Historico of a card held by verdict id.
func HistoricoVeredicto(id string) string { return "veredicto " + id }

// LeerHistorico reads a Historico: the verdict id it names, or hallazgos,
// and whether it is one of the two shapes at all.
func LeerHistorico(s string) (veredicto string, hallazgos bool, ok bool) {
	if s == HistoricoHallazgos {
		return "", true, true
	}
	id, es := strings.CutPrefix(s, "veredicto ")
	if !es || !idHistorico.MatchString(id) {
		return "", false, false
	}
	return id, false, true
}

// idHistorico is the shape of the id a Historico names: the characters of a
// verdict id, never a space or a line break that would carry text into a
// message.
var idHistorico = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Sesion is one interactive session opened on the card's workspace.
type Sesion struct {
	Provider   string    `yaml:"provider" json:"provider"`
	AbiertaPor string    `yaml:"abierta_por,omitempty" json:"abierta_por"`
	AbiertaEn  time.Time `yaml:"abierta_en" json:"abierta_en"`
}

// Draft is what `hoom item add` asks for before hoom stamps it (identity,
// time). Empty Tipo/Prioridad take the defaults; empty Slug is Slugify(Titulo).
type Draft struct {
	Titulo    string
	Tipo      string
	Prioridad string
	// Riesgo (`--riesgo`): "" is the absence of the flag and stays "" in
	// the Draft; the item Add returns has riesgo.Normal. Validate trims it and
	// rejects a value outside riesgo.Vocabulario with Parse's text,
	// `riesgo "<r>" fuera del vocabulario (bajo, normal, alto)`; Add writes
	// the key only for Bajo and Alto.
	Riesgo         string
	Pedido         string
	Slug           string
	PresupuestoUSD *float64
	Auto           string // "" or AutoHastaHumano
	// Historico: only `hoom item backfill` sets it (no flag of `item add`
	// does).
	Historico string
	DependeDe        []string
	Padre            string
	ReviewerProvider string
	ReviewerModel    string
}

// ErrExists is wrapped by Add when the item's file is already there.
var ErrExists = errors.New("el item ya existe")

// Slugify turns a title into a slug: lower case, no accents, every run of
// characters outside [a-z0-9] becomes one '-', no '-' at either end, at most
// MaxSlug characters. "" means the title yields no slug.
func Slugify(titulo string) string {
	var b strings.Builder
	guion := false
	for _, r := range strings.ToLower(titulo) {
		if plano, ok := sinAcento[r]; ok {
			r = plano
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if guion && b.Len() > 0 {
				b.WriteByte('-')
			}
			guion = false
			b.WriteRune(r)
			continue
		}
		guion = true
	}
	slug := b.String()
	if len(slug) > MaxSlug {
		slug = strings.TrimRight(slug[:MaxSlug], "-")
	}
	return slug
}

var sinAcento = map[rune]rune{
	'á': 'a', 'à': 'a', 'ä': 'a', 'â': 'a', 'ã': 'a',
	'é': 'e', 'è': 'e', 'ë': 'e', 'ê': 'e',
	'í': 'i', 'ì': 'i', 'ï': 'i', 'î': 'i',
	'ó': 'o', 'ò': 'o', 'ö': 'o', 'ô': 'o', 'õ': 'o',
	'ú': 'u', 'ù': 'u', 'ü': 'u', 'û': 'u',
	'ñ': 'n', 'ç': 'c',
}

// slugRe is the shape `hoom task start` accepts.
var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidSlug reports whether s has the shape `hoom task start` accepts and
// fits in MaxSlug.
func ValidSlug(s string) bool {
	return len(s) <= MaxSlug && slugRe.MatchString(s)
}

// Dir is the directory of the items, under root.
func Dir(root string) string { return filepath.Join(root, ".hoom", DirName) }

// Path is the file of an item, under root.
func Path(root, slug string) string {
	return filepath.Join(Dir(root), slug+".yaml")
}

// RelPath is the file of an item relative to the project root, with slashes:
// the name the messages and the board use.
func RelPath(slug string) string { return ".hoom/" + DirName + "/" + slug + ".yaml" }

// Validate checks a draft against the vocabularies and returns it with its
// defaults applied and its slug resolved.
func Validate(d Draft) (Draft, error) {
	d.Titulo = strings.TrimSpace(d.Titulo)
	if d.Titulo == "" {
		return d, fmt.Errorf("titulo vacio")
	}
	d.Tipo = strings.ToLower(strings.TrimSpace(d.Tipo))
	if d.Tipo == "" {
		d.Tipo = DefaultTipo
	}
	if !contains(Tipos, d.Tipo) {
		return d, fmt.Errorf("tipo desconocido %q (validos: %s)", d.Tipo, strings.Join(Tipos, ", "))
	}
	d.Prioridad = strings.ToLower(strings.TrimSpace(d.Prioridad))
	if d.Prioridad == "" {
		d.Prioridad = DefaultPrioridad
	}
	if !contains(Prioridades, d.Prioridad) {
		return d, fmt.Errorf("prioridad desconocida %q (validas: %s)", d.Prioridad, strings.Join(Prioridades, ", "))
	}
	if d.PresupuestoUSD != nil && !finitePositive(*d.PresupuestoUSD) {
		return d, fmt.Errorf("presupuesto_usd tiene que ser mayor que 0 (para no declarar tope, no lo pases)")
	}
	d.Riesgo = strings.TrimSpace(d.Riesgo)
	if err := riesgo.Validar(d.Riesgo); err != nil {
		return d, err
	}
	d.Auto = strings.TrimSpace(d.Auto)
	if d.Auto != "" && !contains(Autos, d.Auto) {
		return d, fmt.Errorf("auto %q fuera del vocabulario (%s)", d.Auto, strings.Join(Autos, ", "))
	}
	d.Slug = strings.TrimSpace(d.Slug)
	if d.Slug == "" {
		d.Slug = Slugify(d.Titulo)
		if d.Slug == "" {
			return d, fmt.Errorf("del titulo no sale ningun slug; usa --slug")
		}
	}
	if !ValidSlug(d.Slug) {
		return d, fmt.Errorf("slug invalido %q: minusculas, numeros y guiones, hasta %d caracteres (ej: precios-por-region)", d.Slug, MaxSlug)
	}
	if d.Historico != "" && !historicoValido(d.Historico) {
		return d, fmt.Errorf("historico %q no es 'veredicto <id>' ni '%s'", d.Historico, HistoricoHallazgos)
	}
	deps, err := validarDependencias(d.Slug, d.DependeDe)
	if err != nil {
		return d, err
	}
	d.DependeDe = deps
	d.Padre = strings.TrimSpace(d.Padre)
	if d.Padre != "" {
		if !ValidSlug(d.Padre) {
			return d, fmt.Errorf("padre invalido %q: minusculas, numeros y guiones", d.Padre)
		}
		if d.Padre == d.Slug {
			return d, fmt.Errorf("una tarjeta no puede ser padre de si misma (%s)", d.Slug)
		}
	}
	rp, rm, err := validarReviewer(d.ReviewerProvider, d.ReviewerModel)
	if err != nil {
		return d, err
	}
	d.ReviewerProvider, d.ReviewerModel = rp, rm
	return d, nil
}

// validarReviewer normalizes and checks reviewer_provider and reviewer_model.
func validarReviewer(prov, model string) (string, string, error) {
	prov = strings.ToLower(strings.TrimSpace(prov))
	if prov == "auto" || prov == "automatico" {
		prov = ""
	}
	if prov != "" {
		p, err := providers.Lookup(prov)
		if err != nil {
			return "", "", fmt.Errorf("reviewer_provider %q: %w", prov, err)
		}
		if !p.Capabilities().SystemPrompt {
			return "", "", fmt.Errorf("reviewer_provider %q no puede recibir el contrato del reviewer", prov)
		}
	}
	model = strings.TrimSpace(model)
	if model == "auto" || model == "automatico" {
		model = ""
	}
	if strings.HasPrefix(model, "-") {
		return "", "", fmt.Errorf("reviewer_model no puede empezar con '-'")
	}
	return prov, model, nil
}

// validarDependencias normalizes, deduplicates and validates slugs of
// depende_de, refusing invalid slugs and self-dependencies.
func validarDependencias(slug string, raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !ValidSlug(s) {
			return nil, fmt.Errorf("depende_de invalido %q: minusculas, numeros y guiones", s)
		}
		if s == slug {
			return nil, fmt.Errorf("una tarjeta no puede depender de si misma (%s)", slug)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

// historicoValido says whether s is one of the two shapes of Historico.
func historicoValido(s string) bool {
	_, _, ok := LeerHistorico(s)
	return ok
}

// Add creates the item's file. It fails, wrapping ErrExists, when the file is
// already there (and leaves it byte for byte as it was).
func Add(root string, d Draft) (Item, error) {
	d, err := Validate(d)
	if err != nil {
		return Item{}, err
	}
	it := Item{
		Slug: d.Slug, Titulo: d.Titulo, Tipo: d.Tipo, Prioridad: d.Prioridad, Riesgo: riesgoONormal(d.Riesgo),
		Pedido: strings.TrimSpace(d.Pedido), CreadoPor: gitx.Identity(root),
		CreadoEn: time.Now().UTC().Truncate(time.Second), PresupuestoUSD: d.PresupuestoUSD,
		Auto: d.Auto, Historico: d.Historico, DependeDe: d.DependeDe, Padre: d.Padre,
		ReviewerProvider: d.ReviewerProvider, ReviewerModel: d.ReviewerModel,
	}
	raw, err := encode(it)
	if err != nil {
		return Item{}, err
	}
	if err := os.MkdirAll(Dir(root), 0o755); err != nil {
		return Item{}, err
	}
	// Whole or not at all, and never over another: two `item add` of the
	// same slug at once cannot both win, and the loser never touches the
	// winner's file (the temp file on the way is one List skips).
	if err := hoomfs.PublicarNuevo(Path(root, it.Slug), raw, 0o644, hoomfs.LockPath(root, "items")); errors.Is(err, os.ErrExist) {
		return Item{}, fmt.Errorf("%w: %s; elegi otro titulo o fija el slug con --slug", ErrExists, RelPath(it.Slug))
	} else if err != nil {
		return Item{}, err
	}
	return it, nil
}

// finitePositive is a budget: a number above 0 that YAML's .inf is not.
func finitePositive(v float64) bool { return v > 0 && !math.IsInf(v, 1) }

// claves are the only keys an item may carry, in the order hoom writes them.
// proporcion-por-riesgo: tope_palabras, tope_criterios, tope_motivo,
// tope_por and tope_en go after riesgo_en.
var claves = []string{"titulo", "tipo", "prioridad", "riesgo", "riesgo_por", "riesgo_en",
	"tope_palabras", "tope_criterios", "tope_motivo", "tope_por", "tope_en", "pedido", "creado_por", "creado_en",
	"presupuesto_usd", "hecho_en", "commit_final", "sesiones", "auto", "historico", "depende_de", "padre",
	"reviewer_provider", "reviewer_model"}

// Parse reads an item's bytes strictly: an unknown key, a missing required
// field or a value outside its vocabulary is an error. The optional key
// `riesgo` takes bajo, normal or alto; a missing key gives Riesgo
// riesgo.Normal, and any other value is the error
// `riesgo "<r>" fuera del vocabulario (bajo, normal, alto)`. The optional
// keys `riesgo_por` (a string) and `riesgo_en` (an RFC 3339 time) are
// accepted, with or without `riesgo` (riesgo-efectivo-y-tamano).
//
// proporcion-por-riesgo: the optional keys tope_palabras, tope_criterios,
// tope_motivo, tope_por and tope_en are accepted (Item.TopePalabras and
// the rest). A tope_palabras or tope_criterios that is not an integer >= 0
// (-1, 1.5, "x", a list) is the error
// `tope_palabras tiene que ser un entero mayor o igual que 0` (or
// `tope_criterios tiene que ser un entero mayor o igual que 0`).
func Parse(slug string, raw []byte) (Item, error) {
	if !ValidSlug(slug) {
		return Item{}, fmt.Errorf("el nombre %q no es un slug (minusculas, numeros y guiones)", slug)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return Item{}, fmt.Errorf("yaml ilegible: %v", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return Item{}, fmt.Errorf("un item es un mapa de claves (titulo, tipo, prioridad, ...)")
	}
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i].Value
		if !contains(claves, k) {
			return Item{}, fmt.Errorf("clave desconocida %q (un item no guarda columna ni estado: la columna sale de la evidencia; validas: %s)",
				k, strings.Join(claves, ", "))
		}
		if (k == "tope_palabras" || k == "tope_criterios") && !esTope(m.Content[i+1]) {
			return Item{}, errTope(k)
		}
	}
	var it Item
	if err := m.Decode(&it); err != nil {
		return Item{}, fmt.Errorf("valor invalido: %v", strings.TrimPrefix(err.Error(), "yaml: unmarshal errors:\n  "))
	}
	it.Slug = slug
	switch {
	case strings.TrimSpace(it.Titulo) == "":
		return Item{}, fmt.Errorf("falta titulo")
	case !contains(Tipos, it.Tipo):
		return Item{}, fmt.Errorf("tipo %q fuera del vocabulario (%s)", it.Tipo, strings.Join(Tipos, ", "))
	case !contains(Prioridades, it.Prioridad):
		return Item{}, fmt.Errorf("prioridad %q fuera del vocabulario (%s)", it.Prioridad, strings.Join(Prioridades, ", "))
	case strings.TrimSpace(it.CreadoPor) == "":
		return Item{}, fmt.Errorf("falta creado_por")
	case it.CreadoEn.IsZero():
		return Item{}, fmt.Errorf("falta creado_en")
	case it.PresupuestoUSD != nil && !finitePositive(*it.PresupuestoUSD):
		return Item{}, fmt.Errorf("presupuesto_usd tiene que ser un numero mayor que 0")
	case riesgo.Validar(it.Riesgo) != nil:
		return Item{}, riesgo.Validar(it.Riesgo)
	case it.Auto != "" && !contains(Autos, it.Auto):
		return Item{}, fmt.Errorf("auto %q fuera del vocabulario (%s)", it.Auto, strings.Join(Autos, ", "))
	case it.Historico != "" && !historicoValido(it.Historico):
		return Item{}, fmt.Errorf("historico %q no es 'veredicto <id>' ni '%s'", it.Historico, HistoricoHallazgos)
	}
	deps, err := validarDependencias(slug, it.DependeDe)
	if err != nil {
		return Item{}, err
	}
	it.DependeDe = deps
	it.Padre = strings.TrimSpace(it.Padre)
	if it.Padre != "" {
		if !ValidSlug(it.Padre) {
			return Item{}, fmt.Errorf("padre invalido %q: minusculas, numeros y guiones", it.Padre)
		}
		if it.Padre == slug {
			return Item{}, fmt.Errorf("una tarjeta no puede ser padre de si misma (%s)", slug)
		}
	}
	rp, rm, err := validarReviewer(it.ReviewerProvider, it.ReviewerModel)
	if err != nil {
		return Item{}, err
	}
	it.ReviewerProvider, it.ReviewerModel = rp, rm
	for i, s := range it.Sesiones {
		switch {
		case strings.TrimSpace(s.Provider) == "":
			return Item{}, fmt.Errorf("sesiones[%d]: falta provider", i)
		case s.AbiertaEn.IsZero():
			return Item{}, fmt.Errorf("sesiones[%d]: falta abierta_en", i)
		}
		it.Sesiones[i].AbiertaEn = s.AbiertaEn.UTC()
	}
	if it.Riesgo == "" {
		it.Riesgo = riesgo.Normal
	}
	it.CreadoEn = it.CreadoEn.UTC()
	if it.RiesgoEn != nil {
		t := it.RiesgoEn.UTC()
		it.RiesgoEn = &t
	}
	if it.HechoEn != nil {
		t := it.HechoEn.UTC()
		it.HechoEn = &t
	}
	if it.TopeEn != nil {
		t := it.TopeEn.UTC()
		it.TopeEn = &t
	}
	return it, nil
}

// esTope says whether n is a tope of the card: an integer >= 0 written as
// a YAML integer (proporcion-por-riesgo).
func esTope(n *yaml.Node) bool {
	var v int
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!int" && n.Decode(&v) == nil && v >= 0
}

// errTope is the error of a tope that is not an integer >= 0, named by its
// key (tope_palabras, tope_criterios).
func errTope(clave string) error {
	return fmt.Errorf("%s tiene que ser un entero mayor o igual que 0", clave)
}

// Load reads one item by slug.
func Load(root, slug string) (Item, error) {
	raw, err := os.ReadFile(Path(root, slug))
	if err != nil {
		return Item{}, err
	}
	return Parse(slug, raw)
}

// List returns the valid items of root sorted by creado_en and then slug,
// plus one warning per invalid file (never fatal). A project without items
// gets empty, non-nil slices.
func List(root string) ([]Item, []string, error) {
	items, warnings := []Item{}, []string{}
	entries, err := os.ReadDir(Dir(root))
	if os.IsNotExist(err) {
		return items, warnings, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if base, ok := hoomfs.TemporalDe(name); ok {
			if slug, ok := strings.CutSuffix(base, ".yaml"); ok && ValidSlug(slug) {
				continue // hoom's own write in progress (Add, AtomicWrite); anything else warns (CA-266)
			}
		}
		rel := ".hoom/" + DirName + "/" + name
		slug, ok := strings.CutSuffix(name, ".yaml")
		if !ok {
			warnings = append(warnings, fmt.Sprintf("item ignorado %s: un item es <slug>.yaml", rel))
			continue
		}
		raw, err := os.ReadFile(filepath.Join(Dir(root), name))
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("item ilegible %s: %v", rel, err))
			continue
		}
		it, err := Parse(slug, raw)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("item invalido %s: %v", rel, err))
			continue
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if !items[i].CreadoEn.Equal(items[j].CreadoEn) {
			return items[i].CreadoEn.Before(items[j].CreadoEn)
		}
		return items[i].Slug < items[j].Slug
	})
	return items, warnings, nil
}

// MarkDone records the close of a task on its item: hecho_en (UTC, seconds)
// and commit_final, keeping every other field. It reports whether it wrote:
// no item, or an item already done, is (false, nil); an unreadable or invalid
// item is an error.
func MarkDone(root, slug, commit string, at time.Time) (bool, error) {
	return update(root, slug, func(it *Item) bool {
		if it.HechoEn != nil {
			return false
		}
		t := at.UTC().Truncate(time.Second)
		it.HechoEn, it.CommitFinal = &t, strings.TrimSpace(commit)
		return true
	})
}

// UnmarkDone takes back a MarkDone whose close did not happen: it clears
// hecho_en and commit_final only while commit_final is still commit, and
// keeps everything written since (a session opened meanwhile survives).
func UnmarkDone(root, slug, commit string) (bool, error) {
	return update(root, slug, func(it *Item) bool {
		if it.HechoEn == nil || it.CommitFinal != strings.TrimSpace(commit) {
			return false
		}
		it.HechoEn, it.CommitFinal = nil, ""
		return true
	})
}

// SetRiesgo changes only the riesgo of the item slug of root, under the
// item's lock (the same read-modify-write as MarkDone and AddSession): every
// other key keeps its value, and the file is rewritten the way hoom writes
// it. r riesgo.Normal leaves the file without the key. It commits nothing.
// When it writes, it also writes riesgo_por (gitx.Identity of root) and
// riesgo_en (now, in UTC), r normal included (riesgo-efectivo-y-tamano):
// they are the only other keys it changes.
//
// antes is the riesgo the item had (riesgo.Normal when it had no key);
// cambio says whether it wrote: an item that already had r is (antes, false,
// nil) and its file is not touched. A riesgo outside riesgo.Vocabulario is
// the error of riesgo.Validar and writes nothing; so is "" (it names no
// riesgo). An item that does not exist is an error that wraps
// os.ErrNotExist; an unreadable or invalid one is an error; neither writes
// anything.
func SetRiesgo(root, slug, r string) (antes string, cambio bool, err error) {
	if r == "" {
		return "", false, fmt.Errorf("falta el riesgo (%s)", strings.Join(riesgo.Vocabulario, ", "))
	}
	if err := riesgo.Validar(r); err != nil {
		return "", false, err
	}
	if !ValidSlug(slug) {
		return "", false, fmt.Errorf("slug invalido %q", slug)
	}
	if _, err := os.Stat(Path(root, slug)); err != nil {
		if os.IsNotExist(err) {
			return "", false, fmt.Errorf("no existe el item %q: %w", slug, os.ErrNotExist)
		}
		return "", false, err
	}
	existia := false
	cambio, err = update(root, slug, func(it *Item) bool {
		existia = true
		antes = it.Riesgo
		if antes == "" {
			antes = riesgo.Normal
		}
		if antes == r {
			return false
		}
		it.Riesgo = r
		firmarRiesgo(root, it)
		return true
	})
	if err == nil && !existia {
		return "", false, fmt.Errorf("no existe el item %q: %w", slug, os.ErrNotExist)
	}
	return antes, cambio, err
}

// Cambios are the keys `hoom item set` changes, in one write
// (autonomia-entre-firmas). A nil field is left as it is.
type Cambios struct {
	// Riesgo is one of riesgo.Vocabulario; riesgo.Normal removes the key.
	Riesgo *string
	// Auto is AutoHastaHumano, or "" to remove the key (`--auto no`).
	Auto *string
	// PresupuestoUSD is the card's cap in USD: a finite number above 0.
	PresupuestoUSD *float64
	// TopePalabras and TopeCriterios (proporcion-por-riesgo) are the card's
	// tope of its spec (Item.TopePalabras, Item.TopeCriterios): an integer
	// >= 0, 0 = sin tope for this card; either or both. TopeMotivo is why
	// a person changes it (`--motivo`): a tope needs one that is not blank,
	// and a TopeMotivo needs a tope. Writing a tope writes tope_motivo,
	// tope_por and tope_en with it.
	TopePalabras  *int
	TopeCriterios *int
	TopeMotivo    *string
	// DependeDe replaces depende_de when non-nil (empty slice clears it).
	DependeDe *[]string
	// Padre replaces padre when non-nil ("" clears it).
	Padre *string
	// ReviewerProvider and ReviewerModel replace reviewer_provider /
	// reviewer_model when non-nil ("" or "auto" clears them).
	ReviewerProvider *string
	ReviewerModel    *string
}

// ErrTopeSinMotivo (proporcion-por-riesgo) is Cambiar's refusal of a tope
// without TopeMotivo, or with a blank one; its text is `hoom item set`'s,
// `item set: cambiar el tope del spec pide --motivo "<por que>"`.
var ErrTopeSinMotivo = errors.New(`item set: cambiar el tope del spec pide --motivo "<por que>"`)

// ErrMotivoSinTope (proporcion-por-riesgo) is Cambiar's refusal of a
// TopeMotivo without TopePalabras nor TopeCriterios; its text is
// `item set: --motivo va con --tope-palabras o --tope-criterios`.
var ErrMotivoSinTope = errors.New("item set: --motivo va con --tope-palabras o --tope-criterios")

// ErrAutoSinPresupuesto is Cambiar's refusal to leave `auto: hasta-humano`
// on an item without presupuesto_usd: its text is item add's,
// `--auto necesita --presupuesto-usd: el piloto automatico no corre sin tope`.
var ErrAutoSinPresupuesto = errors.New("--auto necesita --presupuesto-usd: el piloto automatico no corre sin tope")

// Cambiar applies c to the item slug of root in ONE read-modify-write, under
// the item's lock, keeping every other key (the file is rewritten the way
// hoom writes it). antes and despues are the item before and after; cambio
// says whether the file was written (false when c changes nothing). When c
// changes the riesgo, it also writes riesgo_por and riesgo_en, as SetRiesgo
// does (riesgo-efectivo-y-tamano). It refuses, writing nothing:
//
//   - a value outside its vocabulary (Riesgo: riesgo.Validar's error; Auto:
//     Validate's `auto "<a>" fuera del vocabulario (hasta-humano)`) or a
//     PresupuestoUSD that is not a finite number above 0;
//   - with ErrAutoSinPresupuesto, when the item would end with Auto set and
//     no presupuesto_usd (it had none and c brings none);
//   - an item that does not exist: an error that wraps os.ErrNotExist; an
//     unreadable or invalid one: its error.
//
// proporcion-por-riesgo: with TopePalabras or TopeCriterios it writes
// tope_palabras or tope_criterios (both when both come), tope_motivo with
// TopeMotivo trimmed, tope_por (the git identity of root) and tope_en (now,
// in UTC, to the second), in the same write as the other keys. It refuses,
// writing nothing, before reading the item:
//
//   - a TopePalabras or TopeCriterios below 0: the error
//     `tope_palabras tiene que ser un entero mayor o igual que 0` (or
//     `tope_criterios`);
//   - a tope without TopeMotivo, or with a blank one: ErrTopeSinMotivo;
//   - a TopeMotivo without a tope: ErrMotivoSinTope.
func Cambiar(root, slug string, c Cambios) (antes, despues Item, cambio bool, err error) {
	if c.Riesgo != nil {
		if *c.Riesgo == "" {
			return Item{}, Item{}, false, fmt.Errorf("falta el riesgo (%s)", strings.Join(riesgo.Vocabulario, ", "))
		}
		if err := riesgo.Validar(*c.Riesgo); err != nil {
			return Item{}, Item{}, false, err
		}
	}
	if c.Auto != nil && *c.Auto != "" && !contains(Autos, *c.Auto) {
		return Item{}, Item{}, false, fmt.Errorf("auto %q fuera del vocabulario (%s)", *c.Auto, strings.Join(Autos, ", "))
	}
	if c.PresupuestoUSD != nil && !finitePositive(*c.PresupuestoUSD) {
		return Item{}, Item{}, false, fmt.Errorf("presupuesto_usd tiene que ser mayor que 0 (para no declarar tope, no lo pases)")
	}
	if err := ValidarTope(c); err != nil {
		return Item{}, Item{}, false, err
	}
	if !ValidSlug(slug) {
		return Item{}, Item{}, false, fmt.Errorf("slug invalido %q", slug)
	}
	var depsNorm []string
	if c.DependeDe != nil {
		var err error
		depsNorm, err = validarDependencias(slug, *c.DependeDe)
		if err != nil {
			return Item{}, Item{}, false, err
		}
	}
	if c.Padre != nil {
		p := strings.TrimSpace(*c.Padre)
		if p != "" {
			if !ValidSlug(p) {
				return Item{}, Item{}, false, fmt.Errorf("padre invalido %q: minusculas, numeros y guiones", p)
			}
			if p == slug {
				return Item{}, Item{}, false, fmt.Errorf("una tarjeta no puede ser padre de si misma (%s)", slug)
			}
		}
	}
	var revProvNorm, revModNorm string
	if c.ReviewerProvider != nil {
		var err error
		revProvNorm, _, err = validarReviewer(*c.ReviewerProvider, "")
		if err != nil {
			return Item{}, Item{}, false, err
		}
	}
	if c.ReviewerModel != nil {
		var err error
		_, revModNorm, err = validarReviewer("", *c.ReviewerModel)
		if err != nil {
			return Item{}, Item{}, false, err
		}
	}
	noExiste := fmt.Errorf("no existe el item %q: %w", slug, os.ErrNotExist)
	if _, err := os.Stat(Path(root, slug)); err != nil {
		if os.IsNotExist(err) {
			return Item{}, Item{}, false, noExiste
		}
		return Item{}, Item{}, false, err
	}
	existia := false
	var rechazo error
	cambio, err = update(root, slug, func(it *Item) bool {
		existia = true
		antes = *it
		if antes.Riesgo == "" {
			antes.Riesgo = riesgo.Normal
		}
		nuevo := antes
		if c.Riesgo != nil {
			nuevo.Riesgo = *c.Riesgo
		}
		if c.Auto != nil {
			nuevo.Auto = *c.Auto
		}
		if c.PresupuestoUSD != nil {
			v := *c.PresupuestoUSD
			nuevo.PresupuestoUSD = &v
		}
		if nuevo.Auto != "" && nuevo.PresupuestoUSD == nil {
			rechazo = ErrAutoSinPresupuesto
			return false
		}
		if nuevo.Riesgo != antes.Riesgo {
			firmarRiesgo(root, &nuevo)
		}
		topeCambia := cambiarTope(c, &nuevo)
		if topeCambia {
			en := time.Now().UTC().Truncate(time.Second)
			nuevo.TopePor, nuevo.TopeEn = gitx.Identity(root), &en
		}
		depsCambian := false
		if c.DependeDe != nil && !mismaLista(nuevo.DependeDe, depsNorm) {
			nuevo.DependeDe = depsNorm
			depsCambian = true
		}
		padreCambia := false
		if c.Padre != nil {
			p := strings.TrimSpace(*c.Padre)
			if p != nuevo.Padre {
				nuevo.Padre = p
				padreCambia = true
			}
		}
		revCambia := false
		if c.ReviewerProvider != nil && revProvNorm != nuevo.ReviewerProvider {
			nuevo.ReviewerProvider = revProvNorm
			revCambia = true
		}
		if c.ReviewerModel != nil && revModNorm != nuevo.ReviewerModel {
			nuevo.ReviewerModel = revModNorm
			revCambia = true
		}
		despues = nuevo
		if !topeCambia && !depsCambian && !padreCambia && !revCambia && nuevo.Riesgo == antes.Riesgo && nuevo.Auto == antes.Auto && mismoPresupuesto(nuevo.PresupuestoUSD, antes.PresupuestoUSD) {
			return false
		}
		*it = nuevo
		return true
	})
	switch {
	case err != nil:
		return Item{}, Item{}, false, err
	case !existia:
		return Item{}, Item{}, false, noExiste
	case rechazo != nil:
		return Item{}, Item{}, false, rechazo
	}
	return antes, despues, cambio, nil
}

// ValidarTope is Cambiar's refusal of a tope before reading the item
// (proporcion-por-riesgo): a value below 0, a tope without a motivo that is
// not blank, and a motivo without a tope. `hoom item set` asks it before it
// looks for the item, so these refusals come before a missing slug's.
func ValidarTope(c Cambios) error {
	if c.TopePalabras != nil && *c.TopePalabras < 0 {
		return errTope("tope_palabras")
	}
	if c.TopeCriterios != nil && *c.TopeCriterios < 0 {
		return errTope("tope_criterios")
	}
	conTope := c.TopePalabras != nil || c.TopeCriterios != nil
	if conTope && (c.TopeMotivo == nil || strings.TrimSpace(*c.TopeMotivo) == "") {
		return ErrTopeSinMotivo
	}
	if !conTope && c.TopeMotivo != nil {
		return ErrMotivoSinTope
	}
	return nil
}

// cambiarTope applies c's tope to it and says whether it changed: another
// value of either tope, or another motivo. The same tope with the same
// motivo changes nothing.
func cambiarTope(c Cambios, it *Item) bool {
	if c.TopePalabras == nil && c.TopeCriterios == nil {
		return false
	}
	cambia := false
	if c.TopePalabras != nil && !mismoEntero(c.TopePalabras, it.TopePalabras) {
		v := *c.TopePalabras
		it.TopePalabras, cambia = &v, true
	}
	if c.TopeCriterios != nil && !mismoEntero(c.TopeCriterios, it.TopeCriterios) {
		v := *c.TopeCriterios
		it.TopeCriterios, cambia = &v, true
	}
	if m := strings.TrimSpace(*c.TopeMotivo); m != it.TopeMotivo {
		it.TopeMotivo, cambia = m, true
	}
	return cambia
}

// mismoEntero says whether two topes are the same: both absent, or the same
// value.
func mismoEntero(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// firmarRiesgo stamps a change of its riesgo: who (the git identity of
// root, like creado_por) and when (now, in UTC, to the second).
func firmarRiesgo(root string, it *Item) {
	en := time.Now().UTC().Truncate(time.Second)
	it.RiesgoPor, it.RiesgoEn = gitx.Identity(root), &en
}

// mismoPresupuesto says whether two caps are the same: both absent, or the
// same amount.
func mismoPresupuesto(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func mismaLista(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// update is the one read-modify-write of an item, under the item's lock
// (hoomfs.Lock: CLI and Studio alike), so a close and a session written at
// once never lose each other. change says whether there is anything to
// write; no item is (false, nil); an unreadable or invalid one is an error.
func update(root, slug string, change func(it *Item) bool) (bool, error) {
	if !ValidSlug(slug) {
		return false, fmt.Errorf("slug invalido %q", slug)
	}
	if _, err := os.Stat(Path(root, slug)); os.IsNotExist(err) {
		return false, nil
	}
	unlock, err := hoomfs.Lock(hoomfs.LockPath(root, "item-"+slug), 10*time.Second)
	if err != nil {
		return false, err
	}
	defer unlock()
	raw, err := os.ReadFile(Path(root, slug))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	it, err := Parse(slug, raw)
	if err != nil {
		return false, err
	}
	if !change(&it) {
		return false, nil
	}
	out, err := encode(it)
	if err != nil {
		return false, err
	}
	if err := hoomfs.AtomicWrite(Path(root, slug), out, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// encode writes an item in the canonical key order (the struct's).
func encode(it Item) ([]byte, error) {
	if it.Riesgo == riesgo.Normal {
		it.Riesgo = "" // normal es la ausencia de la clave
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(it); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// AddSession appends one session to the item's sesiones, stamped with the git
// identity of root, keeping every other field. It reports whether it wrote:
// no item is (false, nil); an unreadable or invalid item is an error.
func AddSession(root, slug, provider string, at time.Time) (bool, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return false, fmt.Errorf("una sesion necesita su provider")
	}
	s := Sesion{Provider: provider, AbiertaPor: gitx.Identity(root), AbiertaEn: at.UTC().Truncate(time.Second)}
	return update(root, slug, func(it *Item) bool {
		it.Sesiones = append(it.Sesiones, s)
		return true
	})
}

// riesgoONormal is r, or riesgo.Normal when r is "" (no --riesgo).
func riesgoONormal(r string) string {
	if r == "" {
		return riesgo.Normal
	}
	return r
}

// RiesgoDe is the riesgo the card slug declares, seen from the tree arbol:
// the item of the project's main checkout (gitx.CheckoutPrincipal) when it
// has one, so a `hoom item set` + `save` in the project after `task start`
// counts the same in the gate, the review and the board; else the item of
// arbol (a card created only on the task's branch); else riesgo.Normal. An
// item that is there and cannot be read is an error.
func RiesgoDe(arbol, slug string) (string, error) {
	if !ValidSlug(slug) {
		return riesgo.Normal, nil
	}
	for _, root := range arbolesDeRiesgo(arbol) {
		if _, err := os.Lstat(Path(root, slug)); os.IsNotExist(err) {
			continue
		}
		it, err := Load(root, slug)
		if err != nil {
			return "", err
		}
		return riesgoONormal(it.Riesgo), nil
	}
	return riesgo.Normal, nil
}

// TarjetaDe (proporcion-por-riesgo) is the item slug as RiesgoDe reads it
// from the tree arbol: the main checkout's (gitx.CheckoutPrincipal) when it
// has it, else arbol's. hay is false, with no error, when neither tree has
// it or slug is not a slug. An item that is there and cannot be read is
// err (hay true), and it does not fall back to the next tree. The measure
// of a spec (approval.CalibreDe) reads its card's riesgo and tope here.
func TarjetaDe(arbol, slug string) (it Item, hay bool, err error) {
	if !ValidSlug(slug) {
		return Item{}, false, nil
	}
	for _, root := range arbolesDeRiesgo(arbol) {
		if _, err := os.Lstat(Path(root, slug)); os.IsNotExist(err) {
			continue
		}
		it, err := Load(root, slug)
		if err != nil {
			return Item{}, true, err
		}
		it.Riesgo = riesgoONormal(it.Riesgo)
		return it, true, nil
	}
	return Item{}, false, nil
}

// init registers TarjetaDe as the reader of a card for the packages that
// cannot import item (approval.CalibreDe; package tarjetas).
func init() {
	tarjetas.Registrar(func(arbol, slug string) (tarjetas.Leida, bool, error) {
		it, hay, err := TarjetaDe(arbol, slug)
		if err != nil || !hay {
			return tarjetas.Leida{}, hay, err
		}
		return tarjetas.Leida{Riesgo: it.Riesgo, TopePalabras: it.TopePalabras, TopeCriterios: it.TopeCriterios}, true, nil
	})
}

// RiesgoDeLanzamiento (proporcion-por-riesgo) is the riesgo a launch of a
// role on the card slug uses, seen from the tree arbol: for the values by
// riesgo (valores.ResolverConRiesgo) and for the note of riesgo of the
// test-writer and the arquitecto. It is the DECLARED riesgo (RiesgoDe),
// never the effective one; riesgo.Alto when the item is there and cannot be
// read; riesgo.Normal for "" (no card) and for a slug without item.
func RiesgoDeLanzamiento(arbol, slug string) string {
	it, hay, err := TarjetaDe(arbol, slug)
	switch {
	case err != nil:
		return riesgo.Alto
	case !hay:
		return riesgo.Normal
	}
	return it.Riesgo
}

// TarjetaDeRiesgo is the card slug as the rule of the effective riesgo
// reads it (riesgo.Tarjeta), seen from the tree arbol: the item RiesgoDe
// reads (the main checkout's when it has it, else arbol's), with its tipo
// and its declared riesgo. An item that is there and cannot be read is
// Ilegible; a slug that is not one, or an item that is in neither tree, is
// a card without riesgo nor tipo (Tarea slug, declared normal). "" slug is
// the zero riesgo.Tarjeta: no task. `hoom verify` reads its task's card
// here (spec riesgo-efectivo-y-tamano, «La tarjeta»).
func TarjetaDeRiesgo(arbol, slug string) riesgo.Tarjeta {
	if slug == "" {
		return riesgo.Tarjeta{}
	}
	t := riesgo.Tarjeta{Tarea: slug}
	if !ValidSlug(slug) {
		return t
	}
	for _, root := range arbolesDeRiesgo(arbol) {
		if _, err := os.Lstat(Path(root, slug)); os.IsNotExist(err) {
			continue
		}
		it, err := Load(root, slug)
		if err != nil {
			t.Ilegible = true
			return t
		}
		t.Tipo, t.Riesgo = it.Tipo, riesgoONormal(it.Riesgo)
		return t
	}
	return t
}

// ReviewerDe reads reviewer_provider and reviewer_model of the card slug
// from the main checkout first (never allowing a worktree branch to alter
// its own reviewer choice when the main checkout already has the item).
func ReviewerDe(arbol, slug string) (provider, model string, err error) {
	if strings.TrimSpace(slug) == "" || !ValidSlug(slug) {
		return "", "", nil
	}
	for _, root := range arbolesDeRiesgo(arbol) {
		if _, err := os.Lstat(Path(root, slug)); os.IsNotExist(err) {
			continue
		}
		it, err := Load(root, slug)
		if err != nil {
			return "", "", err
		}
		return it.ReviewerProvider, it.ReviewerModel, nil
	}
	return "", "", nil
}

// ArbolDelRiesgo is the tree whose item slug RiesgoDe reads from arbol: the
// main checkout when its item is there, else arbol when its item is there.
// ok is false when neither has it. `hoom item set` writes there, so what it
// writes is what the gate, the review and the board read (findings aee796,
// f91dcf).
func ArbolDelRiesgo(arbol, slug string) (string, bool) {
	if !ValidSlug(slug) {
		return "", false
	}
	for _, root := range arbolesDeRiesgo(arbol) {
		if _, err := os.Lstat(Path(root, slug)); err == nil || !os.IsNotExist(err) {
			return root, true
		}
	}
	return "", false
}

// RiesgosDe is RiesgoDe for every card arbol and the main checkout know, by
// slug: the main checkout's items over arbol's. It fails closed like
// RiesgoDe: an item that is there and cannot be read (or a .hoom/items/ that
// cannot be listed) puts its slug in ilegibles with the reason, and the slug
// does not inherit the riesgo of the next tree (finding 3e88e6).
func RiesgosDe(arbol string) (riesgos map[string]string, ilegibles map[string]string) {
	riesgos, ilegibles = map[string]string{}, map[string]string{}
	for _, root := range arbolesDeRiesgo(arbol) {
		entries, err := os.ReadDir(Dir(root))
		if err != nil {
			if !os.IsNotExist(err) {
				ilegibles["*"] = fmt.Sprintf("no se puede listar %s: %v", Dir(root), err)
			}
			continue
		}
		for _, e := range entries {
			slug, ok := strings.CutSuffix(e.Name(), ".yaml")
			if !ok || !ValidSlug(slug) {
				continue
			}
			if _, hay := riesgos[slug]; hay {
				continue
			}
			if _, hay := ilegibles[slug]; hay {
				continue
			}
			it, err := Load(root, slug)
			if err != nil {
				ilegibles[slug] = err.Error()
				continue
			}
			riesgos[slug] = riesgoONormal(it.Riesgo)
		}
	}
	return riesgos, ilegibles
}

// arbolesDeRiesgo are the trees a card's riesgo is read from, in order: the
// main checkout of arbol's repository, then arbol (only arbol when it is the
// main checkout or there is none).
func arbolesDeRiesgo(arbol string) []string {
	p, ok := gitx.CheckoutPrincipal(arbol)
	if !ok || mismoArbol(p, arbol) {
		return []string{arbol}
	}
	return []string{p, arbol}
}

func mismoArbol(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
