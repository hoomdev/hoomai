package pilotocmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/hoomfs"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/lanzar"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/providers"
)

// DefaultConcurrenciaCola is the default number of cards the queue pilot drives
// concurrently when neither --concurrencia nor autonomia.concurrencia is set.
const DefaultConcurrenciaCola = 2

// ColaOpciones configures a multi-card queue pilot run (`hoom piloto --cola`
// and/or `--disenar`).
type ColaOpciones struct {
	Root         string
	Concurrencia int     // <= 0 uses hoom.yaml autonomia.concurrencia or DefaultConcurrenciaCola
	Disenar      bool    // also design Backlog cards with pedido (start worktree + arquitecto)
	SoloDisenar  bool    // only design Backlog cards (--disenar without --cola)
	MaxUSD       float64 // optional global USD cap across cards launched in this run (<= 0 = none)
	Salida       io.Writer
	Manifest     *manifest.Manifest
	Proveedores  func() []providers.Info
	Ahora        func() time.Time
	Lanzar       lanzar.Params
}

// ColaItem summarizes one card processed during a queue pilot run.
type ColaItem struct {
	Slug         string   `json:"slug"`
	Modo         string   `json:"modo"` // "piloto" | "disenar"
	ColumnaFinal string   `json:"columna_final,omitempty"`
	ExitCode     int      `json:"exit_code"`
	Why          string   `json:"why,omitempty"`
	CostoUSD     float64  `json:"costo_usd,omitempty"`
	Lineas       []string `json:"lineas,omitempty"`
}

// ColaResultado is the summary returned by CorrerCola (and serialized by
// `hoom piloto --cola --json` and `GET /api/piloto/cola`).
type ColaResultado struct {
	Concurrencia           int        `json:"concurrencia"`
	Disenar                bool       `json:"disenar"`
	SoloDisenar            bool       `json:"solo_disenar,omitempty"`
	Items                  []ColaItem `json:"items"`
	CostoTotalUSD          float64    `json:"costo_total_usd,omitempty"`
	DetenidoPorPresupuesto bool       `json:"detenido_por_presupuesto,omitempty"`
	ExitCode               int        `json:"exit_code"`
}

type elegible struct {
	slug      string
	modo      string // "piloto" | "disenar"
	prioridad int
	colOrden  int
}

type workerRes struct {
	item ColaItem
}

// CorrerCola drains eligible cards across the board concurrently (up to
// Concurrencia at once), respecting dependencies, per-card locks, per-card
// budgets, optional global MaxUSD, and human approval/acceptance gates.
// It never auto-approves specs and never auto-integrates tasks.
func CorrerCola(ctx context.Context, o ColaOpciones) (ColaResultado, error) {
	if o.Ahora == nil {
		o.Ahora = func() time.Time { return time.Now().UTC() }
	}
	if o.Proveedores == nil {
		o.Proveedores = providers.Detect
	}
	if o.Lanzar.Root == "" {
		o.Lanzar.Root = o.Root
	}
	m := o.Manifest
	if m == nil {
		var err error
		m, err = manifest.Load(o.Root, profiles.Resolve)
		if err != nil {
			return ColaResultado{}, err
		}
	}
	aut := m.AutonomiaOrDefault()
	conc := o.Concurrencia
	if conc <= 0 {
		conc = aut.Concurrencia
	}
	if conc <= 0 {
		conc = DefaultConcurrenciaCola
	}
	disenar := o.Disenar || o.SoloDisenar || aut.PrepararSpecs
	res := ColaResultado{
		Concurrencia: conc,
		Disenar:      disenar,
		SoloDisenar:  o.SoloDisenar,
		Items:        []ColaItem{},
	}

	var outMu sync.Mutex
	logf := func(format string, args ...any) {
		if o.Salida == nil {
			return
		}
		outMu.Lock()
		fmt.Fprintf(o.Salida, format+"\n", args...)
		outMu.Unlock()
	}

	enCurso := map[string]bool{}
	intentadas := map[string]bool{}
	doneCh := make(chan workerRes, conc)

	for {
		var elegibles []elegible
		if ctx.Err() == nil && !(o.MaxUSD > 0 && res.CostoTotalUSD >= o.MaxUSD) {
			b, err := boardcmd.Build(o.Root, m.BaseBranch, m.FindingsBlockOn(), o.Ahora())
			if err != nil {
				if len(enCurso) == 0 {
					return res, err
				}
			} else {
				elegibles = seleccionarElegibles(b, disenar, o.SoloDisenar, enCurso, intentadas)
			}
		} else if o.MaxUSD > 0 && res.CostoTotalUSD >= o.MaxUSD && !res.DetenidoPorPresupuesto {
			res.DetenidoPorPresupuesto = true
			logf("piloto cola: tope global alcanzado (%.2f / %.2f USD): no se lanzan mas tarjetas", res.CostoTotalUSD, o.MaxUSD)
		}

		for _, el := range elegibles {
			if len(enCurso) >= conc {
				break
			}
			enCurso[el.slug] = true
			intentadas[el.slug] = true
			logf("piloto cola: inicia %s (%s)", el.slug, el.modo)
			go func(target elegible) {
				var it ColaItem
				if target.modo == "disenar" {
					it = disenarTarjeta(ctx, o, m, target.slug, logf)
				} else {
					it = correrTarjetaEnCola(ctx, o, m, target.slug, logf)
				}
				doneCh <- workerRes{item: it}
			}(el)
		}

		if len(enCurso) == 0 {
			break
		}
		wr := <-doneCh
		delete(enCurso, wr.item.Slug)
		res.Items = append(res.Items, wr.item)
		res.CostoTotalUSD += wr.item.CostoUSD
		if wr.item.ExitCode != 0 {
			res.ExitCode = 1
		}
		if o.MaxUSD > 0 && res.CostoTotalUSD >= o.MaxUSD && !res.DetenidoPorPresupuesto {
			res.DetenidoPorPresupuesto = true
			logf("piloto cola: tope global alcanzado (%.2f / %.2f USD): esperando tarjetas en curso", res.CostoTotalUSD, o.MaxUSD)
		}
	}

	sort.Slice(res.Items, func(i, j int) bool { return res.Items[i].Slug < res.Items[j].Slug })
	if len(res.Items) == 0 {
		logf("piloto cola: sin tarjetas elegibles ahora")
	} else {
		logf("piloto cola: fin (%d tarjeta(s), exit %d)", len(res.Items), res.ExitCode)
	}
	return res, nil
}

func seleccionarElegibles(b boardcmd.Board, disenar, soloDisenar bool, enCurso, intentadas map[string]bool) []elegible {
	var out []elegible
	for colIdx, col := range b.Columns {
		if col.Human || col.ID == boardcmd.ColHecho {
			continue
		}
		for _, c := range col.Cards {
			if enCurso[c.Slug] || intentadas[c.Slug] {
				continue
			}
			if c.Running != nil || c.Interrupted != nil {
				continue
			}
			if c.Dependencias != nil && !c.Dependencias.Lista {
				continue
			}
			if c.WaitingHuman || (c.Preguntas != nil && c.Preguntas.Esperando()) {
				continue
			}
			if disenar && c.Column == boardcmd.ColBacklog && strings.TrimSpace(c.Item.Pedido) != "" {
				if a, ok := c.Action(boardcmd.ActPedirArquitecto); ok && a.Enabled {
					out = append(out, elegible{slug: c.Slug, modo: "disenar", prioridad: pesoPrioridad(c.Item.Prioridad), colOrden: colIdx})
				}
				continue
			}
			if soloDisenar {
				continue
			}
			if c.Item.Auto == item.AutoHastaHumano && c.Evidence.Source == boardcmd.SourceWorktree &&
				c.Column != boardcmd.ColBacklog && c.Column != boardcmd.ColArquitecto {
				out = append(out, elegible{slug: c.Slug, modo: "piloto", prioridad: pesoPrioridad(c.Item.Prioridad), colOrden: colIdx})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].prioridad != out[j].prioridad {
			return out[i].prioridad > out[j].prioridad
		}
		// Closer to acceptance goes first so in-progress cards finish before new ones start.
		if out[i].colOrden != out[j].colOrden {
			return out[i].colOrden > out[j].colOrden
		}
		return out[i].slug < out[j].slug
	})
	return out
}

func pesoPrioridad(p string) int {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "alta":
		return 3
	case "media":
		return 2
	case "baja":
		return 1
	default:
		return 0
	}
}

func costoDeTarjeta(root, base, blockOn, slug string, now time.Time) (float64, string) {
	c, err := boardcmd.CardFor(root, base, blockOn, slug, now)
	if err != nil {
		return 0, ""
	}
	if c.Spend.CostUSD != nil {
		return *c.Spend.CostUSD, c.Column
	}
	return 0, c.Column
}

func correrTarjetaEnCola(ctx context.Context, o ColaOpciones, m *manifest.Manifest, slug string, logf func(string, ...any)) ColaItem {
	antes, _ := costoDeTarjeta(o.Root, m.BaseBranch, m.FindingsBlockOn(), slug, o.Ahora())
	var buf strings.Builder
	pw := &prefixLineWriter{
		prefix: "[" + slug + "] ",
		emit:   func(line string) { logf("%s", line) },
		buf:    &buf,
	}
	res, err := Correr(ctx, Opciones{
		Root:        o.Root,
		Slug:        slug,
		Salida:      pw,
		Manifest:    m,
		Proveedores: o.Proveedores,
		Ahora:       o.Ahora,
		Lanzar:      o.Lanzar,
	})
	pw.flush()
	despues, col := costoDeTarjeta(o.Root, m.BaseBranch, m.FindingsBlockOn(), slug, o.Ahora())
	delta := max(0.0, despues-antes)
	it := ColaItem{
		Slug:         slug,
		Modo:         "piloto",
		ColumnaFinal: col,
		ExitCode:     res.ExitCode,
		CostoUSD:     delta,
		Lineas:       res.Lineas,
	}
	if err != nil {
		it.ExitCode = 1
		it.Why = err.Error()
		logf("[%s] error: %s", slug, err)
	} else if len(res.Decisiones) > 0 {
		it.Why = res.Decisiones[len(res.Decisiones)-1].Why
	}
	return it
}

func disenarTarjeta(ctx context.Context, o ColaOpciones, m *manifest.Manifest, slug string, logf func(string, ...any)) ColaItem {
	it := ColaItem{Slug: slug, Modo: "disenar"}
	soltar, err := hoomfs.Lock(Candado(o.Root, slug), 0)
	if err != nil {
		it.ExitCode = 1
		if errors.Is(err, hoomfs.ErrLocked) {
			it.Why = MsgYaCorre(slug)
		} else {
			it.Why = err.Error()
		}
		logf("[%s] %s", slug, it.Why)
		return it
	}
	defer soltar()

	antes, _ := costoDeTarjeta(o.Root, m.BaseBranch, m.FindingsBlockOn(), slug, o.Ahora())
	c, err := boardcmd.CardFor(o.Root, m.BaseBranch, m.FindingsBlockOn(), slug, o.Ahora())
	if err != nil {
		it.ExitCode = 1
		it.Why = err.Error()
		return it
	}
	a, ok := c.Action(boardcmd.ActPedirArquitecto)
	if !ok || !a.Enabled {
		it.ExitCode = 1
		if ok {
			it.Why = a.Why
		} else {
			it.Why = "la tarjeta ya no pide arquitecto"
		}
		return it
	}
	prov := ""
	for _, p := range a.Providers {
		if p.OK && p.Default {
			prov = p.Name
			break
		}
	}
	if prov == "" {
		for _, p := range a.Providers {
			if p.OK {
				prov = p.Name
				break
			}
		}
	}
	if prov == "" {
		it.ExitCode = 1
		it.Why = "ningun proveedor instalado puede lanzar al arquitecto"
		return it
	}

	p := o.Lanzar
	if p.Manifest == nil {
		p.Manifest = m
	}
	req := lanzar.Request{
		Action:   boardcmd.ActPedirArquitecto,
		Provider: prov,
		Pedido:   a.Pedido,
		Regla:    "cola-disenar",
	}
	t, err := lanzar.Lanzar(ctx, p, slug, req)
	if err != nil {
		it.ExitCode = 1
		it.Why = err.Error()
		logf("[%s] no pudo lanzar arquitecto: %s", slug, err)
		return it
	}
	logf("[%s] arquitecto lanzado con %s: sobre %s", slug, prov, t.EnvelopeID)
	t.Wait()

	despues, col := costoDeTarjeta(o.Root, m.BaseBranch, m.FindingsBlockOn(), slug, o.Ahora())
	it.CostoUSD = max(0.0, despues-antes)
	it.ColumnaFinal = col
	if finalCard, ferr := boardcmd.CardFor(o.Root, m.BaseBranch, m.FindingsBlockOn(), slug, o.Ahora()); ferr == nil {
		switch {
		case finalCard.Column == boardcmd.ColTuAprobacion:
			it.ExitCode = 0
			it.Why = "spec listo en Tu aprobacion: espera tu firma"
		case finalCard.Preguntas != nil && finalCard.Preguntas.Esperando():
			it.ExitCode = 0
			it.Why = "el arquitecto dejo preguntas pendientes: responde con hoom preguntas responder " + slug
		default:
			it.ExitCode = 1
			it.Why = "el arquitecto termino en " + finalCard.ColumnName + ": " + finalCard.Plain
		}
	}
	logf("[%s] fin diseno (%s): %s", slug, it.ColumnaFinal, it.Why)
	return it
}

type prefixLineWriter struct {
	prefix string
	emit   func(string)
	buf    *strings.Builder
	pend   string
}

func (w *prefixLineWriter) Write(p []byte) (int, error) {
	w.pend += string(p)
	for {
		idx := strings.IndexByte(w.pend, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(w.pend[:idx], "\r")
		w.pend = w.pend[idx+1:]
		w.emit(w.prefix + line)
		if w.buf != nil {
			w.buf.WriteString(line)
			w.buf.WriteByte('\n')
		}
	}
	return len(p), nil
}

func (w *prefixLineWriter) flush() {
	if strings.TrimSpace(w.pend) != "" {
		w.emit(w.prefix + w.pend)
		w.pend = ""
	}
}
