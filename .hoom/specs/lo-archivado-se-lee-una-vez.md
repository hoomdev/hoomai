# Spec: lo archivado se lee una vez

Estado: APROBADO (implementación directa 2026-12-05).
Tarjeta: `lo-archivado-se-lee-una-vez`. Origen: medición del 2026-12-05 con la rama local `sellado-historico`. Criterios CA-881 a CA-887.

## Objetivo

Que leer lo archivado no cueste más que leerlo suelto, sin cambiar lo que hoom lee ni muestra. Hoy cada lector llama a `archivo.Leer`, que parsea y verifica todos los archivos de tarea: `hoom costo` lo hace 45 veces. Y el tablero, con un sellado sin commitear, compara con HEAD cada registro por separado y una vez por tarjeta.

Medido en la Mac, mediana de 5, con la telemetría local copiada. `sellado-historico` (`a5f7832`) tiene 2.451 registros en 77 archivos de tarea (4,2 MB). «En su rama» es un worktree sobre `80b3f68`, como la medición original; «integrado», un clon local con `main` en `a5f7832`:

| Comando | `80b3f68` | en su rama | integrado | prototipo, fecha | prototipo, bytes | `Leer` |
|---|---|---|---|---|---|---|
| `hoom costo --json` | 0,39 s | 1,52 s | 1,56 s | 0,39 s | 0,53 s | 45 |
| `hoom board --json` | 2,55 s | 3,18 s | 3,80 s | 2,57 s | 2,77 s | 47 |
| `hoom check --json` | 0,22 s | 0,35 s | 0,26 s | 0,24 s | 0,25 s | 2 |
| `hoom finding list --json` | 1,05 s | 1,16 s | 1,09 s | 0,99 s | 1,01 s | 5 |

En su rama, `check` paga además que `git diff` contra `main` ve los 2.528 archivos del sellado. Una lectura completa cuesta 27 ms; leer los bytes de los 77 archivos y compararlos, 1,4 ms; un `lstat` de cada uno, 0,09 ms.

Con el sellado sin commitear sobre `80b3f68`, lo que deja `hoom task done` hasta el commit:

| Sin commitear | `hoom board --json` | `enHead` | `Leer` | git | prototipo |
|---|---|---|---|---|---|
| 40 | 61,8 s | 2.000 | 2.097 | 4.103 | 2,58 s, 105 git |
| 136 | 212 s | 6.800 | 6.897 | 13.703 | 2,97 s |
| 2.451 | cortado a los 600 s | | | | 3,61 s, 105 git |

Con 2.451, `hoom item show` de una sola tarjeta tarda 147 s; con el prototipo, 1,5 s. `tree.sinCommitear` (`internal/boardcmd/gather.go:848`) corre una vez por tarjeta (50). Por cada registro sin commitear, `tree.enHead` llama a `archivo.Buscar` (otra lectura completa) y a `gitx.ShowFile`, que lanza dos git.

El prototipo (en el scratchpad, no es la implementación) guarda lo que arma de cada archivo de tarea, calcula `sinCommitear` una vez por árbol y pide HEAD con `sellado.BytesEnHead`. Da la misma salida byte a byte que el hoom de `80b3f68` sobre los mismos árboles: los cuatro comandos en su rama e integrado, el tablero con 136 y `hoom item show` con 2.451.

## No-goals

- Cambiar el formato del archivo de tarea, lo que se sella, o la salida y los avisos de un comando.
- Un índice en disco, SQLite o una caché entre procesos.
- Abaratar la primera lectura de cada proceso o partir archivos de tarea por tamaño.

## Contratos

### Una lectura por proceso

- `archivo.Leer(root)` guarda lo que armó de cada archivo de tarea. La llamada siguiente del mismo proceso vuelve a listar `.hoom/archivo/` y solo parsea y verifica los archivos que cambiaron (P1). Da siempre lo que daría una lectura nueva.
- `Recorrer`, `Buscar` y `SoloArchivados` usan esa lectura.
- Las raíces se comparan por su ruta absoluta limpia.
- `archivo.Parseados(root)` cuenta los archivos de tarea de `root` que el proceso parseó; `archivo.Olvidar()` vacía lo guardado.
- Lo devuelto no comparte memoria modificable con lo guardado, y se puede leer desde varias goroutines.
- De cada raíz se guardan solo los archivos de su última lectura.
- Con `HOOM_ARCHIVO_SIN_CACHE=1` cada llamada parsea todo, como hoy (P3).

### El tablero con un sellado sin commitear

- `tree.sinCommitear` se calcula una vez por árbol de evidencia (`t.once`), no por tarjeta.
- Las comprobaciones contra HEAD de ese árbol van juntas en un `git cat-file --batch`, como `sellado.BytesEnHead`: el `HEAD:<ruta>` de cada registro y el `HEAD:<archivo>` de cada archivo de tarea sin commitear.
- La respuesta es la de hoy: no aparece un registro que está en HEAD con los mismos bytes, suelto o en ese archivo de tarea, ni el suelto borrado por el traslado; los demás aparecen como `<archivo>:<línea> (<ruta>)`. Si git falla, aparecen todos.

### La historia de una tarjeta sellada

- `boardcmd.TimelineFor` lee los blobs de `.hoom/archivo/` y de los sueltos borrados en un commit de sellado en lote (`git cat-file --batch`) en vez de lanzar un `git cat-file blob` por archivo o registro, y solo considera archivos regulares (`100644`/`100755`) en el árbol del commit.

## Casos límite

- Un archivo reescrito en el lugar con el mismo tamaño y la fecha de modificación de antes (`touch -r`) se vuelve a parsear.
- Un archivo guardado que pasa a ser un enlace, una FIFO o un directorio se trata como hoy.
- Lo que hoom escribe en `.hoom/archivo/` (el sellado y su prueba de equivalencia) se ve en la lectura siguiente del mismo proceso.
- El Studio y el tablero de la terminal ven el sellado y el commit en la lectura siguiente.

## Criterios de aceptación

- CA-881: sobre secuencias al azar de cambios en `.hoom/archivo/` (agregar, cambiar, borrar y renombrar archivos de tarea; reescribir uno en el lugar con el mismo tamaño y la misma fecha de modificación; cambiarlo por un enlace o una FIFO; líneas ilegibles y dañadas), cada `archivo.Leer` da lo mismo que después de `archivo.Olvidar()`: `Nombres`, `Rutas`, `DeArchivo`, `Ilegibles`, y lo que entregan `Recorrer` y `Buscar` con sus avisos. `Parseados` sube solo por los archivos que cambiaron.
- CA-882: en un proyecto sin espacios de trabajo y con K archivos de tarea, el primer `boardcmd.Build` del proceso sube `Parseados(root)` en K y un segundo, en 0, aunque la raíz se escriba distinto. Una segunda llamada a `Leer`, `Recorrer`, `Buscar` o `SoloArchivados` tampoco lo sube.
- CA-883: escribir en el `Contenido` de una `Entrada` de `Recorrer` o `Buscar`, o en los `Ilegibles` de una lectura, no cambia la lectura siguiente. Ocho goroutines que leen la misma raíz mientras otra reescribe un archivo de tarea pasan con `-race`, y cada una ve ese archivo de antes o de después.
- CA-884: en un proyecto con archivos de tarea commiteados y sin commitear, `hoom finding list --json`, `hoom status --json`, `hoom check --json`, `hoom report --json`, `hoom costo --json`, `hoom board --json`, `hoom item show <slug> --json` y `hoom spec status <spec>` dan la misma salida, stderr y exit con y sin `HOOM_ARCHIVO_SIN_CACHE=1`.
- CA-885: con registros archivados sin commitear en los archivos de tarea de 3 tarjetas de 8, la mitad ya en HEAD como sueltos y la otra mitad nuevos, `hoom board --json` lanza la misma cantidad de git con 2 que con 300 registros, y a lo sumo dos más que sin ninguno (los registra un git de prueba primero en el PATH). El `unsynced` de cada tarjeta lista exactamente sus registros nuevos, como `<archivo>:<línea> (<ruta>)`.
- CA-886: un mismo servidor del Studio da en `GET /api/board` los bytes de `hoom board --json` antes de sellar una tarea, después de sellarla sin commitear y después del commit.
- CA-887: con 2.000 registros sintéticos sellados sin commitear en 40 archivos de tarea y 10 tarjetas, `hoom board --json` termina en menos de 15 s. Hoy serían unos 17 min (estimado: 20.000 `enHead` de unos 50 ms).

## Decisiones

De la persona (2026-12-05, Hoom):

- P1. **Cómo se sabe que un archivo cambió:** `lstat` (tamaño, dispositivo, inodo, fecha de modificación y fecha de cambio `ctime`) más regla *racy-git*: si el `ctime` está dentro de la ventana reciente respecto a la lectura guardada (< 2 s), se comparan los bytes antes de confiar en la entrada (y en Windows, sin inodo ni ctime, siempre por bytes). Así una reescritura en el lugar del mismo tamaño con `touch -r` se detecta siempre, incluso en Linux con reloj grueso de filesystem, y los archivos históricos cuestan solo un `lstat`.
- P2. **Topes de tiempo en los tests:** conteos deterministas (`CA-882`, `CA-885`) más el tope holgado de `CA-887` (`< 15 s`); se retira el antiguo `CA-888` (`+0,5 s` sobre 5.000 registros) para evitar flakiness y tiempo extra en runners compartidos de CI, sustituyéndolo por la medición real contra `sellado-historico`.
- P3. **`HOOM_ARCHIVO_SIN_CACHE`:** sí, se mantiene para `CA-884` y diagnóstico.

## Riesgos y deuda aceptada

- La primera lectura de cada proceso cuesta lo de hoy (27 ms con 4,2 MB) y crece con los años.
- El Studio guarda los archivos de cada espacio de trabajo que leyó hasta cerrarse, aunque el espacio ya no exista.
- Los topes están calibrados en la Mac: un runner más lento puede pedir subirlos, nunca sacarlos sin decisión de Hoom.
- El prototipo «fecha» validaba solo tamaño y fecha de modificación: inodo y ctime suman un campo del mismo `lstat`.
