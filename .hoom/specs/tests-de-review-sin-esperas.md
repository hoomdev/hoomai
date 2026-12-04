# Spec: los tests de review sin esperas de más

Estado: BORRADOR — pendiente de aprobación humana.
Tarjeta: `tests-de-review-sin-esperas`. Origen: medición del 2026-12-03 en la Mac, `.hoom/intake/reviewcmd-lento.md`. Criterios CA-852 a CA-858.

## Objetivo

Que `go test ./internal/reviewcmd` tarde lo que cuesta probar, no lo que cuesta esperar, sin tocar una aserción.

Medido en `c785402`: 791,8 s. Ningún test domina: 221 de los 355 tardan entre 1 y 10 s y suman el 77 %. El tiempo es costo fijo de cada pasada de review:

1. **El shim de git.** En macOS `/usr/bin/git` busca el git de Xcode en cada llamada: 12,3 ms contra 4,4 ms. Una pasada lanza unos 25 git, y 177 fixtures fijan `PATH=bin:/usr/bin:...`. Con el git real: 485,9 s (−38,6 %).
2. **El sondeo de `stream`.** Duerme 150 ms entre miradas al run, en 588 pasadas. Sin él: 432,3 s (otro −11 %).
3. **74 esperas de 1,1 s** (81,4 s) y **17 compilaciones de hoom** (~8 s).

## No-goals

- Cambiar, borrar o saltar tests, o paralelizarlos (P3).
- Que hoom lance menos git por pasada, o que `gitx` esquive el shim para los usuarios.
- Bajar el `-timeout 20m` del gate: con la medición del cierre.

## Contratos

**git real en los tests (`gittest`).** En macOS, si `exec.LookPath("git")` da `/usr/bin/git` y `xcrun -f git` nombra otro ejecutable, `AislarGit` crea una carpeta con un solo enlace `git` a ese ejecutable, la pone primera en el `PATH` del proceso, y `borrarConfig` la borra. `gittest.DirDelGit()` devuelve esa carpeta, o `""` si no hizo nada. `raPATH` y el `PATH` de `sobre_review_test.go` ponen `DirDelGit()` entre `bin` y `/usr/bin`.

**`stream` sin sondeo (`runcmd`).** `Manager.Esperar(id string, visto int, tope time.Duration) (Run, []Event, error)` vuelve en cuanto hay eventos después de `visto` o el run ya no corre, o al cumplirse `tope`. `stream` llama a `Esperar(id, seen, esperaStream)`, con `esperaStream` en 150 ms, en lugar de dormir. La narración no cambia.

**hoom compilado una vez.** Los tests que piden el binario real de hoom lo reciben de un solo helper, que lo compila una vez por proceso en una carpeta que `TestMain` borra al final. Si falla, cada test que lo pide falla con ese error.

**Reloj de los registros (si P1 lo elige).** `WriteRecord` toma la hora de `ahora`, una variable del paquete que vale `time.Now`; `rdEsperarSegundo` la adelanta un segundo en vez de dormir.

## Casos límite

- Mac sin Xcode ni Command Line Tools: `xcrun` falla y nada cambia.
- Un test que pone un git falso en `bin`: sigue primero.
- Un run cancelado, vencido o muerto mientras `Esperar` espera: vuelve con el estado final.

## Criterios de aceptación

- CA-852: en macOS con el shim, después de `AislarGit`, `exec.LookPath("git")` es un enlace a lo que nombra `xcrun -f git`, `DirDelGit()` es su carpeta, `git --version` da lo mismo que `/usr/bin/git --version`, y `borrarConfig` borra la carpeta. Fuera de macOS, o con otro git primero en el `PATH`, el `PATH` queda igual y `DirDelGit()` es `""`.
- CA-853: los `PATH` armados a mano de reviewcmd llevan el git real. [verifica: grep -q 'DirDelGit()' internal/reviewcmd/review_aislada_helpers_test.go && grep -q 'DirDelGit()' internal/reviewcmd/sobre_review_test.go]
- CA-854: `Esperar` vuelve sin esperar si hay eventos pendientes o el run terminó. Con un provider que narra a los 300 ms y sale a los 600 ms, y un tope de 10 s, una llamada vuelve con el evento y la siguiente con el estado final, las dos antes de 5 s. Sin cambios, vuelve después del tope.
- CA-855: con `esperaStream` en 10 s, una review de una pasada con un provider que sale enseguida termina antes de 5 s, con la narración de hoy.
- CA-856: hoom se compila una sola vez en los tests de reviewcmd. [verifica: test "$(cat internal/reviewcmd/*_test.go | grep -c 'goBin, "build"')" -eq 1]
- CA-857: si P1 elige el reloj, dos reviews seguidas, separadas por `rdEsperarSegundo`, dejan ids de segundos distintos sin dormir. [verifica: ! grep -q 'time.Sleep(1100' internal/reviewcmd/review_por_diferencia_helpers_test.go]
- CA-858: ningún `*_test.go` cambia una aserción, y el cierre adjunta `go test -json -count=1 ./internal/reviewcmd` antes y después en la Mac, con la máquina tranquila.

## Decisiones

Preguntas para la firma:

- P1. **Las 74 esperas de 1,1 s**, para que dos registros no compartan el segundo del id. Propuesta: el reloj de los registros. Riesgo: un `CreatedAt` adelantado. Alternativa: dejarlas, y se borra CA-857.
- P2. **`agentcmd.stream` tiene el mismo sondeo.** Propuesta: que use `Esperar`, con el mismo tope para su latido. No está medido.
- P3. **Repartir la suite en procesos.** Con 3: 279 s de pared sin estos cambios, 153 s con ellos; con 6, 83 s; sin rojos. Propuesta: otra tarjeta, porque cambia el gate.

## Riesgos y deuda aceptada

- Si `/usr/bin/git` no es el shim de Xcode, nada cambia ni se gana.
