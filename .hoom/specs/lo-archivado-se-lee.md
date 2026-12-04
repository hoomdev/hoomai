# Spec: lo archivado se lee

Estado: BORRADOR — pendiente de aprobación humana.
Tarjeta: `lo-archivado-se-lee`. Origen: análisis del volumen de `.hoom/` del 2026-12-02, paso 1a. Criterios CA-838 a CA-851.

## Objetivo

Preparar que lo cerrado ocupe un archivo por tarea en vez de cientos, sin perder nada. Esta spec define el formato del archivo de tarea y hace que todo lo que hoy lee la evidencia lea también lo archivado, con el mismo resultado. Nadie escribe archivos de tarea todavía: eso es la 1b. Primero leer, después escribir: si algo sale mal acá, no se borró nada.

Medido en main `1d061fb` el 2026-12-03: de 4.359 archivos en git, 2.969 son de `.hoom/`. De esos, 2.278 están en `.hoom/findings` (1.076 hallazgos cerrados con su `.res.json`, 126 abiertos), 313 en `.hoom/verdicts`, 176 en `.hoom/reviews` y 80 en `.hoom/approvals`. Los cerrados se reparten en unas 40 tareas.

## No-goals

- Escribir archivos de tarea, sellar al cerrar (`hoom task done`), sellar las tareas históricas o borrar sueltos: es la 1b, con su prueba de equivalencia.
- La evidencia sin tarea, por release: es la 1c.
- Un índice local, SQLite o compresión.
- Archivar `.hoom/runs`, `.hoom/envelopes`, `.hoom/items` o `.hoom/specs`.
- Cambiar la regla de AGENTS.md que pide la ruta del veredicto: los veredictos nuevos se siguen escribiendo sueltos.
- Medir velocidad: se mide en la 1b, con archivos reales.

## Contratos

### El archivo de tarea

- Vive en `.hoom/archivo/<AAAA>/<nombre>.jsonl`. `<AAAA>` son cuatro dígitos. `<nombre>` empieza con una minúscula o un dígito y sigue con minúsculas, dígitos, `.`, `_` o `-`.
- Se leen solo los archivos regulares con esa forma, abiertos por descriptores y sin seguir enlaces simbólicos. Cualquier otra cosa bajo `.hoom/archivo/` no se lee.
- Una línea por registro, terminada en `\n`: un objeto JSON con exactamente tres claves.

  ```
  {"ruta":".hoom/findings/<id>.json","sha256":"<64 hex>","texto":"<contenido>"}
  ```

- `ruta` es la ruta que el registro tendría suelto: un archivo `.json` directamente dentro de `.hoom/findings/`, `.hoom/verdicts/`, `.hoom/reviews/` o `.hoom/approvals/`.
- `texto` son los bytes de ese archivo tal cual, y `sha256` es su sha256 en hexadecimal minúscula. El registro es el archivo byte a byte y se puede comparar con su original en la historia de git.
- Una línea vacía al final no cuenta. Las líneas no tienen orden obligatorio.

### Lo archivado se lee como lo suelto

- Cada lector de esas cuatro carpetas ve la unión de los archivos sueltos y los registros de todos los archivos de tarea, como si cada registro fuera el archivo suelto de su `ruta`.
  - Hallazgos, resoluciones y subidas se juntan sin importar dónde está cada uno.
  - Los veredictos, reviews y aprobaciones archivados cuentan igual que los sueltos.
- Eso vale para `hoom finding list`, `hoom status`, `hoom check`, `hoom report`, `hoom costo`, `hoom board`, `hoom item show`, `hoom spec status`, `hoom verify` (sus gates `spec_approved` y `findings_open`), `hoom review` (su base y sus colas), `hoom task done`, el piloto, el Studio y el tablero de la terminal.
- Un comando que mira si un registro existe antes de escribir (como `hoom finding resolve`) lo encuentra igual si está archivado. Nada escribe un suelto en una ruta archivada; lo nuevo se sigue escribiendo suelto.
- `hoom check` sigue leyendo desde el más nuevo, pero los veredictos archivados entran en el recorrido: su referencia es siempre la que daría `verdict.LatestComplete` sobre la unión.
- Donde hoom muestra la ruta de un registro que solo existe archivado, muestra `<archivo>:<línea> (<ruta>)`, por ejemplo `.hoom/archivo/2026/x.jsonl:12 (.hoom/verdicts/<id>.json)`. Eso pasa en el detalle de la tarjeta, en el pedido de intento 2 del piloto y en la línea de review del tablero.
- La línea de tiempo de una tarjeta (`boardcmd.TimelineFor`, la del Studio y la del tablero) no cambia porque sus registros pasen de sueltos a un archivo de tarea en un commit: ese commit no agrega ni quita entradas.

### Registros dañados y repetidos

- Un registro dañado se lee como un archivo ilegible en su `ruta`, con el aviso o el fallo que hoy da ese tipo de archivo, y nombra `<archivo>:<línea>`:
  - un hallazgo dañado hace fallar cerrado `findings_open`;
  - un veredicto dañado da el aviso de veredicto ilegible;
  - una resolución o una subida dañadas avisan y no cierran ni suben nada.
- Es dañada una línea con una `ruta` válida y un `sha256` que no es el de su `texto`.
- Una línea que no se puede atribuir a una ruta válida no cuenta como registro y hace fallar cerrado `findings_open` con `archivo ilegible <archivo>:<línea>`, porque podría ser un hallazgo. Son las líneas que no son un objeto JSON con esas tres claves, y las que tienen una `ruta` fuera de las cuatro carpetas, con subcarpetas, con `..` o sin `.json`.
- La misma `ruta` suelta y archivada: con los mismos bytes cuenta una vez; con bytes distintos cuenta el suelto y se avisa `copia distinta de <ruta> en <archivo>:<línea>`.
- La misma `ruta` en dos líneas archivadas con distinto `texto`, sin suelto, es un registro dañado: no se sabe cuál vale.

### Fuera del cambio y del ciego

- `.hoom/archivo/` entra en las exclusiones que hoy tienen las cuatro carpetas: no cambia la huella del cambio, no entra en el diff de la review ni en las líneas de producto o pruebas, y suma al tamaño `hoom` del veredicto. Salvo una aprobación solo archivada: cuenta en la huella como su archivo suelto, así que archivarla deja la huella igual.
- El árbol ciego del test-writer no lleva `.hoom/archivo/`, como hoy no lleva `.hoom/verdicts/` ni `.hoom/findings/`: un archivo de tarea cita código.
- Ningún rol escribe en `.hoom/archivo/`. Un run de cualquier rol que crea, cambia o borra algo ahí termina NO ENTREGABLE por manipulación, con `un <rol> no toca .hoom/archivo`.

## Casos límite

- Sin `.hoom/archivo/`, todo es como hoy: es el caso de todo proyecto al instalar esta versión.
- Un archivo de tarea vacío, o solo con una línea vacía, no tiene registros y no avisa.
- Un archivo de tarea que es un enlace simbólico o una FIFO no se lee y hace fallar cerrado `findings_open`, como hoy un hallazgo que es un enlace.
- Un `texto` más grande que el tope que hoy tiene su tipo de archivo suelto es un registro dañado, como lo sería el suelto.
- En un worktree de tarea se lee su propio `.hoom/archivo/`, como sus otras carpetas.
- Donde hoy se lee la evidencia de otro árbol (la base de `hoom review`, el árbol de `hoom task done`), se lee también su `.hoom/archivo/`.

## Criterios de aceptación

- CA-838: en un proyecto con hallazgos abiertos y cerrados (con resoluciones y una subida), veredictos completos, parciales y rojos, reviews y aprobaciones, mover a archivos de tarea cualquier subconjunto de esos registros deja idénticos la salida, el stderr y el exit de `hoom finding list --json`, `hoom status --json`, `hoom check --json`, `hoom report --json`, `hoom costo --json`, `hoom board --json`, `hoom item show <slug> --json` y `hoom spec status <spec>`. La única diferencia admitida son las rutas de los registros archivados, con la forma del contrato. Es una propiedad sobre proyectos al azar, más casos fijos: todo archivado, la mitad, un archivo de tarea vacío y sin `.hoom/archivo/`; estos dos últimos dan la salida de hoy, sin avisos nuevos.
- CA-839: `hoom verify --spec` da los mismos estados de gate con la aprobación y los hallazgos cerrados archivados que con todo suelto. `spec_approved` pasa con la aprobación vigente archivada, `findings_open` falla igual con un hallazgo abierto archivado, y el veredicto nuevo queda suelto en `.hoom/verdicts/`.
- CA-840: una resolución suelta cierra un hallazgo archivado y una archivada cierra uno suelto; una subida suelta sube un hallazgo archivado. `hoom finding resolve` de un hallazgo cuya resolución está archivada se niega como con la resolución suelta y no escribe nada.
- CA-841: cada daño de la línea de un hallazgo (JSON roto, una clave de más o de menos, `ruta` con subcarpeta, con `..` o fuera de las cuatro carpetas, `sha256` distinto) hace fallar cerrado `findings_open` nombrando `<archivo>:<línea>`. Con `sha256` distinto, un veredicto da el aviso de veredicto ilegible y una resolución deja abierto su hallazgo con aviso.
- CA-842: la misma ruta suelta y archivada con los mismos bytes cuenta una vez y sin aviso; con bytes distintos cuenta la suelta y avisa `copia distinta de <ruta> en <archivo>:<línea>`; dos líneas archivadas distintas sin suelto son un registro dañado.
- CA-843: solo se leen los `.hoom/archivo/<AAAA>/<nombre>.jsonl` regulares. Un registro en `.hoom/archivo/x.jsonl`, `.hoom/archivo/26/x.jsonl`, `.hoom/archivo/2026/x.json` o `.hoom/archivo/2026/sub/x.jsonl` no cuenta. Un archivo de tarea que es un enlace simbólico a otro proyecto, o una FIFO, no se lee y hace fallar cerrado `findings_open`.
- CA-844: `hoom check` da la referencia de `verdict.LatestComplete` sobre la unión en tres casos: el completo más nuevo está archivado; está suelto y hay parciales archivados más nuevos; dos del mismo segundo, uno suelto y otro archivado.
- CA-845: agregar, cambiar o borrar un archivo de tarea no cambia la huella del cambio, salvo por una aprobación solo archivada, que cuenta como suelta, ni el diff que recibe `hoom review`, no suma líneas de producto ni de pruebas, y suma al tamaño `hoom` del veredicto.
- CA-846: el árbol ciego del test-writer no tiene `.hoom/archivo/` aunque el proyecto sí lo tenga.
- CA-847: un run de writer, test-writer, reviewer o refutador que crea, cambia o borra un archivo bajo `.hoom/archivo/` termina NO ENTREGABLE con `un <rol> no toca .hoom/archivo`.
- CA-848: la ruta de un registro que solo existe archivado se muestra como `<archivo>:<línea> (<ruta>)` en `hoom item show <slug>` (texto y `--json`), en el pedido de intento 2 del piloto y en la línea de review del tablero.
- CA-849: `boardcmd.TimelineFor` de una tarjeta da las mismas entradas antes y después de un commit que mueve sus veredictos, hallazgos, resoluciones, reviews y aprobación de sueltos a un archivo de tarea.
- CA-850: en un worktree de tarea con sus hallazgos medium archivados, `hoom task done` cuenta igual el tope de `findings.max_pendientes`; y la base de `hoom review --delta` encuentra una review completa archivada.
- CA-851: el README documenta el archivo de tarea y su formato. [verifica: grep -q "archivo de tarea" README.md && grep -q ".hoom/archivo/" README.md]

## Decisiones

De la persona (2026-12-03, Hoom: «Sí, tómalas»; se toman las propuestas):

- P1. **`texto` lleva los bytes del archivo**, no el objeto JSON: fidelidad byte a byte verificable con el `sha256`, cada lector usa su parser de siempre y un ilegible también se archiva. `grep` sigue encontrando ids y claves. El objeto se leería mejor en el PR, pero cambia los bytes.
- P2. **Carpeta por año**: unos 120 archivos por año al ritmo de hoy. El año lo pone la 1b: el del sellado.
- P3. **Suelto y archivado con bytes distintos: cuenta el suelto y avisa.** Lo vivo manda y la 1b nunca deja los dos. Se descartó tratarlo como dañado.
- P4. **La ruta de un registro archivado se muestra como `<archivo>:<línea> (<ruta>)`.** Se descartó un verbo nuevo, `hoom ver <id>`.
- P5. **Una línea no atribuible hace fallar cerrado `findings_open`**, porque podría ser un hallazgo.

Enmienda 1 (2026-12-03, Hoom: «Enmienda y firmo»): la huella cuenta `.hoom/approvals/`; una aprobación solo archivada cuenta como suelta. Sacarla rompería CA-838: sellar cambiaría la huella y `hoom check` no reconocería el veredicto.

## Riesgos y deuda aceptada

- Hasta la 1b, `.hoom/archivo/` solo lo arman los tests: el formato puede pedir una enmienda cuando se escriba de verdad.
- Un archivo de tarea se lee entero en cada lectura: unos 40 archivos en vez de unos 2.900, pero uno enorme costaría siempre. La 1b decide si parte por tamaño.
- El `sha256` detecta un `texto` cambiado, no una línea entera falsa. La prueba fuerte es la historia de git: la 1b sella en un PR, y ningún rol toca `.hoom/archivo/`.
- CA-838 es una propiedad sobre proyectos al azar y suma tiempo a `cmd/hoom`.
