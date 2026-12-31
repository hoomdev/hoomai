// hoom is the hoomAI CLI: an AI- and stack-agnostic verification harness.
// Trust never lives in the agent; it lives in deterministic gates bound to
// Git-derived scope, recorded as append-only verdicts that travel with the
// project.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hoomdev/hoomai/internal/agentcmd"
	"github.com/hoomdev/hoomai/internal/agents"
	"github.com/hoomdev/hoomai/internal/approval"
	"github.com/hoomdev/hoomai/internal/archivarcmd"
	"github.com/hoomdev/hoomai/internal/boardcmd"
	"github.com/hoomdev/hoomai/internal/checkcmd"
	"github.com/hoomdev/hoomai/internal/cliargs"
	"github.com/hoomdev/hoomai/internal/cockpitcmd"
	"github.com/hoomdev/hoomai/internal/contextcmd"
	"github.com/hoomdev/hoomai/internal/costcmd"
	"github.com/hoomdev/hoomai/internal/encierro"
	"github.com/hoomdev/hoomai/internal/entorno"
	"github.com/hoomdev/hoomai/internal/finding"
	"github.com/hoomdev/hoomai/internal/gccmd"
	"github.com/hoomdev/hoomai/internal/gitx"
	"github.com/hoomdev/hoomai/internal/initcmd"
	"github.com/hoomdev/hoomai/internal/itemcmd"
	"github.com/hoomdev/hoomai/internal/manifest"
	"github.com/hoomdev/hoomai/internal/pilotocmd"
	"github.com/hoomdev/hoomai/internal/preguntascmd"
	"github.com/hoomdev/hoomai/internal/profiles"
	"github.com/hoomdev/hoomai/internal/providers"
	"github.com/hoomdev/hoomai/internal/ratchet"
	"github.com/hoomdev/hoomai/internal/report"
	"github.com/hoomdev/hoomai/internal/reviewcmd"
	"github.com/hoomdev/hoomai/internal/rolescmd"
	"github.com/hoomdev/hoomai/internal/runcmd"
	"github.com/hoomdev/hoomai/internal/servecmd"
	"github.com/hoomdev/hoomai/internal/spec"
	"github.com/hoomdev/hoomai/internal/statuscmd"
	"github.com/hoomdev/hoomai/internal/tablero"
	"github.com/hoomdev/hoomai/internal/tarjetacmd"
	"github.com/hoomdev/hoomai/internal/taskcmd"
	"github.com/hoomdev/hoomai/internal/verdict"
	"github.com/hoomdev/hoomai/internal/verifycmd"
)

var version = "0.19.1"

// usage is assembled, not copied: the 'Flags de verify:' block IS
// verifycmd.UsageText, so 'hoom help' and 'hoom verify --help' cannot
// diverge. Two texts that swear to be equal drift apart; one constant cannot.
const usage = usageAntesDeVerify + verifycmd.UsageText + "\n" + usageDespuesDeVerify

const usageAntesDeVerify = `hoomAI %s - harness de verificacion agnostico de IA y de stack; el tablero en la terminal: hoom tablero

Uso: hoom <comando> [flags]

Comandos:
  init        Detecta el stack y las herramientas del proyecto; crea hoom.yaml + .hoom/
  upgrade     Actualiza un hoom.yaml existente: por defecto solo agrega secciones
              nuevas sin tocar gates ni rutas; con --defaults aplica tambien los
              defaults rapidos de ahorro de tokens/CPU (autonomia, rutas UI, gates,
              aplica_en, diff_cmd, {threads}) y actualiza .hoom/agents/, conserva lo
              que ya declaras en agents y review y avisa lo distinto; con --rapido
              aplica --defaults + umbral_producto=750 + --local (same_provider en
              .hoom/local.yaml si solo hay 1 CLI) [--rapido] [--defaults] [--local] [--dry-run] [dir]
  verify      Ejecuta los gates del manifiesto y emite un veredicto
  report      Muestra historial y tendencia de veredictos
  check       Compara el arbol actual contra el ultimo veredicto (huella + verde)
  status      La ventana del arbitro: check, veredicto, verify en curso, runs
              con su rol y lo que costaron, SOBRES en curso (que rol, que
              provider, en que paso) y el ultimo cerrado, tareas y hallazgos
              [--json | --watch]
  cockpit     Arma el puesto completo sobre tmux/zellij: tu CLI de IA en un
              pane real + status --watch al lado [--provider p] [--task slug]
  ratchet     El trinquete: calidad que solo puede subir. init crea la linea
              base (.hoom/ratchet.json); 'verify --full' la compara y aprieta;
              lower <metrica> --to <v> --reason "..." la afloja CON registro
  serve       HoomAI Studio: dashboard local embebido en el binario (lectura + acciones con token)
  task        Tareas paralelas aisladas en worktrees: start <slug> | list | done <slug>
              (done registra hecho_en y commit_final en el item de la tarea y, con
              la rama ya integrada, sella la tarea: hoom archivar)
              | discard <slug> [--yes]: vuelve a HEAD lo sin guardar fuera de .hoom/
  item        La tarjeta como archivo (.hoom/items/<slug>.yaml, viaja en git):
              add "<titulo>" [--tipo feature|bug|refactor|seguridad|docs|test|prototipo]
              [--prioridad p] [--riesgo r] [--reviewer-provider p] [--reviewer-model m]
              [--presupuesto-usd x] [--pedido "..."] [--slug s] | list | show <slug>
              [--auto hasta-humano] (piloto automatico; exige
              --presupuesto-usd)
              | save <slug> (commitea lo que la tarjeta tiene sin guardar)
              | set <slug> [--riesgo bajo|normal|alto] [--auto hasta-humano|no]
              [--reviewer-provider p|auto] [--reviewer-model m|auto]
              [--presupuesto-usd x] (lo cambia una persona)   [--json]
  board       El tablero: la columna de cada item sale de su evidencia
              (spec, aprobacion, tests, veredicto, review, cierre); nadie la
              escribe y nada se guarda [--json]
              | board doctor [--json]: donde la evidencia no es coherente
              (spec editado tras aprobarlo, cambios sin veredicto, verde
              vencido, sobres huerfanos, items sin spec, evidencia sin item),
              cada problema con su accion exacta; solo lee, sale con 0
  tablero     El tablero en la terminal, a pantalla completa: donde esta cada
              tarjeta, que le falta, que corre y que se puede hacer; una tecla
              por accion (? muestra las teclas) y cada accion ejecuta un verbo
              de la tarjeta (pedir, siguiente, aprobar, guardar, integrar,
              reanudar, usar); necesita una terminal (sin ella: hoom board)
  piloto      El piloto automatico de una tarjeta o de la cola en primer plano:
              guarda, decide y lanza hasta tu proxima columna o un tope; una linea por
              decision; nunca aprueba ni integra (auto: hasta-humano)
              <slug> [--json] | --cola [--concurrencia N] [--disenar] [--max-usd X] [--json]
              | --disenar [--concurrencia N] [--max-usd X] [--json]
  costo       Costo por tarea, con la ventana de la cuenta durante los runs:
              tokens por provider (nuevos, cache leido, salida, razonamiento),
              USD equivalente API y movimiento de las ventanas de 5h y de la
              semana; con <slug>, por rol y por ronda de review; solo lee
              [<slug>] [--json]
  gc          Lo terminado deja de ocupar disco: lista (y con --borrar borra)
              la narracion .jsonl de los runs terminados hace mas de --dias
              dias (30 por defecto; el .meta.json queda) y lista lo ajeno de
              .hoom/cache, que nunca borra [--borrar] [--dias <n>] [dir]
  archivar    Lo cerrado se archiva: los registros commiteados de cada tarjeta
              en Hecho pasan a su archivo de tarea .hoom/archivo/<AAAA>/<slug>.jsonl
              y sus sueltos se borran, con prueba de que la lectura da lo mismo;
              en seco salvo --si; una tarea sin tarjeta se sella nombrandola
              [<slug>...] [--si] [--json]
  roles       Matriz de enforcement: que puede leer, escribir y ejecutar cada
              rol con cada provider, con que mecanismo y en que categoria
              (ENFORCED|POST-VERIFIED|BEST-EFFORT|UNSUPPORTED)
              [--role r] [--provider p] [--json]
  spec        Aprobacion humana atada al contenido: approve <ruta> | status <ruta>
  context     Salud del contexto: intake, vision/backlog, preguntas abiertas,
              staleness. Amarillos honestos; informa, nunca bloquea [--json]
  finding     Hallazgos de review como artefactos append-only (.hoom/findings/):
              add --sev low|medium|high [--lens l] [--file f] [--task slug] "<descripcion>"
                (sin --task toma HOOM_TASK, que hoom pone en cada run con tarea)
              resolve <id> --as corregido|refutado --evidence "<por que>"
              raise <id> --reason "<por que>"   (una persona lo hace bloquear)
              list [--open] [--json]   (cerrar SIN evidencia esta prohibido;
                cada abierto dice 'bloquea: <motivo>' o 'pendiente')
              Con 'findings: { block_on: low|medium|high }' en hoom.yaml,
              verify suma el gate findings_open: ROJO con hallazgos abiertos
              de esa severidad o mayor (con --spec: los de la tarea del spec
              y los sin tarea). Sin evidencia, una resolucion no cierra nada
  providers   Detecta las CLIs de IA instaladas y las capacidades que declara
              cada una (claude|opencode|codex|gemini) [--json]
  run         Lanza tu CLI de IA en headless: --provider <p> [--task <slug>] "<prompt>"
              hoom NUNCA llama a una API de IA: ejecuta TU CLI como subproceso.
              Narracion en .hoom/runs/ (local, fuera de la huella y de Git).
              Cierra diciendo lo que costo: lo que el provider no reporta se
              dice ("sin dato de costo"), nunca se rellena con ceros.
              Opciones de sesion, modelo, system prompt, tools y topes abajo.
  agent       El sobre determinista de un rol: contrato como system prompt,
              herramientas y scope de escritura. Corre el CLI UNA vez y cierra
              con evidencia: scope (que toco el rol) -> verify -> check.
              Deja registro en .hoom/envelopes/ (local): por eso 'hoom status'
              y el Studio pueden ver el sobre MIENTRAS corre
              --role <rol> [--task <slug>] [--spec <ruta>] "<pedido>"
              El test-writer corre en un ARBOL CIEGO (worktree disperso, sin
              implementacion en disco): la anti-circularidad deja de ser una
              regla de prompt y pasa a ser un hecho del sistema de archivos
  review      Review CRUZADA: corre el reviewer en un provider DISTINTO del que
              escribio, con la lente que sale de la evidencia (contrato 06) y
              los hallazgos que hoom VE aparecer en .hoom/findings/
              [--provider p] [--lens l] [--task <slug>] [--spec <ruta>]
              [--desde <commit> | --delta] [--base <ref>]
  hook        Instala el pre-push de Git que exige 'hoom check' antes de integrar
  agents      Instala los 10 contratos en .hoom/agents/ y AGENTS.md
              --target claude,opencode,codex,gemini|all genera ademas los
              subagentes NATIVOS de cada CLI desde los mismos contratos
  profiles    Lista los perfiles de stack embebidos
  version     Muestra la version

La tarjeta (cada verbo es una accion de la tarjeta, la misma que en el Studio):
  usar        Fija la tarjeta de la que hablan estos verbos: usar <slug> | usar
              (la muestra) | usar --ninguna (la quita); estado local
  pedir       Le pide trabajo a un rol: pedir <rol> [<slug>] [-m "<pedido>"];
              sin -m abre tu editor con el pedido que propone la tarjeta
  siguiente   Hace la accion principal de la tarjeta; nunca aprueba ni integra
  aprobar     Aprueba el spec de la tarjeta con tu identidad [--si]
  integrar    Cierra la tarea de la tarjeta, como 'hoom task done' [--si]
              [--merge [--borrar-rama] | --pr]
  guardar     Guarda en git lo que la tarjeta tiene sin guardar
  reanudar    Retoma la sesion del trabajo cortado de la tarjeta
  preguntas   Ver o responder preguntas de diseno de una tarjeta:
              preguntas show <slug> | responder <slug> [--recomendadas] [--continuar] [--otra-ronda]
  preparar    Lanza al arquitecto para analizar la tarjeta y dejar preguntas o el spec
  La tarjeta sale del argumento <slug>, de la carpeta (dentro de
  .hoom/worktrees/<slug>/) o de la fijada con 'hoom usar', en ese orden, y
  cada verbo dice de donde la saco antes de hacer nada.
  Los valores de un lanzamiento (provider, modelo, esfuerzo, presupuesto y
  tiempo limite) salen, en este orden, del comando (--provider, --model,
  --effort, --budget-usd, --timeout), de agents.<rol> (o review:) en el
  hoom.yaml del proyecto, de lo que propone la tarjeta y del provider; antes
  de lanzar se imprimen con su origen y con el comando largo equivalente.

Flags de init:
  --profile <nombre>   Fuerza un perfil (laravel|kmp|kmp-compose|go)
  --name <proyecto>    Nombre del proyecto (default: nombre del directorio)

Flags de verify:
`

const usageDespuesDeVerify = `
Flags de report:
  -n <cantidad>        Cantidad de veredictos recientes a mostrar (default 10)
  --json               Emite el historial como JSON en stdout

Flags de check:
  --json               Emite el resultado como JSON en stdout (mismo exit code)

Flags de status:
  --json               Emite el snapshot como JSON en stdout
  --watch              Refresca en vivo (requiere TTY; sin TTY imprime una vez)

Flags de cockpit:
  --provider <p>       CLI de IA a lanzar (claude|opencode|codex|gemini);
                       omitido: se usa la unica instalada, jamas se adivina
  --task <slug>        Monta el cockpit dentro del worktree de esa tarea (con tmux,
                       crear la sesion la registra en el item: writer declarado)
  --mux tmux|zellij    Fuerza el multiplexor (default: tmux, luego zellij)

Flags de run (lo que el provider no soporta se ignora CON aviso en el log;
              --strict lo vuelve error antes de crear el run):
  --resume <id>        Reanuda esa sesion del provider (la imprime un run anterior)
  --model <m>          Modelo, en el vocabulario del provider (ej: sonnet)
  --system-prompt <t>  Texto que se AGREGA al system prompt del provider;
                       @ruta lee un archivo (ej: @.hoom/agents/04-writer.md)
  --allow-tools a,b    Herramientas permitidas (vocabulario del provider)
  --deny-tools a,b     Herramientas prohibidas
  --max-turns n        Tope de turnos del agente (0 = sin tope)
  --budget-usd x       Tope de gasto en USD (0 = sin tope)
  --timeout d          Tiempo limite de cada invocacion, entre 1m y 12h
                       (ej. 45m, 1h30m); sin el: 30m
  --strict             Campo no soportado = error, no aviso. Con strict,
  --unattended         Nadie responde prompts: el CLI recibe de entrada las
                       herramientas de lectura, escritura y shell (en Claude,
                       --allowedTools explicito; en Codex, sandbox workspace-write)
                       continuar una sesion en un provider que no puede
                       (ni --resume ni --continue) tambien es error: una
                       invocacion nueva empezaria de cero y eso no es continuar

Flags de agent (lo que no se pasa sale de agents.<rol> del hoom.yaml del
              proyecto, despues del provider):
  --provider <p>       Provider; vacio = agents.<rol>.provider o el primero
                       instalado que soporte system prompt
  --model <m>          Modelo; vacio = agents.<rol>.model o el del provider
  --effort <e>         Esfuerzo; vacio = agents.<rol>.effort o el del provider
                       (un provider que no lo soporta lo ignora con aviso)
  --budget-usd x       Tope en USD; sin el = agents.<rol>.budget_usd
  --timeout d          Tiempo limite, entre 1m y 12h; vacio =
                       agents.<rol>.timeout o 30m

Flags de serve:
  --addr host:puerto   Direccion de escucha (default 127.0.0.1:4666, solo loopback)

'hoom task list --json' emite el estado de las tareas como JSON en stdout.

Flags de review (no emite veredicto ni juzga el codigo: eso es de verify):
  --provider <p>       Provider de la review; vacio = el primero instalado que
                       sostenga el contrato y NO sea el del writer
  --lens <l>           risk|reliability|resilience|readability; vacio = la
                       regla del contrato 06 sobre la evidencia: el riesgo
                       efectivo y las lineas de producto del cambio
  --model <m>          Modelo del reviewer, en el vocabulario del provider;
                       vacio = review.model de hoom.yaml o el del provider
  --effort <e>         Esfuerzo del reviewer, en el vocabulario del provider;
                       vacio = review.effort de hoom.yaml o el del provider
  --same-provider      Revisar con el MISMO provider que escribio (queda
                       marcado 'no-cruzada'); igual review.same_provider: true
  --desde <commit>     Revisa solo de ese commit a HEAD (ancestro de HEAD); el
                       registro dice la cobertura: completa, delta o parcial
  --delta              Revisa solo lo que cambio desde la ultima review
                       completa o delta de la tarea (no va con --desde)
  --base <ref>         Base de la review; vacio = base_branch del hoom.yaml
                       del proyecto. Nunca sale del hoom.yaml de la rama
  --json               Emite el resultado de la review como JSON en stdout

Filosofia: veredicto ROJO = exit code 1. La narracion del agente no cuenta;
solo cuenta la evidencia. Gates ausentes se declaran en amarillo, jamas se ocultan.
`

func main() {
	// the step of the encierro, before anything else: when this hoom is that
	// step (contencion-del-writer) it never returns (the package's init
	// already did it; this call says so where main starts)
	encierro.Paso()
	// git must answer for the directory hoom names, never for the one a
	// hook or a shell points it at (finding 1e4b3e)
	gitx.LimpiarEntorno()
	if len(os.Args) < 2 {
		fmt.Printf(usage, version)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "init":
		err = cmdInit(args)
	case "upgrade":
		err = cmdUpgrade(args)
	case "verify":
		err = cmdVerify(args)
	case "report":
		err = cmdReport(args)
	case "check":
		err = cmdCheck(args)
	case "status":
		err = cmdStatus(args)
	case "cockpit":
		err = cmdCockpit(args)
	case "ratchet":
		err = cmdRatchet(args)
	case "serve":
		err = cmdServe(args)
	case "task":
		err = cmdTask(args)
	case "spec":
		err = cmdSpec(args)
	case "item":
		err = cmdItem(args)
	case "board":
		err = cmdBoard(args)
	case "costo":
		err = cmdCosto(args)
	case "gc":
		err = cmdGc(args)
	case "archivar":
		err = cmdArchivar(args)
	case "roles":
		err = cmdRoles(args)
	case "context":
		err = cmdContext(args)
	case "finding":
		err = cmdFinding(args)
	case "providers":
		err = cmdProviders(args)
	case "agent":
		err = cmdAgent(args)
	case "review":
		err = cmdReview(args)
	case "run":
		err = cmdRun(args)
	case "hook":
		err = cmdHook(args)
	case "agents":
		err = cmdAgents(args)
	case "tablero":
		os.Exit(tablero.Run(args, tablero.Real()))
	case "usar", "pedir", "siguiente", "aprobar", "integrar", "guardar", "reanudar":
		// the card verbs own their exit codes: 0, 1, 2 or the envelope's
		os.Exit(tarjetacmd.Run(cmd, args, tarjetacmd.Real()))
	case "piloto":
		// the pilot of a card in the foreground (autonomia-entre-firmas): it
		// owns its exit code, 0 in a human column or Hecho, 1 otherwise
		os.Exit(pilotocmd.Run(args, pilotocmd.Real()))
	case "preguntas":
		err = cmdPreguntas(args)
	case "preparar":
		err = cmdPreparar(args)
	case "profiles":
		for _, line := range profiles.Describe() {
			fmt.Println(line)
		}
	case "version":
		fmt.Println("hoom", version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, "hoom: comando desconocido %q\n\n", cmd)
		fmt.Printf(usage, version)
		os.Exit(2)
	}
	if err != nil {
		// Exit 2 = "no entendi el pedido"; exit 1 = "entendi y salio rojo".
		// Sin esa separacion un CI no distingue el codigo roto del script mal
		// escrito. El mensaje ya viene completo (razon + uso): no se prefija.
		var ue *cliargs.UsageError
		if errors.As(err, &ue) {
			fmt.Fprintln(os.Stderr, ue.Error())
			os.Exit(ue.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "hoom:", err)
		os.Exit(1)
	}
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	profileName := fs.String("profile", "", "perfil a usar (omite deteccion)")
	name := fs.String("name", "", "nombre del proyecto")
	_ = fs.Parse(args)
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	return initcmd.Run(dir, *name, *profileName)
}

func cmdUpgrade(args []string) error {
	fs := flag.NewFlagSet("upgrade", flag.ExitOnError)
	dryRun := fs.Bool("dry-run", false, "muestra que cambiaria y los avisos sin modificar archivos")
	defaults := fs.Bool("defaults", false, "aplica los defaults calibrados de ahorro de tokens, tiempos, autonomia, rutas UI y gates rapidos ({threads}, aplica_en, diff_cmd) y actualiza .hoom/agents/")
	rapido := fs.Bool("rapido", false, "preset rapido en 1 comando: aplica --defaults + review.umbral_producto=750 + --local (same_provider local si solo hay 1 CLI)")
	local := fs.Bool("local", false, "si esta maquina tiene un solo CLI con roles, configura .hoom/local.yaml con review.same_provider: true (y ventana_max: 80 si no soporta presupuesto USD)")
	_ = fs.Parse(args)
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	res, err := initcmd.Upgrade(dir, initcmd.UpgradeOptions{DryRun: *dryRun, Defaults: *defaults, Rapido: *rapido, Local: *local})
	if err != nil {
		return err
	}
	switch {
	case len(res.Added) == 0 && len(res.Updated) == 0 && len(res.Diferencias) > 0:
		fmt.Printf("hoom: a %s no le falta ninguna configuracion recomendada\n", res.Target)
	case len(res.Added) == 0 && len(res.Updated) == 0:
		fmt.Printf("hoom: %s ya tiene todas las configuraciones recomendadas\n", res.Target)
	case *dryRun:
		if len(res.Added) > 0 {
			fmt.Printf("hoom: [dry-run] se agregarian en %s: %s\n", res.Target, strings.Join(res.Added, ", "))
		}
		if len(res.Updated) > 0 {
			fmt.Printf("hoom: [dry-run] se actualizarian en %s: %s\n", res.Target, strings.Join(res.Updated, ", "))
		}
	default:
		if len(res.Added) > 0 {
			fmt.Printf("hoom: agregado en %s: %s\n", res.Target, strings.Join(res.Added, ", "))
		}
		if len(res.Updated) > 0 {
			fmt.Printf("hoom: actualizado en %s: %s\n", res.Target, strings.Join(res.Updated, ", "))
		}
	}
	if len(res.Diferencias) > 0 {
		fmt.Printf("hoom: se conservan tus valores distintos de los recomendados:\n")
		for _, d := range res.Diferencias {
			fmt.Printf("  %s\n", d)
		}
	}
	if res.AgentsUpdated {
		if *dryRun {
			fmt.Printf("hoom: [dry-run] se actualizarian los contratos en .hoom/agents/ y AGENTS.md\n")
		} else {
			fmt.Printf("hoom: contratos actualizados en .hoom/agents/ y AGENTS.md\n")
		}
	}
	for _, note := range res.LocalNotes {
		if *dryRun {
			fmt.Printf("hoom: [dry-run] %s\n", note)
		} else {
			fmt.Printf("hoom: %s\n", note)
		}
	}
	if len(res.Gitignored) > 0 {
		fmt.Printf("hoom: agregado %s a .hoom/.gitignore\n", strings.Join(res.Gitignored, ", "))
	}
	for _, w := range res.Warnings {
		fmt.Printf("hoom: aviso: %s\n", w)
	}
	return nil
}

// cmdVerify answers a badly written request BEFORE reading the project:
// ParseArgs runs before manifest.Load, so 'hoom verify show x' gets the
// argument error even where there is no hoom.yaml to load.
func cmdVerify(args []string) error {
	opt, err := verifycmd.ParseArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(verifycmd.UsageText) // pedir ayuda no es un error: stdout y 0
		return nil
	}
	if err != nil {
		return err
	}

	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	// Con --json stdout es del agente: la narracion de progreso se va por
	// stderr para que el veredicto quede parseable byte por byte.
	progreso := os.Stdout
	if opt.JSON {
		progreso = os.Stderr
	}
	fmt.Fprintf(progreso, "hoom: verificando %s (perfil %s, %d gates)...\n", m.Project, m.Profile, len(m.Gates))
	v, path, err := verifycmd.Run(m, opt)
	if err != nil {
		return err
	}
	if v.Entorno != nil {
		// where the gates ran, under the first line (verify-en-el-entorno)
		fmt.Fprintln(progreso, lineaEntorno(v.Entorno))
	}
	if opt.JSON {
		// In-band, machine-readable output for agents: no ANSI, pure JSON.
		raw, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(raw))
	} else {
		report.Render(os.Stdout, v, path)
		for _, e := range sugerenciasDelVerify(m, v) {
			fmt.Println(e.Sugerencia())
		}
	}
	if v.Verdict == "red" {
		os.Exit(1) // strict policy: red verdict = failing exit code
	}
	return nil
}

// lineaEntorno is verifycmd.LineaEntorno for the template of e, as written
// when every rune of it is printable and quoted (strconv.Quote) when one is
// not: a newline or an ANSI sequence in .hoom/local.yaml does not forge the
// lines a person or a CI reads after it.
func lineaEntorno(e *verdict.Entorno) string {
	plantilla := e.Ejecutar
	if strings.IndexFunc(plantilla, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		plantilla = strconv.Quote(plantilla)
	}
	return fmt.Sprintf(verifycmd.LineaEntorno, plantilla)
}

// sugerenciasDelVerify are the entornos of m's profile that `hoom verify`
// suggests below its report (verify-en-el-entorno, CA-769): only when a gate
// of v could not find its command (error with exit 127) and the main
// checkout has no .hoom/local.yaml at all (one without ejecutar is the
// person's choice already).
func sugerenciasDelVerify(m *manifest.Manifest, v *verdict.Verdict) []profiles.Entorno {
	falto := false
	for _, g := range v.Gates {
		if g.Status == verdict.StatusError && g.ExitCode == 127 {
			falto = true
		}
	}
	if !falto {
		return nil
	}
	principal, ok := gitx.CheckoutPrincipal(m.Dir)
	if !ok {
		principal = m.Dir
	}
	if _, err := os.Lstat(filepath.Join(principal, filepath.FromSlash(entorno.Ruta))); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return profiles.Sugerencias(m.Profile, m.Dir)
}

// cmdCheck is hoomAI's answer to RDD receipts without the ceremony: it
// deterministically proves that the CURRENT working tree is exactly what the
// latest verdict verified (fingerprint match) and that said verdict is green.
// Failure messages are in-band: they state the exact command to run next.
func cmdCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "emitir el resultado del check como JSON en stdout")
	_ = fs.Parse(args)
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	res, err := checkcmd.Run(m.Dir, m.BaseBranch)
	if err != nil {
		return err
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(raw))
		if !res.OK {
			os.Exit(1) // CA-3: mismo exit code que el modo texto
		}
		return nil
	}
	motivo := checkcmd.Motivo(res)
	switch res.Reason {
	case checkcmd.ReasonNoVerdict:
		fmt.Fprintf(os.Stderr, "hoom check: ROJO - %s. Accion: ejecuta 'hoom verify'.\n", motivo)
	case checkcmd.ReasonOnlyPartial:
		fmt.Fprintf(os.Stderr, "hoom check: ROJO - %s. Accion: ejecuta 'hoom verify' completo.\n", motivo)
	case checkcmd.ReasonRedVerdict:
		fmt.Fprintf(os.Stderr, "hoom check: ROJO - %s. Accion: corrige y ejecuta 'hoom verify'.\n", motivo)
	case checkcmd.ReasonDrift:
		fmt.Fprintf(os.Stderr, "hoom check: ROJO - %s.\n", motivo)
		fmt.Fprintf(os.Stderr, "  huella del veredicto: %s\n  huella actual:        %s\n", res.FingerprintVerdict, res.FingerprintNow)
		fmt.Fprintln(os.Stderr, "  Accion: ejecuta 'hoom verify' de nuevo sobre el estado actual.")
	default:
		fmt.Printf("hoom check: VERDE - el arbol actual coincide con el veredicto %s (huella %s)\n", res.VerdictID, res.FingerprintNow)
	}
	if !res.OK {
		os.Exit(1)
	}
	return nil
}

// cmdStatus renders the arbiter's window: read-only, never blocks, exit 0.
// The live discipline stays with check/verify; status only shows.
func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "emitir el snapshot como JSON en stdout (check, veredicto, runs, sobres, tareas, hallazgos, trinquete)")
	watch := fs.Bool("watch", false, "refrescar en vivo (requiere TTY)")
	_ = fs.Parse(args)
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	tty := false
	if fi, err := os.Stdout.Stat(); err == nil {
		tty = fi.Mode()&os.ModeCharDevice != 0
	}
	return statuscmd.Run(m.Dir, m.BaseBranch, os.Stdout, statuscmd.Options{
		JSON: *asJSON, Watch: *watch, TTY: tty, BlockOn: m.FindingsBlockOn(),
	})
}

// cmdRatchet manages the quality baseline: scaffold it, or loosen one
// metric with a mandatory, recorded reason. Tightening has no verb on
// purpose: only a measurement during verify --full moves a baseline up.
func cmdRatchet(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("uso: hoom ratchet init | lower <metrica> --to <valor> --reason \"<por que>\"")
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "init":
		p, err := ratchet.Init(m.Dir)
		if err != nil {
			return err
		}
		fmt.Printf("hoom ratchet: creado %s (viaja en Git)\n", p)
		fmt.Println("  declara metricas como comandos cuya ULTIMA linea de salida sea un numero:")
		fmt.Println(`    "metrics": {`)
		fmt.Println(`      "cobertura": {"cmd": "go test -cover ./... | ...", "direction": "up", "tolerance": 0.5}`)
		fmt.Println(`    }`)
		fmt.Println("  'hoom verify --full' congela la base en la primera corrida y desde ahi: solo sube.")
		return nil
	case "lower":
		if len(rest) < 1 || strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("uso: hoom ratchet lower <metrica> --to <valor> --reason \"<por que>\"")
		}
		name := rest[0]
		fs := flag.NewFlagSet("ratchet lower", flag.ExitOnError)
		to := fs.Float64("to", math.NaN(), "nueva base (peor que la actual)")
		reason := fs.String("reason", "", "razon del aflojamiento (obligatoria)")
		_ = fs.Parse(rest[1:])
		if math.IsNaN(*to) {
			return fmt.Errorf("falta --to <valor>")
		}
		ch, err := ratchet.Lower(m.Dir, name, *to, *reason)
		if err != nil {
			return err
		}
		fmt.Printf("hoom ratchet: %s aflojada %v -> %v\n  razon: %s\n  registro: history de .hoom/ratchet.json (queda en el diff de Git)\n",
			ch.Metric, *ch.From, ch.To, ch.Reason)
		return nil
	default:
		return fmt.Errorf("subcomando desconocido %q (init|lower)", sub)
	}
}

// cmdCockpit assembles the tmux/zellij layout: AI CLI + status --watch.
func cmdCockpit(args []string) error {
	fs := flag.NewFlagSet("cockpit", flag.ExitOnError)
	provider := fs.String("provider", "", "CLI de IA a lanzar (claude|opencode|codex|gemini)")
	task := fs.String("task", "", "slug de tarea: monta el cockpit en su worktree")
	mux := fs.String("mux", "", "multiplexor a usar (tmux|zellij)")
	_ = fs.Parse(args)
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	return cockpitcmd.Run(m.Dir, m.Project, cockpitcmd.Options{
		Provider: *provider, Task: *task, Mux: *mux,
	}, cockpitcmd.DefaultDeps())
}

// cmdContext reports context health. Always exit 0: context debt is
// visible, never blocking (there is no red here by design).
func cmdContext(args []string) error {
	asJSON := false
	for _, a := range args {
		if a == "--json" || a == "-json" {
			asJSON = true
		}
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	if asJSON {
		raw, err := contextcmd.JSONBytes(m.Dir)
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	contextcmd.Render(os.Stdout, contextcmd.Build(m.Dir))
	return nil
}

func cmdProviders(args []string) error {
	asJSON := false
	for _, a := range args {
		if a == "--json" || a == "-json" {
			asJSON = true
		}
	}
	if asJSON {
		raw, err := providers.JSONBytes()
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	providers.RenderText(os.Stdout, providers.Detect())
	return nil
}

// cmdRun launches the user's own AI CLI headless over the project or a task
// worktree. hoom never talks to a model API — it executes the CLI the user
// already has, exactly like typing it in a terminal.
func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	provider := fs.String("provider", "", "provider de IA (claude|opencode|codex|gemini)")
	task := fs.String("task", "", "slug de la tarea: corre en su worktree aislado")
	resume := fs.String("resume", "", "id de sesion del provider a reanudar (lo imprime un run anterior)")
	model := fs.String("model", "", "modelo, en el vocabulario del provider (ej: sonnet)")
	sysPrompt := fs.String("system-prompt", "", "texto que se AGREGA al system prompt del provider; @ruta lee un archivo")
	allow := fs.String("allow-tools", "", "herramientas permitidas, separadas por coma (vocabulario del provider)")
	deny := fs.String("deny-tools", "", "herramientas prohibidas, separadas por coma")
	maxTurns := fs.Int("max-turns", 0, "tope de turnos del agente (0 = sin tope)")
	budget := fs.Float64("budget-usd", 0, "tope de gasto en USD (0 = sin tope)")
	strict := fs.Bool("strict", false, "un campo que el provider no soporta es error, no aviso")
	unattended := fs.Bool("unattended", false, "nadie responde prompts: el provider recibe de entrada las herramientas para leer, escribir y ejecutar")
	timeoutFlag := fs.String("timeout", "", "tiempo limite de cada invocacion, entre 1m y 12h (ej. 45m, 1h30m); vacio = 30m")
	_ = fs.Parse(args)
	timeout, err := timeoutDe(fs, "run", *timeoutFlag, runUso)
	if err != nil {
		return err
	}
	if *provider == "" {
		return fmt.Errorf("falta --provider (mira 'hoom providers')")
	}
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		return fmt.Errorf("falta el prompt: hoom run --provider %s \"<pedido>\"", *provider)
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	sp, err := runcmd.ResolveSystemPrompt(*sysPrompt)
	if err != nil {
		return err
	}
	mgr := runcmd.NewManager(m.Dir)
	info, err := mgr.Start(runcmd.StartOptions{
		Provider: *provider, Prompt: prompt, Task: *task, ResumeID: *resume,
		Model: *model, SystemPrompt: sp,
		AllowTools: splitList(*allow), DenyTools: splitList(*deny),
		MaxTurns: *maxTurns, BudgetUSD: *budget, Strict: *strict, Unattended: *unattended,
		Timeout: timeout,
	})
	if err != nil {
		return err
	}
	fmt.Printf("hoom run: %s (%s) - narracion en .hoom/runs/%s.jsonl (local, fuera de la huella)\n", info.ID, *provider, info.ID)
	// stream the narration to the terminal as it happens
	seen := 0
	for {
		st, evs, err := mgr.Events(info.ID, seen)
		if err != nil {
			return err
		}
		for _, ev := range evs {
			agent := ""
			if ev.Agent != "" {
				agent = "[" + ev.Agent + "] "
			}
			fmt.Printf("  %-6s %s%s\n", ev.Kind, agent, ev.Detail)
		}
		seen += len(evs)
		if st.Status != runcmd.StatusRunning {
			// lo que costo el run, medido y no estimado: lo que el provider
			// no reporta se dice, no se rellena con ceros
			fmt.Printf("hoom run: gasto - %s\n", st.Usage.Summary())
			if st.ProviderSessionID != "" {
				// la sesion del provider es el handle para retomar EXACTAMENTE este hilo
				fmt.Printf("hoom run: sesion del provider %s\n  reanudar: hoom run --provider %s --resume %s \"<prompt>\"\n",
					st.ProviderSessionID, *provider, st.ProviderSessionID)
			}
			if st.Status != runcmd.StatusDone {
				fmt.Printf("hoom run: %s (exit %d)\n", st.Status, st.ExitCode)
			}
			if st.ExitCode > 0 {
				os.Exit(st.ExitCode) // CA-22: el exit del provider se propaga
			}
			if st.Status != runcmd.StatusDone {
				os.Exit(1)
			}
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// splitList parses a comma-separated flag value; empty entries are dropped.
func splitList(raw string) []string {
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// cmdAgent runs the envelope: one role, one headless session, and a close
// that is evidence and not narration. `hoom run` stays the primitive WITHOUT
// policy; `hoom agent` is the primitive WITH it, so loosening the policy
// means dropping down to `hoom run`, in plain sight.
func cmdAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	role := fs.String("role", "", "rol a encarnar (writer|test-writer|scout|...; el test-writer corre en un arbol ciego)")
	provider := fs.String("provider", "", "provider de IA; vacio = el primero instalado que soporte system prompt")
	task := fs.String("task", "", "slug de la tarea: corre en su worktree aislado")
	specPath := fs.String("spec", "", "ruta del spec: exige aprobacion vigente y traza los CA en verify")
	model := fs.String("model", "", "modelo, en el vocabulario del provider (ej: sonnet)")
	resume := fs.String("resume", "", "id de sesion del provider a reanudar")
	maxTurns := fs.Int("max-turns", 0, "tope de turnos del agente (0 = sin tope)")
	budget := fs.Float64("budget-usd", 0, "tope de gasto en USD (0 = sin tope); sin el: agents.<rol>.budget_usd de hoom.yaml")
	effort := fs.String("effort", "", "esfuerzo, en el vocabulario del provider; vacio = agents.<rol>.effort de hoom.yaml o el del provider")
	timeoutFlag := fs.String("timeout", "", "tiempo limite del run, entre 1m y 12h (ej. 45m, 1h30m); vacio = agents.<rol>.timeout de hoom.yaml o 30m")
	asJSON := fs.Bool("json", false, "emitir el resultado del sobre como JSON en stdout")
	_ = fs.Parse(args)
	timeout, err := timeoutDe(fs, "agent", *timeoutFlag, agentUso)
	if err != nil {
		return err
	}
	budgetSet := false
	fs.Visit(func(f *flag.Flag) { budgetSet = budgetSet || f.Name == "budget-usd" })
	if *role == "" {
		return fmt.Errorf("falta --role (mira 'hoom agents' o el listado de roles en .hoom/agents/)")
	}
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		return fmt.Errorf("falta el pedido: hoom agent --role %s \"<pedido>\"", *role)
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	out := io.Writer(os.Stdout)
	if *asJSON {
		out = io.Discard // JSON puro: la narracion no se mezcla con el dato
	}
	res, err := agentcmd.Run(m.Dir, m.BaseBranch, agentcmd.Options{
		Role: *role, Provider: *provider, Task: *task, Spec: *specPath,
		Prompt: prompt, Model: *model, ResumeID: *resume,
		MaxTurns: *maxTurns, BudgetUSD: *budget, BudgetSet: budgetSet,
		Effort: *effort, Timeout: timeout,
	}, out)
	if err != nil {
		return err
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(raw))
	}
	if res.ExitCode != 0 {
		os.Exit(res.ExitCode)
	}
	return nil
}

// agentUso and runUso are the usage lines of agent and run, for their
// argument errors.
const (
	agentUso = "uso: hoom agent --role <rol> [--task <slug>] [--spec <ruta>] [--provider p] [--model m] [--effort e] [--budget-usd x] [--timeout d] [--max-turns n] [--resume id] [--json] \"<pedido>\""
	runUso   = "uso: hoom run --provider <p> [--task <slug>] [--model m] [--timeout d] [--strict] ... \"<prompt>\""
)

// timeoutDe is the --timeout of a verb: 0 when it was not written, and a
// usage error (exit 2, nothing done) when it is not a duration between 1m
// and 12h — --timeout 0 included.
func timeoutDe(fs *flag.FlagSet, verb, v, uso string) (time.Duration, error) {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == "timeout" })
	if !set {
		return 0, nil
	}
	d, err := manifest.ParseTimeout("--timeout", v)
	if err != nil {
		return 0, cliargs.NewUsageError(verb, err.Error(), uso)
	}
	return d, nil
}

// reviewUso is the review verb's usage line, for its argument errors.
const reviewUso = "uso: hoom review [--task <slug>] [--spec <ruta>] [--desde <commit> | --delta] [--base <ref>] [--provider p] [--lens l] [--model m] [--effort e] [--same-provider] [--json]"

// cmdReview runs the cross review: the reviewer role on a provider that is
// NOT the one that wrote. It judges the review, never the code — no verdict,
// no gate, and findings that do not move the exit code, because a finding is
// qualified narration with a lifecycle and the Refutador may still knock it
// down.
func cmdReview(args []string) error {
	fs := flag.NewFlagSet("review", flag.ExitOnError)
	provider := fs.String("provider", "", "provider de la review; vacio = el primero instalado que no sea el del writer")
	lens := fs.String("lens", "", "risk|reliability|resilience|readability; vacio = la regla del contrato 06")
	task := fs.String("task", "", "slug de la tarea: revisa su worktree aislado")
	specPath := fs.String("spec", "", "ruta del spec que enmarca el cambio (viaja en el pedido)")
	model := fs.String("model", "", "modelo, en el vocabulario del provider; vacio = review.model de hoom.yaml")
	effort := fs.String("effort", "", "esfuerzo, en el vocabulario del provider; vacio = review.effort de hoom.yaml")
	same := fs.Bool("same-provider", false, "permite revisar con el MISMO provider que escribio")
	desde := fs.String("desde", "", "revisa de este commit a HEAD (ancestro de HEAD); vacio = el merge-base con la base")
	delta := fs.Bool("delta", false, "revisa solo lo que cambio desde la ultima review completa o delta de la tarea")
	baseFlag := fs.String("base", "", "base de la review; vacio = base_branch del hoom.yaml del proyecto (nunca el de la rama)")
	maxTurns := fs.Int("max-turns", 0, "tope de turnos del agente (0 = sin tope)")
	budget := fs.Float64("budget-usd", 0, "tope de gasto en USD (0 = sin tope)")
	asJSON := fs.Bool("json", false, "emitir el resultado de la review como JSON en stdout")
	_ = fs.Parse(args)
	// --desde dicho a mano cuenta aunque venga vacio: "--desde= --delta"
	// sigue siendo pedir las dos cosas
	desdeSet := false
	fs.Visit(func(f *flag.Flag) { desdeSet = desdeSet || f.Name == "desde" })
	if *delta && desdeSet {
		return cliargs.NewUsageError("review", "--desde y --delta no van juntos", reviewUso)
	}
	if strings.TrimSpace(*task) == "" {
		// sin tarea la review es de este arbol: su hoom.yaml no se lee antes
		// de saber que esta commiteado (una edicion suelta no sale en un error,
		// y un FIFO o /dev/zero en su lugar no cuelgan nada)
		raiz, err := manifest.Find(".")
		if err != nil {
			return err
		}
		if ruta, err := gitx.CambioSinCommitear(raiz); err != nil {
			return err
		} else if ruta != "" {
			return gitx.ArbolSucio{Ruta: ruta}
		}
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	out := io.Writer(os.Stdout)
	if *asJSON {
		out = io.Discard // JSON puro: la narracion no se mezcla con el dato
	}
	// --same-provider=false dicho a mano tambien es una decision: vence a
	// review.same_provider de hoom.yaml
	sameSet := false
	fs.Visit(func(f *flag.Flag) { sameSet = sameSet || f.Name == "same-provider" })
	res, err := reviewcmd.Run(m.Dir, m.BaseBranch, reviewcmd.Options{
		Provider: *provider, Lens: *lens, Task: *task, Spec: *specPath,
		Model: *model, Effort: *effort, SameProvider: *same, SameProviderSet: sameSet,
		MaxTurns: *maxTurns, BudgetUSD: *budget, Desde: *desde, DesdeSet: desdeSet, Delta: *delta, Base: *baseFlag,
	}, out)
	if err != nil {
		return err
	}
	if *asJSON {
		raw, _ := json.MarshalIndent(res, "", "  ")
		fmt.Println(string(raw))
	}
	if res.ExitCode != 0 {
		os.Exit(res.ExitCode)
	}
	return nil
}

// cmdFinding manages review findings as append-only artifacts: immutable
// record + single terminal resolution with mandatory evidence.
func cmdFinding(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("uso: hoom finding add|resolve|raise|list (mira 'hoom help')")
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add":
		fs := flag.NewFlagSet("finding add", flag.ExitOnError)
		sev := fs.String("sev", "", "severidad: low|medium|high")
		lens := fs.String("lens", "", "lente: readability|reliability|resilience|risk|otra")
		file := fs.String("file", "", "archivo senalado")
		author := fs.String("author", "", "rol o autor (default: git config)")
		task := fs.String("task", "", "slug de la tarea a la que pertenece (default: $"+runcmd.EnvTask+", que pone el run)")
		_ = fs.Parse(rest)
		desc := strings.TrimSpace(strings.Join(fs.Args(), " "))
		f, err := finding.Register(m.Dir, m.BaseBranch, finding.Draft{Severity: *sev, Lens: *lens, File: *file,
			Description: desc, Author: *author, Task: runcmd.CurrentTask(*task)})
		if err != nil {
			return err
		}
		fmt.Printf("hoom finding: registrado %s (%s/%s)\n  descripcion: %s\n  huella: %s\n  el registro es INMUTABLE; se cierra con 'hoom finding resolve %s --as corregido|refutado --evidence \"...\"'\n",
			f.ID, f.Severity, f.Lens, f.Description, f.Fingerprint, f.ID)
		if f.Task != "" {
			fmt.Printf("  tarea: %s\n", f.Task)
		}
		return nil
	case "resolve":
		// el id va primero y flag.Parse corta en el primer posicional:
		// separarlo a mano antes de parsear los flags
		if len(rest) < 1 || strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("uso: hoom finding resolve <id> --as corregido|refutado --evidence \"...\"")
		}
		id := rest[0]
		fs := flag.NewFlagSet("finding resolve", flag.ExitOnError)
		as := fs.String("as", "", "corregido|refutado")
		evidence := fs.String("evidence", "", "evidencia del cierre (obligatoria)")
		author := fs.String("author", "", "rol o autor (default: git config; dentro de un run lo pone hoom)")
		_ = fs.Parse(rest[1:])
		// dentro de la corrida de un rol, la corrida lo dijo en el entorno
		corrida := finding.Corrida{Role: os.Getenv(runcmd.EnvRole), Run: os.Getenv(runcmd.EnvRun),
			Provider: os.Getenv(runcmd.EnvProvider)}
		r, err := finding.ResolveEnCorrida(m.Dir, id, *as, *evidence, *author, corrida)
		var noCierra finding.NoCierra
		if errors.As(err, &noCierra) {
			// dentro de un run: el rol no cierra ese hallazgo, o no asi, o
			// no con ese nombre; nada se escribio
			fmt.Fprintln(os.Stderr, "hoom finding: "+noCierra.Error())
			os.Exit(1)
		}
		if err != nil {
			return err
		}
		fmt.Printf("hoom finding: %s -> %s\n  evidencia: %s\n", r.FindingID, strings.ToUpper(r.As), r.Evidence)
		return nil
	case "raise":
		// sube un hallazgo a mano (ciclo-de-review-acotado); el id va primero
		if len(rest) < 1 || strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("uso: hoom finding raise <id> --reason \"...\"")
		}
		id := rest[0]
		fs := flag.NewFlagSet("finding raise", flag.ExitOnError)
		reason := fs.String("reason", "", "por que bloquea (obligatoria)")
		_ = fs.Parse(rest[1:])
		corrida := finding.Corrida{Role: os.Getenv(runcmd.EnvRole), Run: os.Getenv(runcmd.EnvRun),
			Provider: os.Getenv(runcmd.EnvProvider)}
		_, nueva, err := finding.RaiseEnCorrida(m.Dir, id, *reason, corrida)
		var noSube finding.NoSube
		if errors.As(err, &noSube) {
			// dentro de un run: ningun rol sube hallazgos; nada se escribio
			fmt.Fprintln(os.Stderr, "hoom finding: "+noSube.Error())
			os.Exit(1)
		}
		if err != nil {
			return err
		}
		if nueva {
			fmt.Printf("hallazgo %s subido: ahora bloquea\n", id)
		} else {
			fmt.Printf("hallazgo %s ya estaba subido\n", id)
		}
		return nil
	case "list":
		openOnly, asJSON := false, false
		for _, a := range rest {
			switch a {
			case "--open", "-open":
				openOnly = true
			case "--json", "-json":
				asJSON = true
			}
		}
		if asJSON {
			raw, err := finding.JSONBytesConUmbral(m.Dir, m.BaseBranch, m.FindingsBlockOn(), openOnly)
			if err != nil {
				return err
			}
			fmt.Println(string(raw))
			return nil
		}
		items, warnings, err := finding.ListConUmbral(m.Dir, m.BaseBranch, m.FindingsBlockOn(), openOnly)
		if err != nil {
			return err
		}
		for _, w := range warnings {
			fmt.Fprintln(os.Stderr, "hoom:", w)
		}
		if len(items) == 0 {
			fmt.Println("hoom: sin hallazgos registrados (el reviewer los crea con 'hoom finding add')")
			return nil
		}
		fmt.Println("hoom: hallazgos")
		for _, it := range items {
			changed := ""
			if it.CodeChanged {
				changed = "  [el codigo cambio desde el hallazgo]"
			}
			// an open finding says on its own line whether it blocks and why,
			// or that it is pendiente (CA-628)
			juicio := ""
			if it.Status == finding.StatusOpen {
				juicio = "  - pendiente"
				if it.Bloquea {
					juicio = "  - bloquea: " + it.Motivo
				}
			}
			fmt.Printf("  %-22s %-9s %-7s %s%s%s\n", it.ID, strings.ToUpper(it.Status), it.Severity, it.Description, changed, juicio)
			if it.Resolution != nil {
				fmt.Printf("      evidencia: %s\n", it.Resolution.Evidence)
			}
		}
		return nil
	default:
		return fmt.Errorf("subcomando desconocido %q (add|resolve|raise|list)", sub)
	}
}

// cmdItem answers a badly written request BEFORE reading the project, like
// verify: the argument error wins over a missing hoom.yaml.
func cmdItem(args []string) error {
	req, err := itemcmd.Parse(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(itemcmd.UsageText)
		return nil
	}
	if err != nil {
		return err
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	return itemcmd.Execute(m.Dir, m.BaseBranch, m.FindingsBlockOn(), req, os.Stdout, os.Stderr)
}

// cmdBoard renders the board: read-only, exit 0 whenever the request was
// understood. The board informs; verify and check are the ones that block.
func cmdBoard(args []string) error {
	if len(args) > 0 && args[0] == "doctor" {
		return cmdBoardDoctor(args[1:])
	}
	opt, err := boardcmd.ParseArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(boardcmd.UsageText)
		return nil
	}
	if err != nil {
		return err
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	b, err := boardcmd.Build(m.Dir, m.BaseBranch, m.FindingsBlockOn(), time.Now().UTC())
	if err != nil {
		return err
	}
	if opt.JSON {
		raw, err := boardcmd.JSONBytes(b)
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	boardcmd.Render(os.Stdout, b)
	return nil
}

// cmdCosto is `hoom costo`: what each task cost until it was accepted. It
// only reads; a slug with nothing to show is exit 1 with the spec's line.
func cmdCosto(args []string) error {
	opt, err := costcmd.ParseArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(costcmd.UsageText)
		return nil
	}
	if err != nil {
		return err
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	rep, err := costcmd.Build(m.Dir, opt.Slug)
	var sinNada *costcmd.SinNada
	if errors.As(err, &sinNada) {
		// the spec's line as is, without the "hoom:" every other error gets
		fmt.Fprintln(os.Stderr, sinNada.Error())
		os.Exit(1)
	}
	if err != nil {
		return err
	}
	if opt.JSON {
		raw, err := costcmd.JSONBytes(rep)
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	costcmd.Render(os.Stdout, rep, opt.Slug != "")
	return nil
}

// cmdGc is hoom gc (lo-cerrado-no-cuesta): it lists, and with --borrar
// deletes, the narration of the runs that ended long ago; what hoom did not
// write in .hoom/cache is only listed. Exit 1 when a file could not go.
func cmdGc(args []string) error {
	opt, err := gccmd.ParseArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(gccmd.UsageText)
		return nil
	}
	if err != nil {
		return err
	}
	exit, err := gccmd.Run(opt, time.Now(), os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	if exit != 0 {
		os.Exit(exit)
	}
	return nil
}

// cmdArchivar is `hoom archivar` (lo-cerrado-se-archiva): it owns its exit
// code, 1 when it refuses or a sealing fails.
func cmdArchivar(args []string) error {
	opt, err := archivarcmd.ParseArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(archivarcmd.UsageText)
		return nil
	}
	if err != nil {
		return err
	}
	exit, err := archivarcmd.Run(".", opt, time.Now(), os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	if exit != 0 {
		os.Exit(exit)
	}
	return nil
}

// cmdBoardDoctor lists where the evidence of the cards does not add up,
// with the exact action. It informs: exit 0 whenever the request was
// understood, like the board.
func cmdBoardDoctor(args []string) error {
	opt, err := boardcmd.ParseDoctorArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(boardcmd.DoctorUsageText)
		return nil
	}
	if err != nil {
		return err
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	r, err := boardcmd.Doctor(m.Dir, m.BaseBranch, m.FindingsBlockOn(), time.Now().UTC())
	if err != nil {
		return err
	}
	if opt.JSON {
		raw, err := boardcmd.DoctorJSONBytes(r)
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	boardcmd.RenderDoctor(os.Stdout, r)
	return nil
}

// cmdRoles prints the enforcement matrix of this project: the write policy
// comes from its hoom.yaml.
func cmdRoles(args []string) error {
	opt, err := rolescmd.ParseArgs(args)
	if errors.Is(err, cliargs.ErrHelp) {
		fmt.Println(rolescmd.UsageText)
		return nil
	}
	if err != nil {
		return err
	}
	roles, provs, err := rolescmd.Select(opt)
	if err != nil {
		return err
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	rows := rolescmd.Matrix(m, roles, provs)
	if opt.JSON {
		raw, err := json.MarshalIndent(rows, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	rolescmd.Render(os.Stdout, rows)
	return nil
}

// cmdSpec records and queries human approvals bound to the spec's content
// hash: approve A, edit to B, and the approval is invalid by construction.
func cmdSpec(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("uso: hoom spec approve <ruta> | hoom spec status <ruta>")
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	sub, path := args[0], args[1]
	switch sub {
	case "approve":
		// autonomia-entre-firmas: approving launches nothing; when the card
		// of this spec has a pilot, the line pilotocmd.AvisoDeFirma gives
		// goes after the approval's own lines. proporcion-por-riesgo: it is
		// measured against its card's tope, and refused with the lines of
		// spec_lint (exit 1, no record)
		rec, already, err := approval.Aprobar(m, m.Dir, rutaDelSpec(path))
		var neg *approval.Negativa
		if errors.As(err, &neg) {
			// the lines of spec_lint, each on its own line (CA-795)
			fmt.Fprintf(os.Stderr, "hoom spec: no se aprueba %q:\n", path)
			for _, l := range strings.Split(neg.Error(), "\n") {
				fmt.Fprintln(os.Stderr, "  "+l)
			}
			os.Exit(1)
		}
		if err != nil {
			return err
		}
		aviso := ""
		if abs, err := filepath.Abs(path); err == nil {
			aviso = pilotocmd.AvisoDeFirma(m.Dir, abs)
		}
		if already {
			fmt.Printf("hoom spec: %s ya estaba aprobado con este contenido exacto (sha256 %s, por %s) - sin cambios\n",
				rec.Spec, rec.SHA256[:8], rec.ApprovedBy)
		} else {
			fmt.Printf("hoom spec: APROBADO %s\n  sha256:   %s\n  aprobado: %s (%s)\n  registro: .hoom/approvals/ (append-only, viaja en Git)\n",
				rec.Spec, rec.SHA256, rec.ApprovedBy, rec.ApprovedAt.Format("2006-01-02 15:04 UTC"))
			fmt.Println("  editar el spec ahora INVALIDA esta aprobacion (hash de contenido)")
		}
		if aviso != "" {
			fmt.Println(aviso)
		}
		return nil
	case "status":
		state, rec, err := approval.Status(m.Dir, rutaDelSpec(path))
		if err != nil {
			return err
		}
		fmt.Println("hoom spec:", approval.Describe(state, rec))
		// proporcion-por-riesgo: the line of the measures, after today's;
		// the exit codes do not change (CA-12)
		fmt.Println(lineaDeMedidas(m, path))
		if state != approval.StatusApproved {
			os.Exit(1)
		}
		return nil
	default:
		return fmt.Errorf("subcomando desconocido %q (approve|status)", sub)
	}
}

// rutaDelSpec is the path the person gave, from where hoom runs, as approval
// reads it: absolute, since approval reads a relative path from root. The
// approval, its status and the measures name the same file and the same
// record from any subdirectory (finding c9ffe4).
func rutaDelSpec(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// lineaDeMedidas is the line of the measures of `hoom spec status`
// (spec.LineaDeStatus with approval.CalibreDe).
func lineaDeMedidas(m *manifest.Manifest, path string) string {
	ruta := rutaDelSpec(path)
	c := approval.CalibreDe(m, m.Dir, ruta)
	var med spec.Medida
	if c.Ilegible == "" {
		var err error
		if med, err = spec.Medir(ruta); err != nil {
			return "hoom spec: no se puede medir el tope: " + err.Error()
		}
	}
	return spec.LineaDeStatus(med, c)
}

func cmdTask(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("uso: hoom task start <slug> | hoom task list | hoom task done <slug> [--force] | hoom task discard <slug> [--yes] [--json]")
	}
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "start":
		if len(rest) < 1 {
			return fmt.Errorf("uso: hoom task start <slug>")
		}
		return taskcmd.Start(m.Dir, rest[0], m.BaseBranch)
	case "list":
		for _, a := range rest {
			if a == "--json" || a == "-json" {
				raw, err := taskcmd.JSONBytes(m.Dir, m.BaseBranch)
				if err != nil {
					return err
				}
				fmt.Println(string(raw))
				return nil
			}
		}
		return taskcmd.List(m.Dir, m.BaseBranch)
	case "done":
		if len(rest) < 1 {
			return fmt.Errorf("uso: hoom task done <slug> [--force]")
		}
		force := false
		for _, a := range rest[1:] {
			if a == "--force" {
				force = true
			}
		}
		return taskcmd.Done(m.Dir, rest[0], m.BaseBranch, force)
	case "discard":
		if len(rest) < 1 || strings.HasPrefix(rest[0], "-") {
			return fmt.Errorf("uso: hoom task discard <slug> [--yes] [--json]")
		}
		yes, asJSON := false, false
		for _, a := range rest[1:] {
			switch a {
			case "--yes", "-yes":
				yes = true
			case "--json", "-json":
				asJSON = true
			default:
				return fmt.Errorf("flag desconocido %q (uso: hoom task discard <slug> [--yes] [--json])", a)
			}
		}
		return taskcmd.RunDiscard(m.Dir, rest[0], yes, asJSON, os.Stdout)
	default:
		return fmt.Errorf("subcomando desconocido %q (start|list|done|discard)", sub)
	}
}

const prePushHook = `#!/bin/sh
# hoomAI pre-push gate - sin veredicto verde con huella coincidente, no hay push.
# Escape consciente y visible: HOOM_SKIP=1 git push
[ -n "$HOOM_SKIP" ] && { echo "hoom: gate saltado por HOOM_SKIP=1" >&2; exit 0; }
exec hoom check
`

// cmdHook installs the Git pre-push hook that enforces `hoom check` before
// any integration: RDD's gate, evidence-bound, no cryptography.
func cmdHook(args []string) error {
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	hooksDir := filepath.Join(m.Dir, ".git", "hooks")
	if _, err := os.Stat(filepath.Join(m.Dir, ".git")); err != nil {
		return fmt.Errorf("no es un repositorio git: %s", m.Dir)
	}
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return err
	}
	target := filepath.Join(hooksDir, "pre-push")
	if raw, err := os.ReadFile(target); err == nil && !strings.Contains(string(raw), "hoomAI pre-push gate") {
		return fmt.Errorf("ya existe un pre-push ajeno en %s; integralo a mano agregando 'hoom check'", target)
	}
	if err := os.WriteFile(target, []byte(prePushHook), 0o755); err != nil {
		return err
	}
	fmt.Printf("hoom: pre-push instalado en %s\n", target)
	fmt.Println("hoom: cada 'git push' exigira veredicto verde con huella coincidente (HOOM_SKIP=1 para saltarlo, queda a la vista)")
	return nil
}

func cmdReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	n := fs.Int("n", 10, "cantidad de veredictos recientes")
	asJSON := fs.Bool("json", false, "emitir el historial como JSON en stdout")
	_ = fs.Parse(args)
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	all, err := verdict.LoadAll(m.Dir)
	if err != nil {
		return err
	}
	if *asJSON {
		raw, err := report.JSONBytes(all, *n)
		if err != nil {
			return err
		}
		fmt.Println(string(raw))
		return nil
	}
	report.History(os.Stdout, all, *n)
	return nil
}

// cmdServe starts the HoomAI Studio: the read-only dashboard embedded in
// this same binary. Loopback by default; exposing is a conscious --addr.
func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", servecmd.DefaultAddr, "direccion de escucha (host:puerto)")
	_ = fs.Parse(args)
	return servecmd.Run(".", *addr)
}

func cmdAgents(args []string) error {
	fs := flag.NewFlagSet("agents", flag.ExitOnError)
	target := fs.String("target", "", "genera subagentes nativos: claude,opencode,codex,gemini o all")
	_ = fs.Parse(args)
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	if err := agents.Install(m.Dir); err != nil {
		return err
	}
	if *target == "" {
		return nil
	}
	var list []string
	if *target == "all" {
		list = agents.ValidTargets
	} else {
		for _, t := range strings.Split(*target, ",") {
			list = append(list, strings.TrimSpace(t))
		}
	}
	return agents.GenerateTargets(m.Dir, list)
}

func cmdPreguntas(args []string) error {
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	tty := false
	if fi, err := os.Stdin.Stat(); err == nil {
		tty = fi.Mode()&os.ModeCharDevice != 0
	}
	return preguntascmd.RunPreguntas(m, args, os.Stdin, os.Stdout, tty)
}

func cmdPreparar(args []string) error {
	m, err := manifest.Load(".", profiles.Resolve)
	if err != nil {
		return err
	}
	return preguntascmd.RunPreparar(m, args, os.Stdout)
}
