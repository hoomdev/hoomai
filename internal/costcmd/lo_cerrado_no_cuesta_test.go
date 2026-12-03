// Tests adversariales del spec .hoom/specs/lo-cerrado-no-cuesta.md sobre
// costcmd.HoyEn por nombre (CA-835). Escritos desde el spec y el contrato
// publico de costcmd (HoyEn, Hoy), sin leer la implementacion.
//
// Contrato: un run se llama <AAAAMMDD>T<HHMMSS>_<hex>, en UTC. HoyEn abre
// solo los .meta.json cuyo nombre cae en una fecha UTC que toca el dia de
// ahora en su zona, o la anterior o la siguiente a esas, mas los que no
// tienen un nombre de esa forma. Suma lo mismo que hoy: por created_at en la
// zona de ahora.
//
// El oraculo de "lo mismo que leyendo todos" es la cuenta a mano sobre todos
// los meta del fixture: los que tienen created_at, en la zona de ahora, en la
// fecha de ahora; costo sumado de los que lo informan y contados los que no.
//
// Todo identificador de este archivo lleva el prefijo lcn.
package costcmd_test

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hoomdev/hoomai/internal/costcmd"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/runcmd"
)

var (
	lcnMenos12 = time.FixedZone("UTC-12", -12*3600)
	lcnMas14   = time.FixedZone("UTC+14", 14*3600)
	lcnZonas   = []*time.Location{lcnMenos12, lcnMas14, time.UTC, time.FixedZone("UTC+05:45", 5*3600+45*60)}
)

// lcnRun es un meta escrito en el fixture, con lo que el oraculo necesita.
type lcnRun struct {
	creado time.Time
	costo  *float64
}

type lcnProyecto struct {
	root string
	runs []lcnRun
	seq  int
}

func lcnNuevo(t *testing.T) *lcnProyecto {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &lcnProyecto{root: root}
}

// conNombre escribe <nombre>.meta.json con created_at creado (y lo anota para
// el oraculo).
func (p *lcnProyecto) conNombre(t *testing.T, nombre string, creado time.Time, costo *float64, status string) {
	t.Helper()
	m := runcmd.Meta{ID: nombre, Provider: "claude", Role: "writer", Task: "alfa", Dir: p.root, CreatedAt: creado, Status: status}
	if status != runcmd.StatusRunning {
		m.EndedAt = creado.Add(time.Minute)
	}
	if costo != nil {
		m.Usage = &providers.Usage{InputTokens: 10, OutputTokens: 1, CostUSD: costo, Turns: 1}
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(p.root, ".hoom", "runs", nombre+".meta.json")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	p.runs = append(p.runs, lcnRun{creado: creado, costo: costo})
}

// run escribe un run con el nombre que le da hoom: el segundo UTC de creado.
func (p *lcnProyecto) run(t *testing.T, creado time.Time, costo *float64, status string) {
	t.Helper()
	p.seq++
	p.conNombre(t, fmt.Sprintf("%s_%06x", creado.UTC().Format("20060102T150405"), 0xc00000+p.seq), creado, costo, status)
}

// oraculo cuenta leyendo todos.
func (p *lcnProyecto) oraculo(ahora time.Time) costcmd.Hoy {
	var h costcmd.Hoy
	y, m, d := ahora.Date()
	for _, r := range p.runs {
		ry, rm, rd := r.creado.In(ahora.Location()).Date()
		if ry != y || rm != m || rd != d {
			continue
		}
		h.Runs++
		if r.costo != nil {
			h.CostoUSD += *r.costo
		} else {
			h.SinCosto++
		}
	}
	return h
}

func lcnIgual(a, b costcmd.Hoy) bool {
	return a.Runs == b.Runs && a.SinCosto == b.SinCosto && math.Abs(a.CostoUSD-b.CostoUSD) < 1e-9
}

func lcnF(v float64) *float64 { return &v }

// lcnCostos va rotando entre costos distintos (potencias de dos, para que la
// suma no dependa del orden) y nil.
func lcnCosto(i int) *float64 {
	if i%4 == 3 {
		return nil
	}
	return lcnF(math.Ldexp(1, i%13-6))
}

var lcnStatus = []string{runcmd.StatusDone, runcmd.StatusDone, runcmd.StatusError, runcmd.StatusRunning}

// lcnFixtureMedianoche arma runs alrededor de la medianoche del 9 al 10 de
// noviembre de 2026 en cada zona de lcnZonas: cada 37 minutos de 4 dias antes
// a 4 dias despues, y en los bordes exactos de cada dia local (00:00:00,
// 00:00:00.5, 23:59:59, 23:59:59.999999999) de cada zona.
func lcnFixtureMedianoche(t *testing.T) *lcnProyecto {
	t.Helper()
	p := lcnNuevo(t)
	desde := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	hasta := time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC)
	i := 0
	for c := desde; c.Before(hasta); c = c.Add(37 * time.Minute) {
		p.run(t, c, lcnCosto(i), lcnStatus[i%len(lcnStatus)])
		i++
	}
	for _, z := range lcnZonas {
		for _, dia := range []int{8, 9, 10, 11} {
			for _, b := range []time.Time{
				time.Date(2026, 11, dia, 0, 0, 0, 0, z),
				time.Date(2026, 11, dia, 0, 0, 0, 500000000, z),
				time.Date(2026, 11, dia, 23, 59, 59, 0, z),
				time.Date(2026, 11, dia, 23, 59, 59, 999999999, z),
			} {
				p.run(t, b, lcnCosto(i), lcnStatus[i%len(lcnStatus)])
				i++
			}
		}
	}
	return p
}

// CA-835: con ahora cerca de la medianoche (justo antes, en el instante y
// justo despues), en UTC-12, UTC+14 (y UTC, UTC+05:45), HoyEn suma lo mismo
// que leyendo todos.
func TestCA835_HoyEnCercaDeLaMedianocheSumaLoMismoQueLeyendoTodos(t *testing.T) {
	p := lcnFixtureMedianoche(t)
	for _, z := range lcnZonas {
		for _, dia := range []int{9, 10} {
			for _, ahora := range []time.Time{
				time.Date(2026, 11, dia, 23, 59, 59, 999999999, z),
				time.Date(2026, 11, dia, 23, 59, 59, 0, z),
				time.Date(2026, 11, dia, 0, 0, 0, 0, z),
				time.Date(2026, 11, dia, 0, 0, 0, 1, z),
				time.Date(2026, 11, dia, 0, 0, 30, 0, z),
				time.Date(2026, 11, dia, 12, 0, 0, 0, z),
			} {
				quiero := p.oraculo(ahora)
				got, err := costcmd.HoyEn(p.root, ahora)
				if err != nil {
					t.Fatalf("CA-835: HoyEn(%s): %v", ahora, err)
				}
				if !lcnIgual(got, quiero) {
					t.Fatalf("CA-835: HoyEn con ahora %s suma lo mismo que leyendo todos: quiero %+v, fue %+v", ahora, quiero, got)
				}
				if quiero.Runs == 0 {
					t.Fatalf("fixture: con ahora %s hay runs de hoy", ahora)
				}
			}
		}
	}
}

// CA-835: un .meta.json con nombre de hace 10 dias (o de dentro de 10 dias)
// y created_at de hoy no suma: el nombre manda. Uno con un nombre que no es
// de run (sin _hex, a mano, con forma de veredicto) se lee y suma por su
// created_at; uno con nombre que no es de run y created_at de otro dia no.
func TestCA835_ElNombreMandaYLoQueNoEsNombreDeRunSeLee(t *testing.T) {
	for _, z := range []*time.Location{lcnMenos12, lcnMas14, time.UTC} {
		ahora := time.Date(2026, 11, 9, 23, 59, 0, 0, z)
		hoy := time.Date(2026, 11, 9, 12, 0, 0, 0, z)
		p := lcnNuevo(t)
		// dos de hoy con su nombre de siempre: suman
		p.run(t, hoy, lcnF(1), runcmd.StatusDone)
		p.run(t, hoy.Add(time.Hour), nil, runcmd.StatusDone)
		base, err := costcmd.HoyEn(p.root, ahora)
		if err != nil || base.Runs != 2 || base.SinCosto != 1 || math.Abs(base.CostoUSD-1) > 1e-9 {
			t.Fatalf("CA-835 (%s): fixture: dos de hoy, 1 USD, 1 sin costo: %+v %v", z, base, err)
		}
		// nombre de hace 10 dias, created_at de hoy: no suma
		hace10 := hoy.Add(-10 * 24 * time.Hour).UTC().Format("20060102T150405")
		p.conNombre(t, hace10+"_0a0a0a", hoy, lcnF(64), runcmd.StatusDone)
		// nombre de dentro de 10 dias, created_at de hoy: tampoco
		en10 := hoy.Add(10 * 24 * time.Hour).UTC().Format("20060102T150405")
		p.conNombre(t, en10+"_0b0b0b", hoy, lcnF(128), runcmd.StatusDone)
		got, err := costcmd.HoyEn(p.root, ahora)
		if err != nil {
			t.Fatal(err)
		}
		if !lcnIgual(got, base) {
			t.Fatalf("CA-835 (%s): un meta con nombre de hace 10 (o dentro de 10) dias y created_at de hoy no suma: quiero %+v, fue %+v", z, base, got)
		}
		// nombres que no son de run: se leen
		quiero := base
		for i, nombre := range []string{"a-mano", hoy.UTC().Format("20060102T150405"), "2026-11-09T10-00-00Z_abcd1234", "run_de_hoy"} {
			c := float64(i + 2)
			p.conNombre(t, nombre, hoy.Add(time.Duration(i)*time.Minute), &c, runcmd.StatusDone)
			quiero.Runs++
			quiero.CostoUSD += c
		}
		// un nombre que no es de run con created_at de otro dia: se lee y no suma
		p.conNombre(t, "otro-dia", hoy.Add(-3*24*time.Hour), lcnF(256), runcmd.StatusDone)
		got, err = costcmd.HoyEn(p.root, ahora)
		if err != nil {
			t.Fatal(err)
		}
		if !lcnIgual(got, quiero) {
			t.Fatalf("CA-835 (%s): los meta con un nombre que no es de run se leen y suman por created_at: quiero %+v, fue %+v", z, quiero, got)
		}
	}
}

// CA-835 (propiedad): para proyectos al azar (runs con su nombre de siempre
// en instantes al azar de +-5 dias, algunos con nombres que no son de run) y
// un ahora al azar (la mitad, a menos de 2 minutos de una medianoche local)
// en una zona al azar de -12:00 a +14:00 en cuartos de hora, HoyEn suma lo
// mismo que leyendo todos. La semilla queda en la falla.
func TestCA835_PropiedadHoyEnSumaLoMismoQueLeyendoTodos(t *testing.T) {
	semilla := time.Now().UnixNano()
	rng := rand.New(rand.NewSource(semilla))
	for it := 0; it < 40; it++ {
		zona := time.FixedZone(fmt.Sprintf("z%d", it), (rng.Intn(26*4+1)-12*4)*15*60)
		dia := time.Date(2026, time.Month(1+rng.Intn(12)), 1+rng.Intn(28), 0, 0, 0, 0, zona)
		var ahora time.Time
		if rng.Intn(2) == 0 {
			ahora = dia.Add(time.Duration(rng.Int63n(int64(4*time.Minute))) - 2*time.Minute)
		} else {
			ahora = dia.Add(time.Duration(rng.Int63n(int64(24 * time.Hour))))
		}
		p := lcnNuevo(t)
		n := 10 + rng.Intn(30)
		for i := 0; i < n; i++ {
			creado := ahora.Add(time.Duration(rng.Int63n(int64(10*24*time.Hour))) - 5*24*time.Hour)
			if rng.Intn(4) == 0 {
				// cerca de una medianoche local de la zona de ahora
				y, m, d := creado.In(zona).Date()
				creado = time.Date(y, m, d, 0, 0, 0, 0, zona).Add(time.Duration(rng.Int63n(int64(2*time.Minute))) - time.Minute)
			}
			if rng.Intn(10) == 0 {
				p.conNombre(t, fmt.Sprintf("a-mano-%d", i), creado, lcnCosto(rng.Intn(100)), runcmd.StatusDone)
				continue
			}
			p.run(t, creado, lcnCosto(rng.Intn(100)), lcnStatus[rng.Intn(len(lcnStatus))])
		}
		quiero := p.oraculo(ahora)
		got, err := costcmd.HoyEn(p.root, ahora)
		if err != nil {
			t.Fatalf("CA-835: semilla %d: HoyEn(%s): %v", semilla, ahora, err)
		}
		if !lcnIgual(got, quiero) {
			t.Fatalf("CA-835: semilla %d, iteracion %d: HoyEn con ahora %s suma lo mismo que leyendo todos: quiero %+v, fue %+v",
				semilla, it, ahora, quiero, got)
		}
	}
}
