# hoomAI · Plan de velocidad, autonomía, costo y reviewer configurable

- **Fecha:** 2026-12-16
- **Base analizada:** `hoomAI` `v0.18.0` (commit `1433d83`)
- **Origen:** Análisis en producción del proyecto `oceanbuild` (6,5 semanas, 60 tarjetas cerradas) + revisión directa del código del harness.
- **Objetivo:** Hacer a `hoomAI` **3x–4x más rápido, más autónomo y ~50% más barato en tokens**, y destrabar la adopción para programadores con **una sola suscripción de IA**, **sin perder ninguna de sus fortalezas diferenciales** frente a agentes de *vibe-coding* o gestores de chats/workspaces tipo JetBrains Air u Orca.

---

## 1. Diagnóstico medido (por qué hoy se siente lento y caro)

### 1.1 Evidencia real en producción (`oceanbuild`, 31 oct – 16 dic 2026)

| Métrica | Dato medido |
| --- | --- |
| Duración | 6,5 semanas (46 días) |
| Tarjetas cerradas | 60 (Infra/CI: 11, `shared/ui`: 24, Núcleo API: 17, Pantallas oficina: 8) |
| Ritmo promedio | **1,3 tarjetas/día** (vs **5–8 tarjetas/día** en días de foco encadenando tarjetas) |
| Costo registrado en `hoom` | **$794 USD** en 48 tarjetas (solo Claude; las reviews en Codex no reportan costo) |
| Costo promedio tarjeta de negocio/oficina | **$18 USD** (rango **$10–37 USD**; las 2 últimas pantallas de oficina costaron **$34 USD** entre ambas, la mitad en rondas) |
| Restante estimado del MVP | **90–125 tarjetas** (~3–4 meses / $1.800–2.500 USD al ritmo actual; ~4–9 semanas ajustado) |
| Avance visible de negocio | Casi todo fue base y seguridad (6 de 8 pantallas son auth/2FA); negocio aún no empieza |

### 1.2 Raíz del problema (no son los gates)

Los gates deterministas ya tienen buenas optimizaciones (`aplica_en`, `diff_cmd`, reutilización por huella, corte temprano de `mutation`). Lo que frena y encarece hoy el flujo son **6 cuellos de botella estructurales del harness y de cómo empuja el flujo**:

1. **Trabajo en serie con espera humana en cada micro-paso:** `hoom piloto` corre 1 sola tarjeta a la vez y no arranca desde Backlog.
2. **Rigor uniforme ("impuesto de `riesgo: alto`"):** demasiadas tarjetas escalan a 4 lentes + `medium` bloqueante + rondas de 4 sesiones frías por casos de borde de bajo retorno en UI.
3. **Burocracia determinista manual en la última milla:** `verify --cierre`, `integrar`, `git merge --no-ff` y `archivar` siguen pidiendo intervención manual aunque son 0% IA.
4. **Impuesto de sesiones frías y micro-tarjetas:** cada tarjeta abre 5–10 sesiones frías; partir un CRUD en micro-tarjetas multiplica ese costo fijo.
5. **Bloqueo de `same_provider` en la cabina:** quien tiene 1 sola suscripción (solo Claude o solo Codex) queda trancado en Studio, TUI y Piloto al llegar a Review.
6. **Interacción acotada solo al arquitecto (`v0.18.0`):** `.preguntas.yaml` resolvió muy bien las decisiones previas al spec, pero todavía no cubre decisiones técnicas tardías ni otros roles.

---

## 2. Principios no negociables (diferenciación que NO se toca)

Cualquier cambio de este documento debe preservar intacto lo que distingue a `hoomAI`:

1. **Gates deterministas y veredicto inmutable en Git** (`hoom verify` + huella SHA-256 en `hoom check`): la narración del agente nunca cuenta; solo cuenta el veredicto.
2. **Trazabilidad verificable `spec → CA-n → tests`** (`spec_lint` + `spec_trace`).
3. **Anti-circularidad real:** `test-writer` ciego en worktree disperso, tests protegidos que el `writer` no puede debilitar, y `reviewer` siempre en sesión nueva y aislada (nunca reutilizando la sesión ni la memoria del `writer`).
4. **Degradación declarada, nunca silenciosa:** si una tarjeta corre en modo prototipo, con 1 lente o con el mismo CLI en sesión aislada, la evidencia (`.hoom/reviews/`, `.hoom/verdicts/`, tablero) lo dice explícitamente.
5. **Control humano en las 2 decisiones que importan:** aprobar qué se construye (preguntas + firma del spec) y aceptar qué entra a `main` — nunca en pasos mecánicos intermedios.
6. **Sin convertir `hoom` en un clon de Orca / JetBrains Air:** nada de multiplicar chats libres interactivos; la interacción sigue siendo estructurada, acotada y basada en artefactos en disco.

---

## 3. Catálogo completo de mejoras a trabajar

---

### Bloque A · Reviewer configurable al iniciar la tarea + mismo modelo en sesión aislada

**Problema:** Hoy muchos programadores solo pagan una suscripción (ej. solo Claude Code o solo Codex CLI), y quienes tienen varias quieren elegir fácilmente al empezar una tarea qué CLI/modelo hará el review.

**Estado actual en el código (`v0.18.0`):**
- **Lo que YA funciona bien:** `hoom review` ([internal/reviewcmd/reviewcmd.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/reviewcmd/reviewcmd.go#L1442-L1449)) nunca pasa `ResumeID` ni `Continue` y corre con `Isolated: true` por defecto:
  - Claude ([internal/providers/claude.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/providers/claude.go#L139-L146)): sesión nueva + `--strict-mcp-config --setting-sources project --settings '{"autoMemoryEnabled":false}'`.
  - Codex ([internal/providers/codex.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/providers/codex.go#L87-L99)): `codex exec` en thread nuevo + `--ignore-user-config`.
- **Lo que HOY está bloqueado/roto para 1 solo provider:**
  - Aunque `hoom review` en CLI soporta `--same-provider` y `review.same_provider: true` en `hoom.yaml` ([reviewcmd.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/reviewcmd/reviewcmd.go#L1006-L1008), [L1410-L1415](file:///Users/hoommac/Documents/proyects/hoomai/internal/reviewcmd/reviewcmd.go#L1410-L1415)), **`boardcmd` lo ignora**: en [internal/boardcmd/acciones.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/acciones.go#L370-L400), `providerOptions` marca `o.OK = false` siempre que el provider esté en `writers`.
  - [internal/lanzar/lanzar.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/lanzar/lanzar.go#L544-L549) no pasa `SameProvider` a `reviewcmd.Run`.
  - Resultado: Studio, `hoom tablero`, `hoom pedir reviewer` y `hoom piloto` quedan trancados cuando solo hay 1 CLI instalado.

**Cambios propuestos:**

#### A1. Destrabar `same_provider` de punta a punta (Studio, TUI, CLI de tarjeta y Piloto)
- Leer `review.same_provider` del `hoom.yaml` del proyecto (y/o la autorización explícita de la tarjeta, ver A2) en `boardcmd.gatherer` y propagarlo a `providerOptions` ([boardcmd/acciones.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/acciones.go#L370-L400)).
- Cuando `same_provider` está permitido (o elegido explícitamente para la tarjeta), dejar `o.OK = true` con nota/aviso visible (no deshabilitado) y pasar `SameProvider` en [lanzar.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/lanzar/lanzar.go#L544-L549) hacia `reviewcmd.Run`.
- Permitir que `hoom piloto` ([boardcmd/piloto.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L431-L460)) lance la review cuando `same_provider` fue autorizado explícitamente; si nadie lo autorizó, mantener fail-closed.

#### A2. Elegir reviewer al crear o ajustar la tarjeta
- Agregar campos opcionales en `item.Item` ([internal/item/item.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/item/item.go#L67-L136)), `hoom item add`, `hoom item set` y en los diálogos de Studio (`dialogoNuevaTarjeta` y `dialogoAjustar` en [internal/servecmd/ui/acciones.js](file:///Users/hoommac/Documents/proyects/hoomai/internal/servecmd/ui/acciones.js#L409-L491)):
  - `reviewer_provider` (opcional; vacío = **Automático**: otro provider si hay instalado, o lo que diga `hoom.yaml`).
  - `reviewer_model` (opcional; permite ej. escribir con `sonnet` y revisar con `opus` dentro de una sola suscripción de Claude, o nivel `fuerte`/`medio`).
- **Seguridad / anti-circularidad:** tratar estos campos exactamente igual que `riesgo`, `auto` y `presupuesto_usd`:
  - Solo los modifica una persona (rechazar si `$HOOM_ROLE != ""`; el piso del sobre ya prohíbe tocar `.hoom/items/`).
  - `reviewcmd` y `boardcmd` los leen siempre del **checkout principal** (`item.ArbolDelRiesgo`), nunca de la rama del worktree.
- **Compatibilidad multi-máquina / equipo:** al ser opcional (omitido en YAML cuando es Automático), no amarra el repo a un CLI que otro compañero no tenga. Si una tarjeta fija `reviewer_provider: codex` en una máquina sin Codex, mostrar error claro al intentar lanzar.
- **UX en el formulario de Nueva Tarjeta:** si `hoom` detecta solo **1 CLI instalado** con soporte de roles, mostrar directamente un aviso honesto: *"Solo tienes `<cli>` instalado: la revisión correrá en una sesión nueva y aislada (sin historial ni memoria del writer)"*.

#### A3. Garantía verificable de "sesión diferente y aislada" + 3 niveles honestos en la evidencia
- Distinguir explícitamente en `.hoom/reviews/<id>.json` y en la UI ([internal/servecmd/ui/tablero.js](file:///Users/hoommac/Documents/proyects/hoomai/internal/servecmd/ui/tablero.js#L303-L311)) los **3 niveles reales de independencia**:
  1. `cruzada` / `cruzada-declarada`: otro provider + sesión nueva aislada.
  2. `mismo-provider-otro-modelo`: mismo CLI, distinto modelo (ej. `sonnet` → `opus`) + sesión nueva aislada.
  3. `mismo-provider-mismo-modelo`: mismo CLI y mismo modelo + sesión nueva aislada.
- Cuando se ejecute `same_provider`:
  - **Exigir `isolated: true`** (negar o avisar fuerte si `review.isolated: false` en `hoom.yaml`, para que nunca herede memoria personal/MCP).
  - Guardar `writer_session_id` (del meta del último run writer) en el registro de review y verificar que cada `Pass.SessionID` sea distinto de `writer_session_id` (convirtiendo "sesión diferente" en hecho auditable).
- **Auditoría pendiente en Codex:** verificar empíricamente si `codex exec --ignore-user-config` ([codex.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/providers/codex.go#L36-L38), [L95-L99](file:///Users/hoommac/Documents/proyects/hoomai/internal/providers/codex.go#L95-L99)) lee o inyecta recuerdos de `~/.codex/memories_1` entre threads distintos; en Claude ya está desactivado vía `{"autoMemoryEnabled":false}`.

#### A4. Notas de adopción de providers (solo Codex / futuros CLIs)
- **Usuarios "solo Codex" con piloto:** en [boardcmd/piloto.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L436-L460), el piloto exige `o.Budget || autonomia.ventana_max != nil`. Como Codex no acepta `--max-budget-usd`, conviene que `hoom init` / `hoom upgrade --defaults` o el mensaje de error guíe a configurar `autonomia.ventana_max` (ej. `80`) cuando solo está Codex.
- **Mediano plazo (`gemini` y `opencode`):** evaluar cuándo sus CLIs soportan `system_prompt` + `isolation` + `read_only` ([gemini.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/providers/gemini.go#L10), [opencode.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/providers/opencode.go#L9)) para abrir el ecosistema más allá de Claude/Codex.

---

### Bloque B · Piloto de Cola y Paralelismo por Lotes *(mayor impacto en velocidad: 2x–3x)*

**Problema:** El cuello de botella #1 medido en `oceanbuild` no es el código sino **la espera entre pasos y el trabajo en serie** (1,3 tarjetas/día vs 5–8/día en foco).

**Estado actual en el código:**
- `hoom piloto <slug>` ([pilotocmd.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/pilotocmd/pilotocmd.go#L38)) opera solo sobre 1 tarjeta.
- Caso 4 de [boardcmd/piloto.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L316-L318) detiene el piloto si la tarjeta no tiene worktree, y [L156-L158](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L156-L158) excluye al `arquitecto` del piloto.
- Ya existe `depende_de` resuelto de forma determinista por el tablero (`v0.18.0`, [boardcmd/gather.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/gather.go#L117-L148)).

**Cambios propuestos:**

#### B1. Orquestador de cola (`hoom piloto --cola [--concurrencia N]`) + acción en Studio
- Selecciona automáticamente hasta `N` tarjetas elegibles (default `N=2` o `3`, configurable en `autonomia.concurrencia`):
  - `auto: hasta-humano` activo (o bandera explícita del comando de cola).
  - Todas sus `depende_de` ya en `Hecho` (`Dependencias.Lista == true`).
  - Sin run activo ni interrupción sin resolver.
- Respeta presupuesto por tarjeta, tope global opcional y `autonomia.ventana_max` de 5h del provider.
- Cada tarjeta corre aislada en su propio worktree (`hoom/<slug>`).

#### B2. Modo "Lote de Diseño" (Backlog → Tu aprobación / Preguntas)
- Permitir opcionalmente que el piloto (o un subcomando `hoom piloto --disenar` / opción `autonomia.preparar_specs: true`) tome tarjetas en `Backlog` con `pedido` redactado, cree su worktree (`hoom task start`) y lance `arquitecto` en paralelo.
- El piloto se detiene siempre en `Tu aprobación` o en `StatusWaitingAnswers` (si el arquitecto dejó `.preguntas.yaml`).
- **Cambio radical de rutina humana:** en vez de esperar 15 min por cada spec uno por uno, te sientas 20 minutos a responder preguntas y aprobar 4–6 specs en lote; al aprobar, la cola arranca la ejecución en paralelo de todas las tarjetas desbloqueadas.

#### B3. Lock de `verify` más fino para paralelismo real
- Hoy `.hoom/cache/locks/verify.lock` serializa **todos** los `hoom verify` de todos los worktrees.
- Al correr 2–3 worktrees en paralelo:
  - Evaluar **orden *fail-fast* de gates** (correr primero `spec_lint`, `spec_trace`, `lint`/typecheck de pocos segundos antes que suites largas o `mutation`).
  - Evaluar que el lock por proyecto serialice solo gates pesados/compartidos (como `mutation` o builds con DB compartida), dejando correr tests unitarios/estáticos aislados en paralelo con `{threads}` repartido.

---

### Bloque C · Rigor proporcional: Carril Rápido vs Carril Blindado *(mayor impacto en costo: -40% a -60% USD)*

**Problema:** Aplicar `riesgo: alto` (4 lentes + `medium` bloqueando + rondas completas de 4 sesiones) a pantallas CRUD/UI duplicó el costo y multiplicó la latencia.

**Estado actual en el código:**
- [internal/riesgo/riesgo.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/riesgo/riesgo.go#L32-L36): `Marcas` escala por substring amplio (`auth`, `login`, `permiso`, `pago`, `invoice`, `dte`, etc.) sin distinguir capa.
- [internal/boardcmd/piloto.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L580-L648): cualquier hallazgo bloqueante dispara la ronda pesada (`refutador` en `alto` → `test-writer` ciego de ronda → `writer` de ronda → `cerrar-hallazgos` → `reviewer --delta`).

**Cambios propuestos:**

#### C1. Afinar `rutas.de_riesgo` y evitar falsos positivos en vistas UI
- Permitir en `hoom.yaml` exclusiones claras o patrones por capa dentro de `rutas:` (ej. que una vista de presentación en `resources/js/` o `shared/ui/` que solo muestra datos de una factura o consulta un permiso no escale automáticamente a `riesgo: alto`, mientras que backend de auth/permisos/DTE/pagos/sync sí siga escalando siempre).
- Visibilizar claramente en el formulario de tarjeta y en `hoom review` qué archivo disparó la escalada automática para que el equipo calibre `rutas:` en lugar de sufrirlo a ciegas.

#### C2. Ronda ligera en `riesgo: normal` / `bajo`
- Mantener **Carril Blindado (`riesgo: alto`)** intacto para el ~20% crítico (auth/2FA, permisos backend, sync offline de campo, motor de horas extra, costeo/DTE): 4 lentes, `refutador`, `test-writer` ciego de ronda y política estricta.
- Para **Carril Rápido (`riesgo: bajo` / `normal` — ~80% CRUDs, catálogos, pantallas sobre kit UI)**:
  - `hoom verify` completo **siempre** (tests, lint, static, security).
  - **1 lente (`risk`)** en review y **solo `high` bloquea** (los `medium` quedan registrados en `.hoom/findings/` como deuda visible; se suben a mano con `hoom finding raise` solo si valen la pena).
  - **Ronda ligera ante hallazgo bloqueante en `normal`:** cuando hay que corregir un `high` puntual en `normal`, permitir (vía configuración en `autonomia:`, ej. `ronda_ligera_normal: true`) ir directo a `writer` (con mandato de agregar test que cite el hallazgo + fix + `verify` verde) → `cerrar-hallazgos` → `reviewer --delta`, evitando quemar 2 sesiones extra (`refutador` + `test-writer` ciego en worktree disperso) en tarjetas no críticas.

#### C3. Modo exploración / prototipo declarado (`tipo: prototipo` o perfil explícito)
- Para resolver el problema de *"6 semanas y todavía no veo las pantallas del producto"*:
  - Permitir tarjetas de prototipo navegable (ej. pantallas con datos mock o CRUD mínimo sobre `shared/ui`) con contrato liviano: `build + lint + smoke`, sin 4 lentes ni `mutation`.
  - Queda marcado explícitamente en la evidencia como **prototipo** (no simula tener certificación de producción); una vez validado visualmente el mapa completo con el usuario/cliente, las tarjetas de negocio endurecen cada módulo a `normal` / `alto`.

---

### Bloque D · Última milla cero-fricción *(0 tokens de IA, elimina ~300 pasos manuales en 100 tarjetas)*

**Problema:** Incluso con piloto, hoy hay pasos 100% deterministas que obligan al humano a entrar a terminal en cada tarjeta.

**Cambios propuestos:**

#### D1. `PasoVerifyCierre` automático dentro de `hoom piloto`
- Hoy, cuando `aplica_en` dejó algún gate en `no_aplica` durante el trabajo, la tarjeta queda en `ColReview` con `ReadyKind = sin-cierre` y `piloto.go` se detiene en el caso 11 ([piloto.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L366-L370)).
- Agregar un paso determinista en `boardcmd.Piloto` y `pilotocmd`: si lo único que falta para pasar a `Tu aceptación` es `sin-cierre`, el piloto corre `hoom verify --cierre` dentro del worktree y commitea el veredicto automáticamente (0 tokens). Si sale verde, entrega la tarjeta lista en `Tu aceptación`; si sale rojo, detiene o aplica reintento según política.

#### D2. Aceptación atómica en 1 acción (Studio + CLI)
- Hoy `hoom integrar` / Studio `Integrar` ([acciones.js](file:///Users/hoommac/Documents/proyects/hoomai/internal/servecmd/ui/acciones.js#L333-L340)) cierra la tarjeta pero deja aparte `git merge --no-ff hoom/<slug>` y `hoom archivar --si` (o crear PR).
- Agregar una opción explícita y segura (ej. `hoom integrar --merge` / checkbox en el modal de *Integrar* en Studio) que, tras validar `check` verde y árbol limpio en `main`:
  1. Cierra la tarjeta (`task done`),
  2. Hace `git merge --no-ff hoom/<slug>` en el checkout principal (abortando limpio ante conflicto),
  3. Sella/archiva los registros de la tarjeta (`hoom archivar <slug> --si`),
  4. Opcionalmente elimina el worktree ya integrado.
- Variante para equipos con GitHub: `hoom integrar --pr` que hace `push` + abre PR con el resumen de evidencia y veredicto adjunto.

---

### Bloque E · Reducir el impuesto de sesiones frías y micro-tarjetas

**Problema:** Cada tarjeta hoy abre 5–10 sesiones frías donde el modelo re-lee el repo entero; además, partir módulos cohesivos en 10–15 micro-tarjetas multiplica ese costo fijo.

**Cambios propuestos:**

#### E1. Sesión caliente (`--resume`) para reintentos y rondas del mismo `writer`
- En `v0.18.0` ya se implementó `SesionPreguntasCaliente` con ventana `CacheCaliente = 4 min` ([lanzar.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/lanzar/lanzar.go#L740-L766)).
- Reutilizar ese mismo mecanismo para `ReglaReintento` ([piloto.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/boardcmd/piloto.go#L550-L576)) y `writerDeRonda` cuando el último run del `writer` terminó hace menos de `CacheCaliente` (mismo provider y sin corte por violación de scope/protegidos):
  - Ahorra ~50–70% de tokens de entrada y tiempo de re-exploración en la corrección.
  - **Cero pérdida de anti-circularidad:** solo se reusa sesión dentro del mismo `writer`; `test-writer` ciego y `reviewer` siguen 100% en sesiones frescas y aisladas.

#### E2. "Mapa de archivos y contratos" en el spec del `arquitecto`
- Añadir al contrato [01-arquitecto.md](file:///Users/hoommac/Documents/proyects/hoomai/.hoom/agents/01-arquitecto.md) una mini-sección compacta (5–10 líneas): rutas exactas a crear/modificar y archivos clave de referencia (modelos, rutas, componentes `shared/ui` existentes).
- Evita que `test-writer` y `writer` quemen 10–15 turnos haciendo `grep`/`glob` repetidos en cada arranque frío.

#### E3. Soportar cortes verticales cohesivos (menos micro-tarjetas)
- Calibrar en `hoom.yaml` la posibilidad de ajustar `review.umbral_producto` (hoy constante fija `400` en [reviewcmd.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/reviewcmd/reviewcmd.go#L75)) y `spec.topes.normal` para que un **corte vertical de CRUD** (modelo + migración + API + pantalla sobre `shared/ui` ya existente, ~600–800 líneas repetitivas y 10–12 CA) pueda vivir en **1–2 tarjetas** en vez de trocearse en 6–8 micro-tarjetas solo para esquivar topes.
- Impacto en `oceanbuild`: bajar de 90–125 micro-tarjetas a ~40–55 tarjetas verticales bien acotadas reduce a más de la mitad el costo fijo de orquestación y entrega pantallas funcionales mucho antes.

---

### Bloque F · Seguimiento a la interacción estructurada (`v0.18.0`)

**Estado actual (`v0.18.0`):** `.preguntas.yaml` funciona muy bien para decisiones previas al spec del `arquitecto` ([preguntas.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/preguntas/preguntas.go), [agentcmd.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/agentcmd/agentcmd.go#L600-L609)), pero deja 3 huecos menores a revisar:

1. **Bug/limitación menor en Studio (`responderPreguntas`):** [internal/servecmd/acciones.go](file:///Users/hoommac/Documents/proyects/hoomai/internal/servecmd/acciones.go#L601-L608) siempre relanza `ActPedirArquitecto` al responder, incluso si el rol que dejó preguntas fue `analista` o `designer`. Debería leer el rol del último sobre en `StatusWaitingAnswers`.
2. **¿Preguntas de bloqueo para `writer`?** Evaluar si conviene permitir que el `writer` (cuando descubre una contradicción real del spec o una decisión de negocio no prevista) pueda pausar limpio con `.preguntas.yaml` en vez de adivinar o entregar un rojo costoso (acotado a 1 pausa, sin abrir chat libre).
3. **`MaxRonda` configurable (opcional):** mantener `1` por defecto para no quemar tokens, pero evaluar permitir `2` si el humano explícitamente marca "necesito otra aclaración" al responder.

---

## 4. Orden sugerido de ejecución (mayor retorno primero)

| Prioridad | Ítem | Impacto esperado | Esfuerzo relativo |
| --- | --- | --- | --- |
| **P0 (ya)** | **A1 + A2 + A3:** Reviewer en tarjeta + destrabar `same_provider` en Studio/TUI/Piloto + verificación de sesión aislada | Desbloquea usuarios con 1 solo modelo y te deja elegir reviewer al crear cada tarea | Medio |
| **P0 (ya)** | **D1:** `PasoVerifyCierre` automático en `piloto` + **E1:** sesión caliente (`--resume`) para reintentos/fixes del `writer` | Ahorro inmediato de fricción y ~30–50% menos tokens en rondas | Bajo |
| **P1** | **B1 + B2:** Piloto de cola en paralelo (`--cola`) + lote de diseño (`arquitecto` desde Backlog) | Salta de 1,3 a 3–5 tarjetas/día; cambia tu rol a revisión por lotes | Medio-Alto |
| **P1** | **C1 + C2 + E3:** Calibrar `rutas.de_riesgo`, ronda ligera en `normal` y `review.umbral_producto` configurable | Reduce -40% a -60% el costo USD en módulos CRUD/UI y baja total de tarjetas | Medio |
| **P2** | **D2:** Integración atómica (`integrar` + `merge` + `archivar` en 1 clic) + **E2:** mapa de archivos en `01-arquitecto.md` | Elimina trabajo manual repetitivo y turnos de exploración | Bajo-Medio |
| **P2** | **B3 + C3 + F:** Lock de `verify` más fino, modo `prototipo` declarado, y ajustes de `preguntas` (`v0.18.0`) | Más paralelismo, pantallas tempranas y menos bloqueos tardíos | Medio |

---

## 5. Decisiones abiertas para cerrar mañana antes de escribir specs

1. **Reviewer en tarjeta (`A2`):** ¿Guardamos `reviewer: { provider, model }` dentro de `.hoom/items/<slug>.yaml` (leído del checkout principal, default omitido = Automático), o prefieres también una preferencia local de máquina en `.hoom/local.yaml` para que un dev con 1 solo CLI no tenga que configurarlo por proyecto?
2. **Ronda ligera en `normal` (`C2`):** En riesgo `normal`, cuando el reviewer deja un `high`, ¿aceptas que el piloto salte `refutador` y `test-writer` ciego de ronda y mande directo al `writer` (con test obligatorio + `verify` + `reviewer --delta`), manteniendo el ciclo completo ciego solo para `riesgo: alto`?
3. **Piloto desde Backlog (`B2`):** ¿Quieres que el piloto de cola pueda arrancar `arquitecto` automáticamente sobre tarjetas en `Backlog` con `auto: hasta-humano`, o prefieres un comando separado (`hoom piloto --disenar`) para controlar el gasto de specs?
4. **Integración atómica (`D2`):** ¿Tu flujo principal en proyectos como `oceanbuild` es `merge` local (`git merge --no-ff`) o PR en GitHub (`gh pr create`)? (Podemos soportar ambos flags, pero conviene saber cuál va primero en el botón de Studio).
5. **Paralelismo de `verify` (`B3`):** En `oceanbuild` (Laravel/DDEV) y en `hoomai` (Go), ¿qué gate es el que realmente no tolera correr en paralelo entre worktrees (`mutation`, DB de tests, ambos)?
