# Spec: lo cerrado no cuesta

Estado: BORRADOR — pendiente de aprobación humana.
Tarjeta: `lo-cerrado-no-cuesta`. Origen: análisis del volumen de `.hoom/` del 2026-12-02, paso 0. Criterios CA-825 a CA-837.

## Objetivo

Que lo que ya terminó deje de costar en las lecturas que se repiten y en el disco de la máquina, sin cambiar todavía el formato de la evidencia. Medido en este repo el 2026-12-02:

- `hoom board --json` tarda 14 s en un proceso nuevo: 433 llamadas a git, entre ellas 122 `diff --numstat` y 122 `merge-base` que salen de las colas de review. Un experimento que no calcula las colas de las tarjetas cerradas lo bajó a 4,5 s. Hoy las 41 tarjetas de Hecho ya muestran `review_id` vacío.
- `hoom check` parsea los 299 veredictos para quedarse con el último completo.
- `costcmd.HoyEn`, que el tablero llama cada 10 s, parsea los 459 `.meta.json` para sumar los de hoy.
- `.hoom/runs` guarda 459 narraciones `.jsonl`, 411 de más de 30 días; `.hoom/cache` ocupa 1,6 GB en 95.661 archivos, casi todo dejado a mano. Nada vence.

## No-goals

- Cambiar el formato o el lugar de la evidencia que viaja (veredictos, hallazgos, reviews, aprobaciones, items): es el paso 1.
- Un índice SQLite o una caché de git en disco.
- La vuelta en caliente del tablero (2,9 s medidos: `rev-parse --verify`, `merge-base --is-ancestor`, el índice de tokens de los tests) y que el Studio pida el tablero cada segundo.
- Borrar algo de `.hoom/envelopes`: de sus `trasplantados` saca `TestsProtegidos` los tests que el writer no puede tocar.
- Tocar algo fuera de `.hoom/` (por ejemplo `.claude/worktrees`), o borrar sin que la persona lo pida.
- Cambiar el texto `run no encontrado: <id>` de la narración que falta.

## Contratos

### `hoom gc`

```
hoom gc [--borrar] [--dias <n>] [dir]
```

- Sin `--borrar` no borra nada: lista y sale con 0. Con `--borrar`, borra exactamente lo que listaría.
- `--dias` vale 30 si falta (P3) y tiene que ser un entero mayor que 0: si no, `hoom gc: --dias tiene que ser un entero mayor que 0`, sin borrar. Los flags y operandos siguen `cliargs` como los demás verbos.
- **Para borrar** hay una sola clase: la narración `.hoom/runs/<id>.jsonl` de un run cuyo `<id>.meta.json` se lee, tiene `ended_at` de hace más de `--dias` días y `status` distinto de `running`. El `.meta.json` queda, porque es el costo de `hoom costo`. Antes de borrar cada una, `--borrar` vuelve a leer su meta.
- **Ajeno** es cada entrada de primer nivel de `.hoom/cache/` que hoom no escribe. Hoom escribe `locks/`, `verify-live.jsonl`, `cockpit-*.kdl` y `tablero/`. Lo ajeno se lista y nunca se borra, ni con `--borrar` (P1).
- **No se toca nunca**: `.hoom/cache/locks/` (es el candado del kernel: borrar el archivo mientras alguien lo tiene deja entrar a dos), `verify-live.jsonl`, `.hoom/envelopes`, `.hoom/worktrees`, `.hoom/isolated`, un run sin meta legible, nada fuera de `.hoom/` y nada a través de un enlace simbólico. El recorrido va por descriptores, como el resto de la telemetría.
- Salida en stdout, una línea por entrada, ordenadas por ruta, con el tamaño en base 1024 y un decimal (`812B`, `4.9K`, `1.6G`):

```
borraria  .hoom/runs/<id>.jsonl  <tamano>  (run terminado el <AAAA-MM-DD>)
ajeno     .hoom/cache/<nombre>  <tamano>  <AAAA-MM-DD>
total: <n> para borrar (<tamano>), <m> ajenos (<tamano>)
  Accion: hoom gc --borrar
  Lo ajeno no lo escribio hoom: borralo tu si ya no sirve
```

  Con `--borrar` la palabra es `borrado` y no hay línea de acción. La línea de acción sale solo si `<n>` > 0 y sin `--borrar`; la de lo ajeno, solo si `<m>` > 0. La fecha de lo ajeno es la de su modificación.
- Un archivo que no se puede borrar da `no se pudo borrar <ruta>: <error>` en stderr; se sigue con el resto y el exit es 1.

### Las colas de las tarjetas cerradas

- Una tarjeta está **cerrada** si tiene `hecho_en`, o si es histórica y su evidencia la sostiene.
- El tablero (`Build`, la tarjeta y el detalle del Studio, el piloto) no calcula colas de review de una tarjeta cerrada: no lanza `git` por sus reviews. Si una histórica está sostenida se sabe antes de calcular sus colas.
- El `review_id` de una tarjeta cerrada es `""` (P2). Una tarjeta abierta, o una histórica que su evidencia ya no sostiene, calcula sus colas como hoy.

### `hoom check` desde el más nuevo

- Un veredicto que escribió hoom se llama con el segundo de su `created_at` (`verdict.EsNombre`). `hoom check` recorre los nombres del más nuevo al más viejo, de a un segundo por vez, y para en el primer segundo que tiene un veredicto completo legible. Dentro de ese segundo decide `created_at`, como en `LatestComplete`.
- Si algún nombre no es de `EsNombre`, o un veredicto leído no lleva en su nombre el segundo de su `created_at`, lee todos, como hoy.
- La referencia y la salida son las de hoy. Solo avisa de los veredictos ilegibles que llegó a leer (P4).

### `HoyEn` por nombre

- Un run se llama `<AAAAMMDD>T<HHMMSS>_<hex>`, en UTC. `HoyEn` abre solo los `.meta.json` cuyo nombre cae en una fecha UTC que toca el día de `ahora` en su zona, o la fecha anterior o la siguiente a esas, más los que no tienen un nombre de esa forma. Suma lo mismo que hoy, por `created_at` en la zona de `ahora`.

## Casos límite

- `hoom gc` en un worktree de tarea actúa sobre el `.hoom/` de ese árbol.
- `.hoom/cache/semgrep` lo escribe el gate del proyecto y no hoom: sale como ajeno.
- Un run que termina mientras corre `hoom gc` está dentro del plazo y no se toca. Un `ended_at` en el futuro tampoco.
- La narración borrada de un run deja la vista de ese run en `run no encontrado: <id>`. El run sigue en `hoom status`, en el tablero y en `hoom costo`, que leen el meta.
- En Windows, un `.jsonl` abierto por otro proceso no se puede borrar: cae en el error de arriba.

## Criterios de aceptación

- CA-825: `hoom gc` sin `--borrar`, con runs viejos y entradas ajenas en `.hoom/cache/`, deja el árbol igual byte por byte e imprime cada línea, el total y las dos líneas finales con el formato exacto; sale con 0.
- CA-826: `hoom gc --borrar` borra la narración de cada run terminado hace más de `--dias` días y deja su `.meta.json`; deja un run en curso, uno terminado dentro del plazo, uno sin meta legible, `.hoom/envelopes`, `.hoom/worktrees`, `.hoom/isolated`, `.hoom/cache/locks/` y `verify-live.jsonl`.
- CA-827: lo ajeno de `.hoom/cache/` sale con su tamaño y su fecha, y ni `hoom gc` ni `hoom gc --borrar` lo borran.
- CA-828: `--dias 0`, `--dias -3` y `--dias x` fallan con el texto exacto, sin borrar; `--dias 7` cambia el plazo; un flag desconocido falla como en los demás verbos.
- CA-829: un enlace simbólico en `.hoom/runs` o en `.hoom/cache` que apunta fuera del proyecto no se sigue, y su destino queda intacto.
- CA-830: si un `.jsonl` no se puede borrar, `hoom gc --borrar` imprime `no se pudo borrar <ruta>: <error>`, borra el resto y sale con 1.
- CA-831: después de `hoom gc --borrar`, `hoom costo` da el mismo reporte que antes y `hoom status` sigue listando los runs.
- CA-832: con una tarjeta con `hecho_en` y una histórica sostenida, las dos con reviews y con commits de código después de ellas, el tablero no lanza ningún `git` que nombre el commit de esas reviews. Las llamadas las registra un `git` de prueba puesto primero en el PATH. Una tarjeta abierta y una histórica no sostenida con reviews sí calculan sus colas.
- CA-833: el `review_id` de una tarjeta con `hecho_en` es `""` aunque su última review cubra HEAD; el de una tarjeta abierta en el mismo caso es el id de esa review.
- CA-834: `hoom check` da la misma referencia y la misma salida que antes cuando el más nuevo es parcial, rojo o ilegible, y con dos veredictos en el mismo segundo. Un `.json` ilegible más viejo que la referencia no da aviso; con un nombre que no es de `EsNombre` en la carpeta, sí lo da.
- CA-835: `HoyEn` suma lo mismo que leyendo todos con `ahora` cerca de la medianoche, en zonas UTC-12 y UTC+14. Un `.meta.json` con nombre de hace 10 días y `created_at` de hoy no suma. Uno con un nombre que no es de run se lee.
- CA-836: `hoom --help` lista `gc` y `hoom gc --help` muestra el uso de arriba.
- CA-837: el README documenta `hoom gc`, `--borrar`, `--dias` y qué no se borra nunca. [verifica: grep -q "hoom gc" README.md && grep -q -- "--dias" README.md && grep -q -- "--borrar" README.md]

## Decisiones

- **Paso 0 sin cambio de formato:** el archivo por tarea al cerrar (paso 1) lleva su propia spec.
- **`hoom gc` borra solo si se le pide y solo lo que hoom escribió y ya terminó.** Hoy eso es la narración de los runs viejos.
- **Las colas se cortan por estar cerrada la tarjeta, no por antigüedad:** una tarjeta abierta de hace un año sigue completa.
- **El nombre manda en check y en HoyEn:** el nombre de un archivo que escribió hoom es su fecha.
- **De la persona** (2026-12-03, Hoom: «haz lo más recomendable»; se toman las propuestas):
  - **P1:** `hoom gc` no borra lo ajeno de `.hoom/cache/`, solo lo lista. Son respaldos del binario y material de sesiones de agentes que hoom no escribió.
  - **P2:** la tarjeta cerrada lleva `review_id` vacío siempre. Se descartó calcular solo la cola de su review más nueva (una llamada a git por tarjeta).
  - **P3:** `--dias` vale 30 por defecto.
  - **P4:** `hoom check` deja de avisar de los veredictos ilegibles más viejos que la referencia; el tablero y `hoom report` los siguen viendo.

## Riesgos y deuda aceptada

- Un veredicto o un meta que no escribió hoom, con un nombre más viejo que su contenido, puede quedar sin leer en check o en HoyEn.
- La última tarjeta cerrada deja de mostrar su review mientras no llegue otro código a main (P2).
- El tablero sigue tardando 2,9 s en caliente y unos 4,5 s en un proceso nuevo: el Studio sigue ocupado.
- `hoom serve` sigue leyendo enteras, al arrancar, las narraciones que quedan.
- Los números son de este repo, en una Mac, el 2026-12-02.
