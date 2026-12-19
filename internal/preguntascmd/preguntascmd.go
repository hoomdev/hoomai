// Package preguntascmd implements `hoom preguntas show|responder <slug>` and
// `hoom preparar <slug>`: the CLI-first verbs for structured design questions
// and on-demand backlog refinement.
package preguntascmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/agentcmd"
	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/item"
	"github.com/hoomdev/hoomai/internal/lanzar"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/preguntas"
	"github.com/hoomdev/hoomai/internal/runcmd"
)

// EvidenceDir resolves where a card's questions file lives (its task worktree
// when open, else the project root).
func EvidenceDir(root, base, blockOn, slug string) (string, boardcmd.Card, error) {
	c, err := boardcmd.CardFor(root, base, blockOn, slug, time.Now().UTC())
	if err != nil {
		return "", boardcmd.Card{}, err
	}
	if c.Evidence.Source == boardcmd.SourceWorktree {
		return filepath.Join(root, filepath.FromSlash(c.Evidence.Dir)), c, nil
	}
	return root, c, nil
}

// RunPreguntas executes `hoom preguntas show|responder <slug> ...`.
func RunPreguntas(m *manifest.Manifest, args []string, stdin io.Reader, stdout io.Writer, tty bool) error {
	if len(args) == 0 {
		return fmt.Errorf("uso: hoom preguntas show <slug> [--json] | responder <slug> [--resp P-1=\"...\",...] [--recomendadas] [--nota \"...\"] [--continuar] [--json]")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "show":
		return runShow(m, rest, stdout)
	case "responder":
		return runResponder(m, rest, stdin, stdout, tty)
	default:
		return fmt.Errorf("subcomando desconocido %q (show|responder)", sub)
	}
}

func runShow(m *manifest.Manifest, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("preguntas show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emitir como JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("uso: hoom preguntas show <slug> [--json]")
	}
	slug := fs.Arg(0)
	dir, _, err := EvidenceDir(m.Dir, m.BaseBranch, m.FindingsBlockOn(), slug)
	if err != nil {
		return err
	}
	doc, ok, err := preguntas.Load(dir, slug)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no hay preguntas para %q (%s)", slug, preguntas.RelPath(slug))
	}
	if *asJSON {
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
	fmt.Fprintf(stdout, "hoom preguntas: %s (ronda %d)\n", slug, doc.Ronda)
	if doc.Resumen != "" {
		fmt.Fprintf(stdout, "  resumen: %s\n", doc.Resumen)
	}
	for _, p := range doc.Preguntas {
		fmt.Fprintf(stdout, "\n  %s: %s\n", p.ID, p.Texto)
		for i, o := range p.Opciones {
			marca := ""
			if o == p.Recomendada {
				marca = " (Recomendada)"
			}
			fmt.Fprintf(stdout, "    %d) %s%s\n", i+1, o, marca)
		}
		if p.Respuesta != "" {
			fmt.Fprintf(stdout, "    -> respuesta: %s\n", p.Respuesta)
		}
	}
	if len(doc.SubtareasPropuestas) > 0 {
		fmt.Fprintln(stdout, "\n  subtareas propuestas:")
		for _, s := range doc.SubtareasPropuestas {
			fmt.Fprintf(stdout, "    - %s (%s)\n", s.Titulo, s.Slug)
		}
	}
	if doc.Respondida() {
		fmt.Fprintf(stdout, "\n  respondida por %s el %s\n", doc.RespondidaPor, doc.RespondidaEn.Format(time.RFC3339))
	}
	return nil
}

func runResponder(m *manifest.Manifest, args []string, stdin io.Reader, stdout io.Writer, tty bool) error {
	fs := flag.NewFlagSet("preguntas responder", flag.ContinueOnError)
	var resps multiFlag
	fs.Var(&resps, "resp", `respuesta en formato ID="valor" (repetible)`)
	recomendadas := fs.Bool("recomendadas", false, "usar la opcion recomendada en las preguntas no especificadas")
	nota := fs.String("nota", "", "nota adicional para el rol")
	continuar := fs.Bool("continuar", false, "relanzar al rol enseguida con las respuestas")
	otraRonda := fs.Bool("otra-ronda", false, "permitir una segunda ronda de aclaracion si hace falta")
	provider := fs.String("provider", "", "provider para --continuar")
	model := fs.String("model", "", "modelo para --continuar")
	effort := fs.String("effort", "", "esfuerzo para --continuar")
	asJSON := fs.Bool("json", false, "emitir como JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("uso: hoom preguntas responder <slug> [--resp P-1=\"...\"] [--recomendadas] [--nota \"...\"] [--continuar]")
	}
	slug := fs.Arg(0)
	dir, _, err := EvidenceDir(m.Dir, m.BaseBranch, m.FindingsBlockOn(), slug)
	if err != nil {
		return err
	}
	doc, ok, err := preguntas.Load(dir, slug)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no hay preguntas para %q (%s)", slug, preguntas.RelPath(slug))
	}

	mapa := map[string]string{}
	for _, entry := range resps {
		k, v, hasEq := strings.Cut(entry, "=")
		if !hasEq || strings.TrimSpace(k) == "" {
			return fmt.Errorf("formato de --resp invalido %q (esperado ID=valor)", entry)
		}
		mapa[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if *recomendadas {
		for _, p := range doc.Preguntas {
			if mapa[p.ID] == "" && p.Recomendada != "" {
				mapa[p.ID] = p.Recomendada
			}
		}
	}
	if len(mapa) < len(doc.Preguntas) && tty && !*asJSON {
		if err := pedirInteractivo(doc, mapa, stdin, stdout); err != nil {
			return err
		}
	}

	saved, err := preguntas.ResponderConOpciones(dir, slug, mapa, *nota, os.Getenv(runcmd.EnvRole), *otraRonda)
	if err != nil {
		return err
	}
	if !*asJSON {
		fmt.Fprintf(stdout, "hoom preguntas: respuestas guardadas en %s\n", preguntas.RelPath(slug))
	}
	if *continuar {
		rol := lanzar.RolEsperandoRespuestas(m.Dir, slug)
		if rol == "" {
			rol = strings.TrimSpace(saved.Rol)
		}
		if rol == "analista" || rol == "designer" {
			o := agentcmd.Options{
				Role:     rol,
				Provider: strings.TrimSpace(*provider),
				Task:     slug,
				Prompt:   fmt.Sprintf("Continua el trabajo de la tarjeta %s con las decisiones respondidas.\n\n%s", slug, saved.BloqueRespuestas()),
				Model:    strings.TrimSpace(*model),
				Effort:   strings.TrimSpace(*effort),
			}
			if o.Provider != "" {
				if sid := lanzar.SesionPreguntasCaliente(m.Dir, slug, o.Provider, time.Now().UTC()); sid != "" {
					o.ResumeID = sid
				}
			}
			ares, aerr := agentcmd.Run(m.Dir, m.BaseBranch, o, stdout)
			if aerr != nil {
				return aerr
			}
			if ares.ExitCode != 0 {
				return fmt.Errorf("el %s cerro con exit %d: %s", rol, ares.ExitCode, ares.Note)
			}
		} else {
			act := boardcmd.ActPedirArquitecto
			if rol == "writer" {
				act = boardcmd.ActPedirWriter
			}
			tr, err := lanzar.Lanzar(context.Background(), lanzar.Params{
				Root: m.Dir, Manifest: m, Eco: stdout,
			}, slug, lanzar.Request{
				Action:   act,
				Provider: *provider,
				Model:    *model,
				Effort:   *effort,
			})
			if err != nil {
				return err
			}
			fin := tr.Wait()
			if fin.Err != nil {
				return fin.Err
			}
			if fin.Agent != nil && fin.Agent.ExitCode != 0 {
				return fmt.Errorf("el %s cerro con exit %d: %s", tr.Role, fin.Agent.ExitCode, fin.Agent.Note)
			}
		}
	}
	if *asJSON {
		raw, err := json.MarshalIndent(saved, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(raw))
		return err
	}
	if !*continuar {
		fmt.Fprintf(stdout, "  siguiente: hoom pedir arquitecto %s\n", slug)
	}
	return nil
}

// RunPreparar implements `hoom preparar <slug>`: an explicit on-demand launch
// of the architect focused on reading PRD/context/code and either raising
// structured questions (.preguntas.yaml) or writing the spec directly.
func RunPreparar(m *manifest.Manifest, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("preparar", flag.ContinueOnError)
	provider := fs.String("provider", "", "provider de IA")
	model := fs.String("model", "", "modelo")
	effort := fs.String("effort", "", "esfuerzo")
	budget := fs.Float64("budget-usd", 0, "tope en USD")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("uso: hoom preparar <slug> [--provider p] [--model m] [--effort e] [--budget-usd x]")
	}
	slug := fs.Arg(0)
	if !item.ValidSlug(slug) {
		return fmt.Errorf("slug invalido %q: minusculas, numeros y guiones", slug)
	}
	c, err := boardcmd.CardFor(m.Dir, m.BaseBranch, m.FindingsBlockOn(), slug, time.Now().UTC())
	if err != nil {
		return err
	}
	var bud *float64
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "budget-usd" {
			v := *budget
			bud = &v
		}
	})
	pedido := fmt.Sprintf("Prepara la tarjeta %q (%s). Lee el pedido, .hoom/intake/ y el codigo relevante. "+
		"Si hay decisiones de producto/diseno abiertas o conviene partirla en subtareas, deja SOLO %s (ronda 1, max 5 preguntas cerradas con recomendada y/o subtareas_propuestas) y termina. "+
		"Si todo esta claro sin ambiguedades, escribi directamente .hoom/specs/%s.md.",
		c.Item.Titulo, slug, preguntas.RelPath(slug), slug)
	if p := strings.TrimSpace(c.Item.Pedido); p != "" {
		pedido += "\nPedido: " + p
	}
	tr, err := lanzar.Lanzar(context.Background(), lanzar.Params{
		Root: m.Dir, Manifest: m, Eco: stdout,
	}, slug, lanzar.Request{
		Action:    boardcmd.ActPedirArquitecto,
		Provider:  *provider,
		Model:     *model,
		Effort:    *effort,
		BudgetUSD: bud,
		Pedido:    pedido,
	})
	if err != nil {
		return err
	}
	fin := tr.Wait()
	if fin.Err != nil {
		return fin.Err
	}
	if fin.Agent != nil && fin.Agent.ExitCode != 0 {
		return fmt.Errorf("preparar termino con exit %d: %s", fin.Agent.ExitCode, fin.Agent.Note)
	}
	return nil
}

func pedirInteractivo(doc preguntas.Documento, mapa map[string]string, stdin io.Reader, stdout io.Writer) error {
	sc := bufio.NewScanner(stdin)
	if doc.Resumen != "" {
		fmt.Fprintf(stdout, "%s\n\n", doc.Resumen)
	}
	for _, p := range doc.Preguntas {
		if strings.TrimSpace(mapa[p.ID]) != "" {
			continue
		}
		fmt.Fprintf(stdout, "%s: %s\n", p.ID, p.Texto)
		for i, o := range p.Opciones {
			marca := ""
			if o == p.Recomendada {
				marca = " (Recomendada)"
			}
			fmt.Fprintf(stdout, "  %d) %s%s\n", i+1, o, marca)
		}
		if p.Recomendada != "" {
			fmt.Fprintf(stdout, "Elige numero o escribe texto [Enter = %s]: ", p.Recomendada)
		} else {
			fmt.Fprintf(stdout, "Elige numero o escribe texto: ")
		}
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				return err
			}
			return errors.New("entrada cerrada antes de responder todas las preguntas")
		}
		val := strings.TrimSpace(sc.Text())
		if val == "" && p.Recomendada != "" {
			val = p.Recomendada
		} else if n, err := strconv.Atoi(val); err == nil && n >= 1 && n <= len(p.Opciones) {
			val = p.Opciones[n-1]
		}
		mapa[p.ID] = val
	}
	return nil
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}
