# Por qué `go test ./internal/reviewcmd` tarda tanto en la Mac

Medición del 2026-12-03 (noche), en `c785402` (main después del PR 121). Es el origen de la spec `tests-de-review-sin-esperas` (CA-852 a CA-858).

## Resumen

- `go test -count=1 ./internal/reviewcmd` tardó **791,8 s** (1.032 tests contando subtests, todos verdes, sin `-race`). Ningún test domina: los 30 más lentos son el 35 % y los 221 que tardan entre 1 y 10 s son el 77 %.
- El tiempo se va esperando procesos, no en CPU: por eso `-race` casi no lo cambia (1.025 s con `-race` contra 917 s sin, medidos antes el mismo día con la Mac cargada). Cada pasada de review lanza unos 25 git y después espera un sondeo de 150 ms. La suite corre 588 pasadas en 216 tests.
- **La causa principal es el shim de git de macOS**: `/usr/bin/git` agrega ~8 ms a cada llamada, y la suite hace unas 39.000 (estimado). Con el git real de Xcode tardó **485,9 s (−38,6 %)**.
- **El sondeo de `stream`**: sin él, **432,3 s** (otro −11 %).
- **74 esperas de 1,1 s** (81,4 s dormidos) y **17 `go build` de hoom** (~8 s).
- Con los cuatro cambios, ~343 s proyectados (−57 %): dos medidos y dos estimados.
- **Repartir el paquete en procesos** no toca ningún test y escala casi lineal: con 3 procesos, 279 s sin ningún cambio y 153 s con el git real y sin sondeo; con 6, 83 s. Ninguna corrida tuvo un test rojo.
- Repetidas, las dos variantes dieron 495,7 s y 436,0 s: entre corridas iguales hay un 1-2 % de diferencia, y el sondeo ahorra entre 54 y 60 s en los dos pares. La base no la repetí; el mismo día, con la Mac cargada, había dado 917 s.

## Cómo se midió

- Mac de desarrollo: Apple M2 Max, 12 núcleos, 32 GB, macOS 27.3, Go 1.27.3. Carga de 2,5 a 4 al empezar, sin otro `go test` corriendo.
- Base: `go test -json -count=1 -timeout 40m ./internal/reviewcmd` en el worktree, sin `-race`, como el `diff_cmd` del gate.
- Variantes: la misma orden sobre una copia del repo (`git archive HEAD`) con los cambios que se quieren medir, controlados por variables de entorno. Las corridas enteras fueron de a una, salvo las repartidas, que son varias a la vez a propósito. Durante la base corrí además unos pocos tests sueltos (menos de un minuto de CPU en total), que pueden haberla hecho un poco más lenta.
- Contadores: la copia anota cada llamada a `stream`, cada `rdEsperarSegundo` y cada `go build` de hoom.
- Los datos crudos (JSON de `go test` y un CSV por test) están en la carpeta de notas de la sesión, fuera del repo.

## Medición por test

Los 30 tests de primer nivel más lentos de la base (son el 35 % del tiempo) y la distribución de los 355. "Git real" es la variante con el git de Xcode en lugar del shim (causa 1); "sin sondeo" suma `stream` con 5 ms en lugar de 150 (causa 2).

| # | Test | Subtests | Base (s) | Git real (s) | Git real + sin sondeo (s) |
|---:|---|---:|---:|---:|---:|
| 1 | `TestCA432_LaBaseEsElCommitQueLaRefNombrabaAlEmpezar` | 16 | 30,14 | 16,79 | 16,42 |
| 2 | `TestCA422_DeltaSaltaElIdQueHoomNoGeneraYEncadenaConLaReviewDeVerdad` | 5 | 15,92 | 11,83 | 10,44 |
| 3 | `TestHallazgo8d0272_CA484_UnGraftNoAchicaLaDelta` | 6 | 14,47 | 9,65 | 8,66 |
| 4 | `TestCA484_SinNadaQueDescontarLaDeltaEsLaDeHoy` | 4 | 13,69 | 9,32 | 8,43 |
| 5 | `TestCA413_MilesDeNoRastreadosNoSeLeenEnteros` | 3 | 13,07 | 12,24 | 12,71 |
| 6 | `TestCA426_Ronda2_PoliticaYContratoNoCambianSiHEADVaYVuelve` | 4 | 12,52 | 8,32 | 5,99 |
| 7 | `TestCA423_HastaEsElHEADRevisadoAunqueHEADSeMueva` | 4 | 12,17 | 9,03 | 8,22 |
| 8 | `TestCA486_GitAnteriorA240NoSeparaYEsLaReviewCompleta` | 3 | 11,60 | 8,02 | 7,35 |
| 9 | `TestCA489_ConflictoConCodigoNuevoVaEnLaDeltaContraLaBase` | 2 | 11,20 | 7,97 | 7,28 |
| 10 | `TestCA414_BaseRotaSinLensEsErrorNuncaSinRevisar` | 10 | 8,78 | 5,14 | 4,67 |
| 11 | `TestCA485_SoloIntegrarLaBaseEsSinRevisar` | 3 | 8,63 | 6,09 | 5,81 |
| 12 | `TestCA782_EfectivoAltoLasCuatro` | 0 | 8,11 | 5,66 | 3,37 |
| 13 | `TestHallazgod00a72_CA484_CA486_ConGit240LaBaseSeSepara` | 2 | 7,68 | 5,34 | 4,82 |
| 14 | `TestCA486_ConflictoAlIntegrarLaBaseEsLaReviewCompleta` | 2 | 7,29 | 4,83 | 4,44 |
| 15 | `TestCA426_SalidaConRango` | 0 | 7,29 | 5,55 | 5,11 |
| 16 | `TestHallazgo4acfc8_CA484_UnReplaceNoEscondeElCambioConLaBaseIntegrada` | 2 | 7,09 | 4,92 | 4,42 |
| 17 | `TestCA422_DeltaEncadenaConElMasNuevoYSaltaLosParciales` | 0 | 7,00 | 5,40 | 4,90 |
| 18 | `TestCA484_LensAManoConLaBaseIntegrada` | 2 | 6,97 | 4,67 | 4,19 |
| 19 | `TestHallazgo68644c_CA293_ReviewDeLoQueNoEsLaTareaNoCorre` | 13 | 6,69 | 3,25 | 3,20 |
| 20 | `TestHallazgo4acfc8_CA481_UnReplaceNoEscondeElCambioDeUnRango` | 2 | 6,66 | 4,58 | 4,20 |
| 21 | `TestCA424_DeltaChicoEnUnaRamaGrandeLlevaLasCuatro` | 0 | 6,58 | 4,74 | 3,17 |
| 22 | `TestCA443_ElReviewerQueEditaOBorraUnHallazgoIgnoradoEsNoEntregable` | 4 | 6,57 | 3,11 | 2,79 |
| 23 | `TestCA620_DeltaDeUnaLenteCorreEsa` | 0 | 6,32 | 4,67 | 4,11 |
| 24 | `TestCA293_SpecSinSlugValidoNoDaTarea` | 7 | 6,27 | 3,58 | 3,13 |
| 25 | `TestCA432_BaseConDesdeYConDelta` | 0 | 5,86 | 3,93 | 2,90 |
| 26 | `TestCA419_LaRamaQueReescribeElContratoNoLoCambia` | 10 | 5,66 | 2,93 | 2,75 |
| 27 | `TestCA484_DeltaRevisaXYZSinLoQueTrajoLaBase` | 0 | 5,65 | 4,05 | 3,63 |
| 28 | `TestCA416_ArbolSucioEsErrorYLaReviewNoLanzaPasadas` | 26 | 5,61 | 2,73 | 2,78 |
| 29 | `TestCA422_DeltaSinRegistroQueEncadeneEsError` | 8 | 5,58 | 3,26 | 2,86 |
| 30 | `TestCA487_UnaFallaDeGitEnElMergeSinteticoEsUnError` | 2 | 5,44 | 4,05 | 3,95 |

| Duración (base) | Tests | Suma base (s) | Suma git real (s) | Suma git real + sin sondeo (s) |
|---|---:|---:|---:|---:|
| hasta 0,1 s | 55 | 0,7 | 0,8 | 0,7 |
| 0,1–0,5 s | 24 | 8,3 | 4,3 | 4,3 |
| 0,5–1 s | 46 | 36,0 | 20,5 | 20,1 |
| 1–2 s | 101 | 143,5 | 78,9 | 69,6 |
| 2–5 s | 89 | 272,6 | 158,9 | 136,9 |
| 5–10 s | 31 | 193,6 | 127,4 | 112,9 |
| 10–20 s | 8 | 104,6 | 76,4 | 69,1 |
| 20–60 s | 1 | 30,1 | 16,8 | 16,4 |

Por archivo, ninguno pasa del 8,2 % de la base: `evidencia_de_la_review_delta_test.go` 64,5 s, `base_de_la_review_ronda1_test.go` 46,2 s, `review_aislada_evidencia_test.go` 46,2 s, `review_por_diferencia_ronda1_test.go` 39,3 s, `base_de_la_review_test.go` 38,6 s.

## Causas

### 1. El shim de git de macOS (la mayor)

En esta Mac `git` es `/usr/bin/git`, el lanzador de Xcode: en cada llamada busca la carpeta de desarrollo activa y recién ahí ejecuta `/Applications/Xcode.app/Contents/Developer/usr/bin/git`. Es la misma versión (2.54.0, Apple Git-157) y el mismo `--exec-path`.

| 100 llamadas | Shim `/usr/bin/git` | Git real de Xcode |
|---|---:|---:|
| `git --version` | 1,22 s | 0,43 s |
| `git rev-parse HEAD` | 1,29 s | 0,49 s |
| `/bin/sh -c true`, como referencia | 0,34 s | |

Son unos 8 ms de más por llamada. `DEVELOPER_DIR` no lo baja. Cada review lanza muchos git:

- `TestCA161_ReviewCruzada`, 5 reviews de una lente: 209 git (~40 por review). Tarda 3,6 s con el shim, 1,9 s con el git real y 1,45 s si además se quita el sondeo de `stream` (tres veces cada uno, con la base corriendo al lado).
- `TestCA782_EfectivoAltoLasCuatro`, 4 reviews de 4 lentes: 404 git (~25 por pasada). Con el shim son ~5 s de sus 8,1 s.

Los git de una pasada se repiten: en 4 reviews de 4 lentes hay 72 `diff --name-only`, 60 `rev-parse --show-toplevel`, 40 `rev-parse --path-format=absolute` y 36 `ls-files --full-name`. Salen de las fotos de antes y después de cada pasada (`agentcmd.Take`, `FotoGitAjeno`, `idsDeHallazgos`). Cada review lee además 3 veces `show <merge-base>:./hoom.yaml` y corre 3 veces `merge-base`.

El PATH no alcanza para esquivar el shim: `raPATH` (177 llamadas en 31 archivos) y `sobre_review_test.go` fijan `PATH=bin:/usr/bin:/bin:...`, así que esos tests caen en el shim aunque haya otro git primero en el PATH de quien corre los tests. Por eso la variante "git real" agrega un enlace al git real en el PATH y además en esos dos PATH armados a mano.

Ahorro medido: 791,8 s → 485,9 s, **−305,9 s (−38,6 %)**, sin ningún test rojo. Son unas 39.000 llamadas a git en la suite, estimadas a 7,9 ms de diferencia cada una.

### 2. El sondeo de 150 ms de `stream`

`reviewcmd.stream` (reviewcmd.go:2236) mira el estado del run y, si sigue corriendo, duerme 150 ms. Un provider falso tarda unos pocos milisegundos, así que casi toda pasada paga una siesta entera después de que el run terminó. En `TestCA161`, pasar el sueño a 5 ms baja 0,42 s en 5 pasadas: ~85 ms por pasada. La suite corre 588 pasadas.

Ahorro medido sobre el git real: 485,9 s → 432,3 s, **−53,6 s (−11 %)**, y −59,7 s en la repetición (495,7 s → 436,0 s): 91 ms por pasada en promedio, porque los providers que tardan más dejan menos siesta. `agentcmd.stream` (agentcmd.go:930) tiene el mismo sondeo; no está medido.

### 3. Las esperas de 1,1 s

`rdEsperarSegundo` duerme 1,1 s para que dos registros de review no compartan el segundo del id (`20060102T150405_xxxxxx`). La escribió el test-writer a ciegas (b83345c, 2026-09-28). Corre 74 veces en la suite: **81,4 s dormidos**, que se ahorran enteros si un reloj inyectable reemplaza la espera. `Records` ya ordena por `CreatedAt` con nanosegundos; si alguna lectura compara ids al segundo, eso hay que verlo al implementar.

### 4. Compilar hoom en cada test

`hbHoomReal`, `htHoomReal` y `qcHoom` corren `go build ./cmd/hoom` en cada test que los pide: 17 veces por corrida, ~0,5 s cada una con el caché caliente (el enlazado). Compilar una vez por proceso ahorra **~8 s**.

### 5. Lo que queda

Con el git real y sin sondeo quedan 432 s. Unos 170 s son git (39.000 llamadas a 4,4 ms, estimado), 81 s las esperas de 1,1 s y 8 s compilar hoom. El resto es el trabajo propio de cada test: los sh de los providers falsos, el disco y el código de Go. Hay dos costos propios de algunos tests:

- `TestCA413_MilesDeNoRastreadosNoSeLeenEnteros` y `TestCA413_UnCambioDeMilesDeRutasNoGuardaSuLista` plantan miles de archivos: 18,4 s en la base y 17,9 s al final. Es disco, no git: casi no bajan.
- `TestCA432_LaBaseEsElCommitQueLaRefNombrabaAlEmpezar` barre 16 casos, cada uno con una review y un git falso de shell que envuelve al real.

Los tests de procesos y memoria (`review_aislada_rss_test.go`, `grupo_de_procesos_test.go`, `cli_falso_test.go`) suman 2,8 s en la base: no son una causa.

## Por qué no `t.Parallel()`

Solo 17 tests usan `t.Parallel()`. El resto no puede: hay 42 `t.Setenv` en los tests, entre ellos los de `fakeProvider` (90 llamadas) y `raPATH` (177). Go entra en pánico si un test usa `t.Setenv` y `t.Parallel`. Para paralelizar adentro del proceso hay que sacar del entorno el PATH, `HOOM_TASK` y `CODEX_HOME` y pasarlos por `Options`: es tocar casi todos los tests y la API.

La otra forma es repartir el paquete en varios procesos de `go test`, cada uno con un `-run` distinto: el entorno sigue aislado por proceso y no se toca ningún test, pero el gate tiene que saber repartir.

Medido con `go test -run` por grupo, los grupos armados con los tiempos de la base para que duren parecido, todos a la vez:

| Corrida | Procesos | Pared (s) | Contra 1 proceso | Rojos |
|---|---:|---:|---:|---:|
| Base (shim, sondeo de 150 ms) | 1 | 791,8 | — | 0 |
| Base | 3 | 279 | ×2,8 | 0 |
| Git real + sin sondeo | 1 | 432,3 | — | 0 |
| Git real + sin sondeo | 3 | 153 | ×2,8 | 0 |
| Git real + sin sondeo | 6 | 83 | ×5,2 | 0 |

Los tests de memoria (`raTopeRSS`) y de relojes de 1 s pasaron con 6 procesos y una carga de ~5. Que pasen una vez no prueba que nunca fallen: la tarjeta que reparta tiene que correrlo muchas veces.

## Ahorro por cambio

| Cambio | Ahorro | Cómo se sabe | Toca producción | Riesgo |
|---|---|---|---|---|
| A. Git real en los tests (`gittest` + 2 `PATH` armados a mano) | **−305,9 s** (−38,6 %) | corrida entera | no | bajo: el mismo binario de git, sin el lanzador |
| B. `stream` sin sondeo (`runcmd.Manager.Esperar`) | **−53,6 s** sobre A (−11 %) | corrida entera, con 5 ms como cota del cambio | sí, chico | bajo: la narración no cambia |
| C. Reloj en vez de esperas de 1,1 s | **−81,4 s** (estimado: el tiempo dormido) | contador, 74 esperas en 39 tests | sí: un reloj del paquete | medio: `CreatedAt` unos segundos adelantado |
| D. Compilar hoom una vez por proceso | **~−8 s** (estimado: 16 × 0,5 s) | contador, y `go build` medido aparte | no | bajo |
| A + B + C + D | 791,8 → **~343 s** (−57 %) | A y B medidos, C y D estimados | | |
| E. Repartir en 3 procesos (después de A + B) | 432,3 → **153 s** de pared | corrida entera | el gate | medio: carga y tests de memoria |

Con `-race` (el `cmd` completo del gate, 1.025 s el 2026-12-03) no está medido. A, C y D ahorran tiempo de reloj, no de CPU, así que deberían restar parecido.

## Recomendación

1. **Firmar la spec `tests-de-review-sin-esperas`** con A, B y D, y decidir P1 (C). Ninguno cambia una aserción. A es casi todo el ahorro y no toca producción.
2. **La tarjeta siguiente es repartir el paquete en procesos dentro del gate.** Es el salto más grande (×2,8 con 3 procesos, ×5,2 con 6) y no toca tests, pero cambia cómo corre el gate y hay que probarlo bajo carga muchas veces.
3. Hoy, sin código: poner otro git antes que `/usr/bin` en el `PATH` (por ejemplo `brew install git`) acelera los demás paquetes y a hoom mismo. En reviewcmd ayuda poco, porque los 177 `raPATH` fijan `/usr/bin`. No está medido.

## Seguimientos que no entran en la spec

- `gitx` podría esquivar el shim también para los usuarios de hoom en macOS (unos 8 ms por git, cientos de git por review o verify).
- Menos git por pasada: cachear dentro de una review el merge-base, el `hoom.yaml` de la base y el toplevel del repo. Son unos 25 de los ~100 git de una review de 4 lentes, ~0,1 s por review con el git real.
- Paralelizar adentro del proceso: sacar el `PATH`, `HOOM_TASK` y `CODEX_HOME` del entorno de los fixtures.
- `TestHallazgoc1ec5c` de `internal/hoomfs` sigue fallando en esta Mac; es otro tema.
