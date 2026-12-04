# Spec: lo cerrado se archiva

Estado: BORRADOR — pendiente de aprobación humana.
Tarjeta: `lo-cerrado-se-archiva`. Origen: análisis del volumen de `.hoom/` del 2026-12-02, paso 1b. Trae como requisitos los 5 medium y los 2 low que dejó abiertos la review de `lo-archivado-se-lee` (decisión de Hoom del 2026-12-04). Criterios CA-862 a CA-874.

## Objetivo

Que lo cerrado pase de cientos de archivos sueltos a un archivo por tarea, sin perder nada. La 1a ya lee igual lo suelto y lo archivado; esta spec escribe los archivos de tarea, al cerrar una tarea y, una vez, para las cerradas de antes. Solo sella lo commiteado y comprueba que la lectura da lo mismo.

Medido en main `ca3189b` el 2026-12-04: de 4.422 archivos en git, 3.011 son de `.hoom/`. Las 43 tarjetas en Hecho tienen 1.986 registros para sellar (2,86 MB; el archivo más grande, 0,22 MB). Sellarlas deja `.hoom/` en unos 1.070 archivos. Otras 33 tareas sin tarjeta tienen 446 más: sellarlas lo deja en unos 655.

## No-goals

- La evidencia sin tarea (127 registros): es la 1c, por release.
- Sellar aprobaciones: cada una solo archivada le cuesta a la huella un `git hash-object` (12,8 ms en esta Mac); las 82 sumarían un segundo a cada `hoom check`.
- Sellar hallazgos abiertos: quedan sueltos hasta cerrarse.
- Un índice local, SQLite, compresión o partir archivos por tamaño.
- Cambiar el formato del archivo de tarea de la 1a.
- Sellar de verdad las tareas de este repo: es un PR aparte, con la medición.

## Contratos

### Qué se sella de una tarea

- Los registros de la tarea `<slug>`:
  - sus hallazgos cerrados (`task: <slug>` y una resolución válida), con su resolución y su subida si la tiene;
  - sus reviews (`task: <slug>`);
  - sus veredictos: los de spec `.hoom/specs/<slug>.md` y, sin spec, los de la rama `hoom/<slug>`.
- Quedan sueltos: los hallazgos abiertos con sus subidas, las aprobaciones, los registros de otra tarea o sin tarea, y los ilegibles, que no se pueden atribuir.
- Solo se sella un registro commiteado en `HEAD` y sin cambios en el árbol: sus bytes son los de la historia de git. Uno sin commitear o cambiado no se sella y se nombra.
- Se sella en `.hoom/archivo/<AAAA>/<slug>.jsonl`, con `<AAAA>` el año UTC del sellado, una línea por registro y el formato de la 1a. Si la tarea ya tiene archivo de tarea, en cualquier año, las líneas nuevas van al final y las que tiene no se tocan.
- Un registro ya archivado con los mismos bytes no se repite: solo se borra su suelto.
- Un slug que no sirve de `<nombre>` de archivo de tarea no se sella.

### La prueba de equivalencia

- Antes de escribir, el sellado se niega si un registro ya está archivado con otros bytes, o si el archivo de tarea existe y no es un archivo regular o tiene líneas ilegibles.
- Después de escribir el archivo y borrar los sueltos, hoom vuelve a leer la unión de las cuatro carpetas. Tiene que dar los mismos registros con los mismos bytes, los mismos avisos e ilegibles y la misma huella del cambio que antes.
- Si algo difiere, deshace todo: el archivo de tarea vuelve a como estaba y los sueltos vuelven desde `HEAD`. Sale con 1 y nombra la primera diferencia.
- Un sellado termina entero o no deja nada: ni un archivo a medias ni un suelto borrado sin su línea.

### `hoom archivar`

- `hoom archivar [<slug>...] [--si] [--json]`. Sin `--si` es en seco: lista y no escribe nada.
- Sin slugs, mira las tarjetas en Hecho (con `hecho_en` o históricas, como las da el tablero) con registros para sellar. Imprime una línea por tarjeta, `<slug>: <n> registros -> <archivo>`, y al final el total de archivos sueltos que dejarían de existir.
- Aparte lista las tareas sin tarjeta con registros para sellar: `sin tarjeta: <slug> (<n> registros): se sella nombrandola`.
- Con slugs, sella solo esas. Puede sellar una tarjeta en Hecho, o una tarea sin tarjeta y sin espacio de trabajo. Si una nombrada no cumple, se niega con su motivo y no sella ninguna.
- Sin nada para sellar: `nada que sellar`, y sale con 0.
- Corre en el árbol principal: dentro de `.hoom/worktrees/<slug>` se niega (dos ramas sellando la misma tarea chocarían al integrar). Un sellado a la vez por proyecto: el segundo se niega.
- Cada tarea se sella con su prueba: si una falla, las ya selladas quedan, la que falló no deja nada y sale con 1.
- Lo sellado queda sin commitear, como la marca de `hoom task done`.

### Al cerrar una tarea

- `hoom task done <slug>` sin `--force` sella la tarea en el árbol principal después de marcar la tarjeta hecha, si la punta de `hoom/<slug>` ya está en `HEAD`. Imprime `hoom: sellados <n> registros de <slug> en <archivo> - commitealo con la tarjeta`.
- Si la rama no está integrada en ese árbol, no sella e imprime `hoom: sin sellar: la rama hoom/<slug> no esta en este arbol; despues de integrarla: hoom archivar <slug> --si`.
- Si el sellado falla, la tarea queda cerrada y la tarjeta hecha: imprime el motivo y la misma acción. Un sellado fallido no deshace el cierre.
- Con `--force` no sella.

### Guardar lo sellado (hallazgos 57e0df y e7f0f9)

- `hoom guardar <slug>` (y `hoom item save`) guarda en un solo commit el archivo de tarea de la tarjeta junto con el borrado de los sueltos que pasaron a él. Después, `git status` no muestra nada del traslado.
- Si el archivo de tarea tiene líneas sin commitear de otra tarjeta, se niega, las nombra y no commitea nada.

### La huella con aprobaciones archivadas (hallazgos 66930f y 581328)

- Si `git hash-object --path` falla para una aprobación solo archivada, la huella no se calcula de otra forma: `hoom check` y `hoom verify` fallan nombrando la aprobación y el motivo.
- Ese `git` corre acotado por `gitx.TopeListado`. Pasado el tope muere con sus hijos y la huella falla con `git no respondio`.

### La historia de la tarjeta (hallazgo d0bcab)

- El borrado de un suelto es un traslado, y no entra en la línea de tiempo, cuando el árbol de ese mismo commit tiene el registro archivado con los mismos bytes, en cualquier archivo de tarea. No importa dónde esté hoy el archivo de tarea ni si ese commit lo tocó.
- El borrado de un suelto que no quedó archivado sigue entrando, como hoy.

### Deuda que se paga (low be2c28 y 55766b)

- La línea de un archivo de tarea se lee y se escribe solo en `internal/archivo`: el tablero no la vuelve a declarar.
- La ruta `<archivo>:<línea> (<ruta>)` de un registro de otro árbol se arma en una sola función.

## Casos límite

- Un hallazgo cerrado después del sellado queda suelto hasta el sellado siguiente.
- Una resolución sigue a su hallazgo: se sella con la tarea del hallazgo, aunque la haya escrito otra tarea.
- Una resolución inválida deja abierto su hallazgo: no se sella ninguno de los dos.
- Un veredicto en la rama `hoom/<slug>` con el spec de otra tarea es de la tarea de su spec.
- En un año nuevo, una tarea sigue en el archivo del año en que se selló por primera vez.

## Criterios de aceptación

- CA-862: `hoom archivar` sin `--si` lista las tarjetas en Hecho con registros para sellar (cuántos y en qué archivo), el total de sueltos que dejarían de existir y, aparte, las tareas sin tarjeta. No escribe nada: el árbol y `git status` quedan idénticos, con y sin `--json`.
- CA-863: con una tarjeta en Hecho con hallazgos cerrados (con resolución y subida) y abiertos, reviews, veredictos con spec y de rama, aprobaciones y registros de otra tarea, `hoom archivar <slug> --si` deja en su archivo de tarea exactamente los registros del contrato, con los bytes de `HEAD`; esos sueltos ya no están y lo demás queda igual. `hoom finding list --json`, `hoom check --json`, `hoom board --json`, `hoom item show <slug> --json` y `hoom costo --json` dan lo mismo que antes, salvo las rutas de lo archivado.
- CA-864: un registro de la tarea sin commitear, o commiteado y cambiado en el árbol, no se sella y se nombra; el resto de la tarea sí.
- CA-865: sellar de nuevo una tarea con un hallazgo cerrado después agrega sus dos líneas al final del archivo que ya tiene, aunque sea de otro año, sin cambiar las anteriores. Sin nada nuevo da `nada que sellar` y no cambia nada.
- CA-866: con una copia distinta de un registro ya archivada en otro archivo de tarea, o con una línea ilegible en el archivo de la tarea, `hoom archivar --si` no sella esa tarea, sale con 1, nombra el motivo y la deja como estaba. Si había otra tarea antes, esa queda sellada.
- CA-867: `hoom archivar <slug> --si` se niega, sin sellar ninguna de las nombradas, cuando una es una tarjeta que no está en Hecho o una tarea con espacio de trabajo. Una tarea sin tarjeta y sin espacio de trabajo se sella nombrándola.
- CA-868: `hoom archivar` se niega dentro de `.hoom/worktrees/<slug>` y mientras otro sellado del proyecto está en curso.
- CA-869: `hoom task done` con la rama integrada sella la tarea e imprime su línea. Con la rama sin integrar o con `--force` no sella; sin integrar imprime la acción. Si el sellado falla, la tarea queda cerrada, la tarjeta hecha y se imprime el motivo.
- CA-870: después de sellar, `hoom guardar <slug>` hace un commit con la tarjeta, el archivo de tarea y los borrados, y `git status --porcelain` queda vacío. Con un archivo de tarea que tiene líneas sin commitear de otra tarjeta, se niega nombrándolas y no commitea nada.
- CA-871: con una aprobación solo archivada, si `git hash-object --path` falla (por ejemplo, con `TMPDIR` inexistente), `hoom check` sale con 1 nombrando la aprobación y nunca da otra huella.
- CA-872: con una aprobación solo archivada y un filtro `clean` que no responde, `hoom check` termina dentro de `gitx.TopeListado` (los tests lo achican) con `git no respondio`, y no deja procesos vivos.
- CA-873: `boardcmd.TimelineFor` da las mismas entradas antes y después en dos casos: una aprobación copiada al archivo en un commit y su suelto borrado en el siguiente, y un archivo de tarea renombrado después del sellado. El borrado de un suelto que no está archivado sigue dando su entrada.
- CA-874: el README documenta `hoom archivar` y el sellado en `hoom task done`. [verifica: grep -q "hoom archivar" README.md && grep -q "nada que sellar" README.md]

## Decisiones

De la persona (2026-12-04, Hoom: «Sí, tómalas»; se toman las propuestas):

- P1. **`hoom task done` sella si la rama ya está integrada**; `hoom archivar`, lo demás. Se descartó sellar solo a mano: depende de acordarse.
- P2. **Las tareas sin tarjeta se sellan nombrándolas.** Se descartó sellarlas solas (una puede estar viva en otro clon) y dejarlas para la 1c.
- P3. **Las aprobaciones no se sellan**, por su costo en la huella.
- P4. **`hoom archivar`, en seco salvo `--si`**, como `hoom gc` y los verbos de la tarjeta. Se descartó `hoom gc --sellar`: `gc` borra disco local; esto cambia evidencia en git.
- P5. **Un sellado que no pasa su prueba se deshace entero**, en vez de quedar a medias con aviso.

## Riesgos y deuda aceptada

- La misma tarea sellada en dos ramas de cierre choca al integrar: archivar solo se niega en los espacios de trabajo.
- La prueba lee la unión dos veces por tarea: sellar las 43 históricas tarda.
- La velocidad con archivos reales se mide en el PR que sella las de este repo, no en un criterio.
