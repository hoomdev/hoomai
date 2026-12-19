"use strict";
/* Acciones de la tarjeta (spec acciones-desde-la-tarjeta, C3).
   Qué se puede hacer con cada tarjeta, adónde se puede soltar y por qué no
   lo calcula el binario (actions, drops y ghost en /api/board): esta página
   no tiene tabla de columnas ni de reglas, solo muestra y confirma. Todo POST
   de la cabina está acá y pasa por act( con el token, y ninguno lleva una
   columna: cada acción produce evidencia y la columna la recalcula boardcmd.
   Reusa de index.html: $, esc, toast, act y j; de tablero.js: tb, experto,
   marca, abrirDetalle y abrirTerminal. */

/* vocabulario normal */
const ACC_NORMAL = {
  guardar: "Guardar",
  integrar: "Integrar",
  guardarN: n => `Guardar ${n} cambio${n === 1 ? "" : "s"} de esta tarjeta.`,
  aprobar: (t, n, quien) => `Vas a aprobar el spec de "${t}" (${n} criterio${n === 1 ? "" : "s"}) con tu identidad: ${quien}. Si el spec cambia después, la aprobación deja de valer.`,
  integrarTexto: t => `Se cierra el trabajo de "${t}": se comprueba una última vez que todo esté verde y guardado, y la tarjeta pasa a Hecho. Juntarlo con el proyecto lo hacés vos después.`,
  cortado: "Hay un trabajo interrumpido en esta tarjeta: lo que dejó a medias también se guarda.",
  desdeComoQuedo: "El trabajo nuevo empieza desde el espacio de trabajo tal como quedó.",
  retoma: "Retoma la sesión que dejó el agente.",
  sinTope: nombre => `${nombre} no acepta un tope de presupuesto ni reporta costo: este trabajo no tiene tope en USD y su gasto no se descuenta del presupuesto de la tarjeta.`,
  minimo: (nombre, m) => `${nombre} necesita al menos ${m} USD por run.`,
  porLente: "En la revisión el presupuesto es por lente: puede usar hasta cuatro.",
  noSeDeshace: "No se puede deshacer.",
  empezo: rol => `El ${rol} empezó a trabajar: su fantasma aparece en la columna siguiente.`,
  sesionAbierta: "La sesión quedó abierta en el espacio de trabajo de la tarjeta.",
  sesionYaEstaba: "La sesión ya estaba abierta.",
  piloto: "Piloto automático: si este trabajo termina bien, la tarjeta sigue sola hasta la próxima columna tuya o hasta que se agote su presupuesto.",
};
/* fin vocabulario normal */

// etiquetas con acentos, por id de acción (el binario manda las suyas sin
// acentos en label)
const ACC_LABEL = {
  "pedir-arquitecto": "Pedir al arquitecto",
  "pedir-test-writer": "Pedir al test-writer",
  "pedir-writer": "Pedir al writer",
  "pedir-reviewer": "Pedir al reviewer",
  "pedir-refutador": "Pedir al refutador",
  "aprobar": "Aprobar spec",
  "integrar": ACC_NORMAL.integrar,
  "reanudar": "Reanudar",
  "relanzar": "Volver a lanzar",
  "descartar": "Descartar cambios",
  "sesion": "Abrir sesión",
  "terminal": "Ver terminal",
  "responder": "Responder preguntas",
};

function etiquetaAccion(a) {
  if (a.id === "guardar") return experto() ? "Guardar en git" : ACC_NORMAL.guardar;
  return ACC_LABEL[a.id] || a.label;
}

function nombreCLI(p) { return (MARCAS[p] && MARCAS[p].n) || p; }

function tarjetaDe(slug) {
  for (const col of (tb.board && tb.board.columns) || [])
    for (const c of col.cards) if (c.slug === slug) return c;
  return null;
}

/* ---------- la tarjeta: sus botones, y arrastrarla ---------- */

document.addEventListener("tablero:pintado", decorar);

function decorar() {
  for (const w of document.querySelectorAll("#tb-board .tcard-wrap")) {
    const c = tarjetaDe(w.dataset.slug);
    if (!c) continue;
    w.draggable = true; // soltarla en otra columna abre la misma acción, o dice por qué no
    const visibles = (c.actions || []).filter(a => !a.expert || experto());
    w.querySelector(".tacc").innerHTML = visibles.map(a =>
      `<button class="tact${a.enabled ? "" : " off"}" data-accion="${esc(a.id)}"${a.enabled ? "" : ` aria-disabled="true" title="${esc(a.why)}"`}>${esc(etiquetaAccion(a))}</button>`).join("");
  }
}

$("tb-board").addEventListener("click", e => {
  const b = e.target.closest(".tact");
  if (!b) return;
  const c = tarjetaDe(b.closest(".tcard-wrap").dataset.slug);
  const a = c && c.actions.find(x => x.id === b.dataset.accion);
  if (a) abrirAccion(c, a);
});

let arrastrada = null;

$("tb-board").addEventListener("dragstart", e => {
  const w = e.target.closest(".tcard-wrap");
  if (!w) return;
  arrastrada = w.dataset.slug;
  e.dataTransfer.setData("text/plain", arrastrada);
  e.dataTransfer.effectAllowed = "move";
});

$("tb-board").addEventListener("dragend", () => {
  arrastrada = null;
  for (const el of document.querySelectorAll("#tb-board .col")) el.classList.remove("dropok", "dropno");
});

$("tb-board").addEventListener("dragover", e => {
  const col = e.target.closest(".col");
  const c = arrastrada && tarjetaDe(arrastrada);
  if (!col || !c || col.dataset.col === c.column) return;
  e.preventDefault();
  const d = (c.drops || []).find(x => x.column === col.dataset.col);
  for (const el of document.querySelectorAll("#tb-board .col")) el.classList.remove("dropok", "dropno");
  col.classList.add(d && d.action ? "dropok" : "dropno");
});

$("tb-board").addEventListener("drop", e => {
  const col = e.target.closest(".col");
  const c = arrastrada && tarjetaDe(arrastrada);
  arrastrada = null;
  for (const el of document.querySelectorAll("#tb-board .col")) el.classList.remove("dropok", "dropno");
  if (!col || !c) return;
  e.preventDefault();
  if (col.dataset.col === c.column) return; // en su propia columna no pasa nada
  const d = (c.drops || []).find(x => x.column === col.dataset.col);
  if (!d) return;
  const a = d.action && c.actions.find(x => x.id === d.action);
  if (!a) {
    toast(d.why || c.plain, "err");
    return;
  }
  abrirAccion(c, a);
});

/* ---------- el diálogo: nada corre sin este sí ---------- */

let confirmarAccion = null;
// QUEDA: lo que devuelve un confirmar que ya cambió el diálogo por otro
const QUEDA = Symbol("queda");

function abrirAccion(c, a) {
  if (!a.enabled) {
    toast(a.why, "err");
    return;
  }
  if (a.id === "terminal") return abrirTerminal(c.slug);
  if (a.role) return dialogoRol(c, a); // el binario dice que rol lanza; la pagina no lo adivina
  switch (a.id) {
    case "aprobar": return dialogoAprobar(c, a);
    case "integrar": return dialogoIntegrar(c, a);
    case "guardar": return dialogoGuardar(c, a);
    case "descartar": return dialogoDescartar(c, a);
    case "sesion": return dialogoSesion(c, a);
    case "responder": return dialogoResponder(c);
  }
}

function dialogo(titulo, html, confirmar, textoOK) {
  $("acc-title").textContent = titulo;
  $("acc-body").innerHTML = html;
  $("acc-err").textContent = "";
  $("acc-ok").textContent = textoOK || "Confirmar";
  $("acc-ok").style.display = confirmar ? "" : "none";
  $("acc-ok").disabled = false;
  confirmarAccion = confirmar;
  $("accshade").style.display = "block";
  $("accdlg").style.display = "block";
}

function cerrarDialogo() {
  confirmarAccion = null;
  $("accshade").style.display = "none";
  $("accdlg").style.display = "none";
}

$("acc-cancel").addEventListener("click", cerrarDialogo);
$("accshade").addEventListener("click", cerrarDialogo);
document.addEventListener("keydown", e => {
  if (e.key === "Escape" && $("accdlg").style.display === "block") {
    e.stopImmediatePropagation();
    cerrarDialogo();
  }
}, true);

$("acc-ok").addEventListener("click", async () => {
  if (!confirmarAccion) return;
  $("acc-ok").disabled = true;
  $("acc-err").textContent = "";
  try {
    const msg = await confirmarAccion();
    if (msg === QUEDA) return;
    cerrarDialogo();
    if (msg) toast(msg, "ok");
  } catch (e) {
    // el error del servidor, tal como lo manda, y el diálogo queda abierto
    $("acc-err").textContent = e.message;
    $("acc-ok").disabled = false;
  }
});

function urlTarjeta(c) { return `/api/board/${encodeURIComponent(c.slug)}`; }

/* ---------- pedir al rol, reanudar, volver a lanzar ---------- */

function dialogoRol(c, a) {
  const ex = experto();
  const reanuda = a.id === "reanudar";
  const revision = a.role === "reviewer";
  // el refutador arma su propio pedido: se muestra y no se edita
  const fijo = a.role === "refutador";
  const opciones = a.providers.map(p => `<option value="${esc(p.name)}"${p.ok ? "" : " disabled"}${p.default ? " selected" : ""}>
      ${esc(nombreCLI(p.name))}${p.ok ? (p.same_provider ? " (sesión nueva aislada)" : "") : ` — ${esc(p.why)}`}</option>`).join("");
  const avisos = [];
  if (reanuda) avisos.push(ex ? `Retoma la sesión <code>${esc(a.resume_id)}</code>.` : esc(ACC_NORMAL.retoma));
  if ((reanuda || a.id === "relanzar") && c.unsynced.length) avisos.push(esc(ACC_NORMAL.desdeComoQuedo));
  // la cinta: que el encadenamiento sea consciente en el momento del si
  if (c.item.auto === "hasta-humano") avisos.push(esc(ACC_NORMAL.piloto));
  const html = `
    ${avisos.map(t => `<div class="aviso">${t}</div>`).join("")}
    <div class="fld"><label>Rol</label><div>${esc(a.role)}</div></div>
    <div class="fld"><label for="acc-prov">Provider</label>
      <select id="acc-prov"${reanuda ? " disabled" : ""}>${opciones}</select></div>
    <div class="fld"><label for="acc-model">Modelo</label>
      <input id="acc-model" value="${esc(a.model || "")}" placeholder="${esc(siVacio(a, "model"))}"></div>
    <div class="fld"><label for="acc-effort">Esfuerzo</label>
      <input id="acc-effort" value="${esc(a.effort || "")}" placeholder="${esc(siVacio(a, "effort"))}"></div>
    <div class="fld"><label for="acc-budget">Presupuesto en USD</label>
      <input id="acc-budget" type="number" min="0" step="0.1" value="${a.budget_usd != null ? esc(String(a.budget_usd)) : ""}" placeholder="vacío: sin tope"></div>
    <div class="aviso" id="acc-budgetnote"></div>
    <div class="hint" id="acc-timeout">${esc(tiempoLimite(a.timeout_s, a.origen))}</div>
    ${revision ? `<div class="fld"><label for="acc-lens">Lente de revisión</label>
      <select id="acc-lens">
        <option value="">Automático según riesgo</option>
        <option value="risk">Solo risk</option>
        <option value="reliability">Solo reliability</option>
        <option value="resilience">Solo resilience</option>
        <option value="readability">Solo readability</option>
      </select></div>` : `<div class="fld"><label for="acc-pedido">Pedido</label><textarea id="acc-pedido"${fijo ? " readonly" : ""}>${esc(a.pedido)}</textarea></div>`}`;
  dialogo(`${etiquetaAccion(a)} · ${c.item.titulo}`, html, async () => {
    const budget = $("acc-budget");
    const valor = budget.disabled || budget.value.trim() === "" ? null : Number(budget.value);
    const body = {
      action: a.id,
      provider: $("acc-prov").value,
      model: modeloPedido(a, $("acc-prov").value, $("acc-model").value.trim()),
      budget_usd: valor,
      pedido: revision ? "" : fijo ? a.pedido : $("acc-pedido").value,
      effort: $("acc-effort").value.trim(),
      // lo que el dialogo mostro: si la tarjeta cambio mientras estaba
      // abierto, no se lanza con otros valores (hallazgo faff7c)
      vista: vistaDe(a),
    };
    if (revision && $("acc-lens") && $("acc-lens").value) body.lens = $("acc-lens").value;
    const r = await act(urlTarjeta(c) + "/launch", body);
    return ACC_NORMAL.empezo(r.role || a.role);
  }, "Lanzar");
  // el nivel de la accion, traducido para el provider que se ve: cambiar de
  // provider lo re-traduce si la persona no escribio otro modelo
  let anterior = a.providers.find(x => x.default);
  const alCambiar = () => {
    const p = a.providers.find(x => x.name === $("acc-prov").value);
    const modelo = $("acc-model");
    if (a.nivel && p && modelo.value.trim() === ((anterior && anterior.model) || "")) modelo.value = p.model || "";
    anterior = p;
    const budget = $("acc-budget");
    const notas = [];
    if (p && p.same_provider && p.note) notas.push(p.note + ".");
    if (p && !p.budget) {
      budget.disabled = true;
      budget.value = "";
      notas.push(ACC_NORMAL.sinTope(nombreCLI(p.name)));
    } else {
      budget.disabled = false;
      if (budget.value === "" && a.budget_usd != null) budget.value = String(a.budget_usd);
      if (p && p.min_budget_usd) notas.push(ACC_NORMAL.minimo(nombreCLI(p.name), p.min_budget_usd));
      if (revision) notas.push(ACC_NORMAL.porLente);
    }
    $("acc-budgetnote").textContent = notas.join(" ");
  };
  $("acc-prov").addEventListener("change", alCambiar);
  alCambiar();
}

// siVacio is what an emptied Modelo or Esfuerzo launches: hoom.yaml's value
// when the action brings it from there, also by riesgo ("hoom.yaml, riesgo
// alto"; an empty field asks for nothing, so the next level wins), else the
// CLI's own.
function siVacio(a, campo) {
  const v = a[campo];
  return v && a.origen && String(a.origen[campo] || "").startsWith("hoom.yaml") ? `vacío: el de hoom.yaml (${v})` : "vacío: el que usa el CLI por defecto";
}

// modeloPedido is the model the dialog asks for: the level's translation
// for the chosen provider, untouched, asks for nothing, so the launch keeps
// its level and its origin (proporcion-por-riesgo); anything else is the
// person's model.
function modeloPedido(a, provider, valor) {
  const p = a.providers.find(x => x.name === provider);
  return a.nivel && p && valor === (p.model || "") ? "" : valor;
}

// vistaDe is what the action proposes as the dialog shows it: its role, its
// default provider, its values and the session it resumes.
function vistaDe(a) {
  const p = a.providers.find(x => x.default);
  return {
    role: a.role || "", provider: p ? p.name : "", model: a.model || "", nivel: a.nivel || "", effort: a.effort || "",
    budget_usd: a.budget_usd != null ? a.budget_usd : null, timeout_s: a.timeout_s || 0, resume_id: a.resume_id || "",
  };
}

// tiempoLimite is the line under the budget: the timeout the launch takes,
// exact (90 s is not 2 min), and "(el de hoom)" only when nothing declared
// it. The Studio shows it; it is changed in hoom.yaml or with --timeout.
function tiempoLimite(s, origen) {
  const seg = s || 1800;
  const deHoom = origen && origen.timeout ? origen.timeout === "provider" : !s;
  const min = Math.floor(seg / 60), resto = seg % 60;
  if (resto === 0) return deHoom ? `tiempo limite: ${min} min (el de hoom)` : `tiempo limite: ${min} min`;
  return `tiempo limite: ${min ? `${min} min ` : ""}${resto} s`;
}

/* ---------- las firmas: aprobar e integrar ---------- */

function dialogoAprobar(c, a) {
  const html = `<p>${esc(ACC_NORMAL.aprobar(c.item.titulo, c.evidence.criteria, a.signer))}</p>
    <p><button class="act" id="acc-verspec">Leer el spec</button></p>`;
  dialogo(`${etiquetaAccion(a)} · ${c.item.titulo}`, html, async () => {
    await act(`/api/specs/${encodeURIComponent(c.slug)}/approve`, { card: c.slug });
    return "Spec aprobado: la tarjeta sigue sola cuando su evidencia la gane.";
  }, "Aprobar");
  $("acc-verspec").addEventListener("click", () => {
    cerrarDialogo();
    if (tb.open !== c.slug) abrirDetalle(c.slug);
    // el spec esta en la pestana Que, aunque el detalle haya quedado en otra
    $("tb-dtabs").querySelector('[data-pane="que"]').click();
  });
}

function dialogoIntegrar(c, a) {
  const html = `<p>${esc(ACC_NORMAL.integrarTexto(c.item.titulo))}</p>
    <div class="fld"><label for="int-modo">Cómo integrar</label><select id="int-modo">
      <option value="merge" selected>Merge local (--no-ff) + archivar evidencia</option>
      <option value="solo">Solo cerrar tarea (dejar rama hoom/${esc(c.slug)} para merge manual)</option>
      <option value="pr">Push + abrir Pull Request (gh pr create)</option>
    </select></div>
    <label class="preg-opt" id="int-rama-wrap"><input type="checkbox" id="int-borrar-rama" checked><span>Borrar la rama local <code>hoom/${esc(c.slug)}</code> después del merge</span></label>
    ${experto() ? `<p class="hint">Con merge local corre <code>git merge --no-ff hoom/${esc(c.slug)}</code> + sellado/archivo atómico (aborta limpio si hay conflicto).</p>` : ""}`;
  dialogo(`${etiquetaAccion(a)} · ${c.item.titulo}`, html, async () => {
    const modo = $("int-modo").value;
    const body = modo === "merge"
      ? { merge: true, borrar_rama: Boolean($("int-borrar-rama") && $("int-borrar-rama").checked) }
      : modo === "pr"
        ? { pr: true }
        : {};
    const r = await act(`/api/tasks/${encodeURIComponent(c.slug)}/done`, body);
    const res = r && r.result;
    if (res && res.pr_url) return `PR creado: ${res.pr_url}`;
    if (res && res.merged) return res.archived
      ? `Integrada y archivados ${res.sealed_count} registros en ${res.archive_file}.`
      : "Integrada en la rama base: la tarjeta pasa a Hecho.";
    return "Listo: la tarjeta pasa a Hecho.";
  }, "Integrar");
  const sync = () => {
    const wrap = $("int-rama-wrap");
    if (wrap) wrap.style.display = $("int-modo").value === "merge" ? "" : "none";
  };
  $("int-modo").addEventListener("change", sync);
  sync();
}

/* ---------- guardar y descartar ---------- */

function dialogoGuardar(c, a) {
  const ex = experto();
  const html = `
    ${c.interrupted ? `<div class="aviso">${esc(ACC_NORMAL.cortado)}</div>` : ""}
    <p>${esc(ACC_NORMAL.guardarN(a.paths.length))}</p>
    ${ex ? `<ul>${a.paths.map(p => `<li>${esc(p)}</li>`).join("")}</ul>
      <p class="hint">mensaje del commit: <code>hoom: guardar la tarjeta ${esc(c.slug)}</code></p>` : ""}`;
  dialogo(`${etiquetaAccion(a)} · ${c.item.titulo}`, html, async () => {
    const r = await act(urlTarjeta(c) + "/save", { paths: a.paths });
    return ex ? `Guardado en ${r.commits.length} commit${r.commits.length === 1 ? "" : "s"}.` : "Guardado.";
  }, etiquetaAccion(a));
}

function dialogoDescartar(c, a) {
  const html = `<p>Vuelven a como estaban en el último commit, y se borran los archivos nuevos:</p>
    <ul>${a.paths.map(p => `<li>${esc(p)}</li>`).join("")}</ul>
    <div class="aviso">${esc(ACC_NORMAL.noSeDeshace)} La evidencia (.hoom/) no se toca.</div>`;
  dialogo(`${etiquetaAccion(a)} · ${c.item.titulo}`, html, async () => {
    const r = await act(urlTarjeta(c) + "/discard", { paths: a.paths });
    return `Descartados: ${r.restored.length} restaurados, ${r.removed.length} borrados.`;
  }, "Descartar");
}

/* ---------- la sesión interactiva ---------- */

async function dialogoSesion(c, a) {
  let lista = [];
  try { lista = (await j("/api/providers")).filter(p => p.installed); } catch (e) { toast(e.message, "err"); return; }
  if (!lista.length) { toast("no hay ninguna CLI de IA instalada (mira hoom providers)", "err"); return; }
  const html = `<div class="fld"><label for="acc-sprov">CLI</label>
      <select id="acc-sprov">${lista.map(p => `<option value="${esc(p.name)}">${esc(nombreCLI(p.name))}</option>`).join("")}</select></div>
    <p class="hint">Abre la CLI interactiva en el espacio de trabajo de la tarjeta, con tmux, y la deja anotada en la tarjeta como quien escribe (declarado).</p>`;
  dialogo(`${etiquetaAccion(a)} · ${c.item.titulo}`, html, async () => {
    const r = await act(urlTarjeta(c) + "/session", { provider: $("acc-sprov").value });
    // queda abierto con lo que hace falta para entrar
    dialogo(`Sesión ${r.session}`, `<p>${esc(r.created ? ACC_NORMAL.sesionAbierta : ACC_NORMAL.sesionYaEstaba)}</p>
      <p>Para entrar desde una terminal: <code>${esc(r.attach)}</code></p>
      <p><button class="act" id="acc-verterm">Ver terminal</button></p>`, null);
    $("acc-verterm").addEventListener("click", () => {
      cerrarDialogo();
      abrirTerminal(c.slug);
    });
    return QUEDA; // el diálogo ya cambió: queda abierto
  }, "Abrir");
}

/* ---------- controles tácticos y preguntas de diseño ---------- */

function tarjetaPorSlug(slug) {
  return tarjetaDe(slug) || (typeof cardAh === "function" ? cardAh(slug) : null);
}

function refrescarDespues() {
  if (tb.on && typeof arrancarTablero === "function") arrancarTablero();
  if (tb.open && typeof pedirDetalle === "function") pedirDetalle(++tb.genD);
  if (typeof ah !== "undefined") {
    if (ah.on && typeof pedirAhora === "function") pedirAhora(++ah.gen);
    if (ah.ficha && typeof pedirFicha === "function") pedirFicha(++ah.genF);
  }
}

function splitComas(raw) {
  return String(raw || "").split(",").map(s => s.trim()).filter(Boolean);
}

let _provCache = null;
async function proveedoresDeRol() {
  if (_provCache) return _provCache;
  try {
    const lista = await j("/api/providers");
    _provCache = (lista || []).filter(p => p.installed && p.capabilities && p.capabilities.system_prompt);
  } catch (_) {
    _provCache = [];
  }
  return _provCache;
}

function opcionesReviewer(provs, actual) {
  const opts = [`<option value="">Automático (otro provider si hay instalado)</option>`];
  const vistos = new Set();
  for (const p of provs) {
    vistos.add(p.name);
    opts.push(`<option value="${esc(p.name)}"${actual === p.name ? " selected" : ""}>${esc(nombreCLI(p.name))}</option>`);
  }
  if (actual && !vistos.has(actual)) {
    opts.push(`<option value="${esc(actual)}" selected>${esc(actual)} (no instalado en esta máquina)</option>`);
  }
  return opts.join("");
}

async function dialogoNuevaTarjeta(padreSlug) {
  const provs = await proveedoresDeRol();
  const avisoUnico = provs.length === 1
    ? `<div class="aviso">Solo tienes <b>${esc(nombreCLI(provs[0].name))}</b> instalado: la revisión correrá en una sesión nueva y aislada (sin historial ni memoria del writer).</div>`
    : "";
  const titulo = padreSlug ? `Partir tarjeta · nueva subtarea de ${padreSlug}` : "Nueva tarjeta";
  const html = `
    ${avisoUnico}
    <div class="fld"><label for="nt-titulo">Título</label><input id="nt-titulo" placeholder="Ej: Corazones y comentarios en recuerdos"></div>
    <div class="fld"><label for="nt-slug">Slug (opcional)</label><input id="nt-slug" placeholder="vacío: se deriva del título"></div>
    <div class="fld"><label for="nt-tipo">Tipo</label><select id="nt-tipo">
      <option value="feature">feature</option><option value="bug">bug</option><option value="refactor">refactor</option>
      <option value="seguridad">seguridad</option><option value="docs">docs</option><option value="test">test</option>
      <option value="prototipo">prototipo (contrato liviano declarado)</option>
    </select></div>
    <div class="fld"><label for="nt-prio">Prioridad</label><select id="nt-prio">
      <option value="media">media</option><option value="alta">alta</option><option value="baja">baja</option>
    </select></div>
    <div class="fld"><label for="nt-riesgo">Riesgo (define las lentes de review)</label><select id="nt-riesgo">
      <option value="normal">normal (1 lente; >400 líneas: 2)</option>
      <option value="bajo">bajo (1 lente)</option>
      <option value="alto">alto (4 lentes + medium bloquean)</option>
    </select></div>
    <div class="fld"><label for="nt-rev-prov">Reviewer (CLI, opcional)</label><select id="nt-rev-prov">${opcionesReviewer(provs, "")}</select></div>
    <div class="fld"><label for="nt-rev-mod">Modelo del reviewer (opcional)</label><input id="nt-rev-mod" placeholder="vacío: automático (ej: opus, fuerte, medio)"></div>
    <div class="fld"><label for="nt-bud">Presupuesto en USD (opcional)</label><input id="nt-bud" type="number" min="0" step="0.5" placeholder="vacío: sin tope"></div>
    <div class="fld"><label for="nt-auto">Piloto automático</label><select id="nt-auto">
      <option value="">manual</option><option value="hasta-humano">hasta-humano (requiere presupuesto)</option>
    </select></div>
    <div class="fld"><label for="nt-deps">Depende de (slugs separados por coma)</label><input id="nt-deps" placeholder="ej: app-09, api-18"></div>
    <div class="fld"><label for="nt-padre">Tarjeta padre (opcional)</label><input id="nt-padre" value="${esc(padreSlug || "")}" placeholder="vacío: tarjeta independiente"></div>
    <div class="fld"><label for="nt-pedido">Pedido para el arquitecto</label><textarea id="nt-pedido" placeholder="Contexto, referencias al PRD/API o alcance..."></textarea></div>`;
  dialogo(titulo, html, async () => {
    const body = {
      titulo: $("nt-titulo").value.trim(),
      tipo: $("nt-tipo").value,
      prioridad: $("nt-prio").value,
      riesgo: $("nt-riesgo").value,
      pedido: $("nt-pedido").value.trim(),
    };
    if ($("nt-slug").value.trim()) body.slug = $("nt-slug").value.trim();
    if ($("nt-bud").value.trim() !== "") body.presupuesto_usd = Number($("nt-bud").value);
    if ($("nt-auto").value) body.auto = $("nt-auto").value;
    if ($("nt-rev-prov").value) body.reviewer_provider = $("nt-rev-prov").value;
    if ($("nt-rev-mod").value.trim()) body.reviewer_model = $("nt-rev-mod").value.trim();
    const deps = splitComas($("nt-deps").value);
    if (deps.length) body.depende_de = deps;
    if ($("nt-padre").value.trim()) body.padre = $("nt-padre").value.trim();
    const it = await act("/api/items", body);
    refrescarDespues();
    return `Tarjeta creada: ${it.slug}`;
  }, "Crear tarjeta");
}

async function dialogoAjustar(c) {
  const provs = await proveedoresDeRol();
  const it = c.item || {};
  const rActual = it.riesgo || "normal";
  const autoActual = it.auto === "hasta-humano" ? "hasta-humano" : "no";
  const depsActual = (it.depende_de || []).join(", ");
  const revProvActual = it.reviewer_provider || "";
  const revModActual = it.reviewer_model || "";
  const avisoEscalado = (c.evidence && c.evidence.riesgo === "alto" && rActual !== "alto")
    ? `<div class="aviso">Riesgo efectivo <b>alto</b> (${esc(c.evidence.riesgo_motivo || "escalado por rutas de riesgo")}). Si los archivos disparadores son UI o no críticos, afina <code>rutas.excluir_de_riesgo</code> en <code>hoom.yaml</code>.</div>`
    : "";
  const html = `
    ${avisoEscalado}
    <div class="fld"><label for="aj-riesgo">Riesgo declarado</label><select id="aj-riesgo">
      <option value="bajo"${rActual === "bajo" ? " selected" : ""}>bajo</option>
      <option value="normal"${rActual === "normal" ? " selected" : ""}>normal</option>
      <option value="alto"${rActual === "alto" ? " selected" : ""}>alto (4 lentes)</option>
    </select></div>
    <div class="fld"><label for="aj-auto">Piloto automático</label><select id="aj-auto">
      <option value="no"${autoActual === "no" ? " selected" : ""}>apagado</option>
      <option value="hasta-humano"${autoActual === "hasta-humano" ? " selected" : ""}>hasta-humano</option>
    </select></div>
    <div class="fld"><label for="aj-bud">Presupuesto en USD</label><input id="aj-bud" type="number" min="0" step="0.5" value="${it.presupuesto_usd != null ? esc(String(it.presupuesto_usd)) : ""}" placeholder="sin cambio"></div>
    <div class="fld"><label for="aj-rev-prov">Reviewer (CLI, opcional)</label><select id="aj-rev-prov">${opcionesReviewer(provs, revProvActual)}</select></div>
    <div class="fld"><label for="aj-rev-mod">Modelo del reviewer (opcional)</label><input id="aj-rev-mod" value="${esc(revModActual)}" placeholder="vacío: automático"></div>
    <div class="fld"><label for="aj-deps">Depende de (slugs separados por coma)</label><input id="aj-deps" value="${esc(depsActual)}" placeholder="vacío: sin dependencias"></div>
    <div class="fld"><label for="aj-tp">Tope palabras del spec (opcional; 0 = sin tope)</label><input id="aj-tp" type="number" min="0" value="${it.tope_palabras != null ? esc(String(it.tope_palabras)) : ""}"></div>
    <div class="fld"><label for="aj-tc">Tope criterios del spec (opcional; 0 = sin tope)</label><input id="aj-tc" type="number" min="0" value="${it.tope_criterios != null ? esc(String(it.tope_criterios)) : ""}"></div>
    <div class="fld"><label for="aj-mot">Motivo del tope (obligatorio si cambias topes)</label><input id="aj-mot" value="${esc(it.tope_motivo || "")}" placeholder="por qué cambia el tope"></div>`;
  dialogo(`Ajustar tarjeta · ${it.titulo || c.slug}`, html, async () => {
    const body = {
      riesgo: $("aj-riesgo").value,
      auto: $("aj-auto").value,
      depende_de: splitComas($("aj-deps").value),
      reviewer_provider: $("aj-rev-prov").value,
      reviewer_model: $("aj-rev-mod").value.trim(),
    };
    if ($("aj-bud").value.trim() !== "") body.presupuesto_usd = Number($("aj-bud").value);
    const tp = $("aj-tp").value.trim(), tc = $("aj-tc").value.trim(), mot = $("aj-mot").value.trim();
    const cambiaTope = (tp !== "" && String(it.tope_palabras ?? "") !== tp) || (tc !== "" && String(it.tope_criterios ?? "") !== tc);
    if (cambiaTope) {
      if (tp !== "") body.tope_palabras = Number(tp);
      if (tc !== "") body.tope_criterios = Number(tc);
      body.motivo = mot;
    }
    await act(urlTarjeta(c) + "/set", body);
    refrescarDespues();
    return "Tarjeta actualizada (guardala en git cuando quieras).";
  }, "Guardar cambios");
}

function dialogoSubirHallazgo(slug, id) {
  const html = `
    <p>Al subir el hallazgo <code>${esc(id)}</code> pasa a ser <b>bloqueante</b>: la tarjeta vuelve a Review para que puedas hacer una ronda focalizada de corrección.</p>
    <div class="fld"><label for="rh-reason">Motivo (obligatorio)</label><textarea id="rh-reason" placeholder="Ej: deja la sección en Cargando ante 404; conviene corregirlo ahora"></textarea></div>`;
  dialogo(`Subir hallazgo · ${id}`, html, async () => {
    const reason = $("rh-reason").value.trim();
    if (!reason) throw new Error("escribí el motivo para subir el hallazgo");
    await act(`/api/board/${encodeURIComponent(slug)}/findings/${encodeURIComponent(id)}/raise`, { reason });
    refrescarDespues();
    return `Hallazgo ${id} subido: ahora bloquea.`;
  }, "Subir a bloqueante");
}

function dialogoResponder(c) {
  const doc = c.preguntas;
  if (!doc) {
    toast("esta tarjeta no tiene preguntas pendientes", "err");
    return;
  }
  const qs = doc.preguntas || [];
  const subs = doc.subtareas_propuestas || [];
  const qHtml = qs.map((q, idx) => {
    const opts = (q.opciones || []).map((o, oi) => {
      const checked = o === q.recomendada || (!q.recomendada && oi === 0);
      const rec = o === q.recomendada ? " (Recomendada)" : "";
      return `<label class="preg-opt"><input type="radio" name="pq-${idx}" value="${esc(o)}"${checked ? " checked" : ""}><span>${esc(o)}${rec}</span></label>`;
    }).join("");
    return `<div class="preg-q" data-qid="${esc(q.id)}" data-idx="${idx}">
      <div><b>${esc(q.id)}</b> · ${esc(q.texto)}</div>
      ${opts}
      <input class="pq-otro" placeholder="o escribí otra respuesta personalizada…">
    </div>`;
  }).join("");
  const subHtml = !subs.length ? "" : `<div class="fld"><label>Subtareas propuestas (marcá las que quieras crear ahora)</label>` +
    subs.map((s, i) => `<label class="preg-opt"><input type="checkbox" class="pq-sub" data-si="${i}"><span><b>${esc(s.titulo)}</b>${s.slug ? ` (<code>${esc(s.slug)}</code>)` : ""}${s.riesgo ? ` · riesgo ${esc(s.riesgo)}` : ""}</span></label>`).join("") +
    `</div>`;
  const archAcc = (c.actions || []).find(x => (x.providers || []).length > 0);
  const provHtml = archAcc && (archAcc.providers || []).length
    ? `<div class="fld"><label for="pq-prov">Provider para retomar</label><select id="pq-prov">${archAcc.providers.map(p => `<option value="${esc(p.name)}"${p.ok ? "" : " disabled"}${p.default ? " selected" : ""}>${esc(nombreCLI(p.name))}</option>`).join("")}</select></div>`
    : "";
  const html = `
    ${doc.resumen ? `<div class="aviso">${esc(doc.resumen)}</div>` : ""}
    ${qHtml}
    ${subHtml}
    <div class="fld"><label for="pq-nota">Nota opcional</label><textarea id="pq-nota" placeholder="Aclaraciones o límites extra..."></textarea></div>
    <label class="preg-opt"><input type="checkbox" id="pq-cont" checked><span>Relanzar al rol enseguida (usa --resume si el caché sigue caliente)</span></label>
    ${(doc.ronda || 1) < 2 ? `<label class="preg-opt"><input type="checkbox" id="pq-otra-ronda"><span>Permitir una 2ª ronda de aclaración si aún queda algo crítico ambiguo</span></label>` : ""}
    ${provHtml}`;
  dialogo(`Responder preguntas · ${c.item.titulo}`, html, async () => {
    const respuestas = {};
    for (const el of $("acc-body").querySelectorAll(".preg-q")) {
      const qid = el.dataset.qid, idx = el.dataset.idx;
      const otro = el.querySelector(".pq-otro").value.trim();
      const sel = el.querySelector(`input[name="pq-${idx}"]:checked`);
      const val = otro || (sel ? sel.value : "");
      if (!val) throw new Error(`falta elegir respuesta para ${qid}`);
      respuestas[qid] = val;
    }
    for (const cb of $("acc-body").querySelectorAll(".pq-sub:checked")) {
      const s = subs[Number(cb.dataset.si)];
      if (!s) continue;
      const subBody = { titulo: s.titulo, padre: c.slug };
      if (s.slug) subBody.slug = s.slug;
      if (s.tipo) subBody.tipo = s.tipo;
      if (s.prioridad) subBody.prioridad = s.prioridad;
      if (s.riesgo) subBody.riesgo = s.riesgo;
      if (s.pedido) subBody.pedido = s.pedido;
      if ((s.depende_de || []).length) subBody.depende_de = s.depende_de;
      await act("/api/items", subBody);
    }
    const body = {
      respuestas,
      nota: $("pq-nota").value.trim(),
      continuar: $("pq-cont").checked,
      permitir_otra_ronda: Boolean($("pq-otra-ronda") && $("pq-otra-ronda").checked),
    };
    if ($("pq-prov") && $("pq-prov").value) body.provider = $("pq-prov").value;
    const r = await act(urlTarjeta(c) + "/responder", body);
    refrescarDespues();
    return r.launch ? `Respuestas guardadas y ${r.launch.role || "rol"} relanzado.` : "Respuestas guardadas.";
  }, "Responder");
}

async function dialogoPilotoCola() {
  let estado = { activa: false };
  try { estado = await j("/api/piloto/cola"); } catch (_) {}
  const aviso = estado.activa
    ? `<div class="aviso">Ya hay un piloto de cola en curso. Espera a que termine antes de lanzar otro.</div>`
    : `<div class="aviso">Nunca aprueba specs ni integra tareas: cada tarjeta se detiene en <b>Tu aprobación</b>, <b>Tu aceptación</b> o ante un rojo/tope.</div>`;
  const html = `
    ${aviso}
    <div class="fld"><label for="pc-modo">Modo</label><select id="pc-modo">
      <option value="cola">Cola autónoma (tarjetas con piloto hasta-humano)</option>
      <option value="disenar">Diseñar lote de Backlog (arquitecto -> Tu aprobación)</option>
      <option value="ambos">Cola autónoma + diseñar Backlog con pedido</option>
    </select></div>
    <div class="fld"><label for="pc-conc">Tarjetas en paralelo (concurrencia)</label><input id="pc-conc" type="number" min="1" max="8" value="2"></div>
    <div class="fld"><label for="pc-usd">Tope global USD de esta corrida (opcional)</label><input id="pc-usd" type="number" min="0" step="0.5" placeholder="vacío: solo topes por tarjeta"></div>`;
  dialogo("Piloto de cola", html, async () => {
    const modo = $("pc-modo").value;
    const body = {
      concurrencia: Number($("pc-conc").value) || 2,
      disenar: modo === "disenar" || modo === "ambos",
      solo_disenar: modo === "disenar",
    };
    if ($("pc-usd").value.trim() !== "") body.max_usd = Number($("pc-usd").value);
    const r = await act("/api/piloto/cola", body);
    refrescarDespues();
    return `Piloto de cola iniciado (concurrencia ${r.concurrencia}).`;
  }, "Iniciar cola");
}

document.addEventListener("click", e => {
  const pc = e.target.closest("[data-piloto-cola]");
  if (pc) { dialogoPilotoCola(); return; }
  const nt = e.target.closest("[data-nueva-tarjeta]");
  if (nt) { dialogoNuevaTarjeta(""); return; }
  const pt = e.target.closest("[data-partir]");
  if (pt) { dialogoNuevaTarjeta(pt.dataset.partir); return; }
  const aj = e.target.closest("[data-ajustar]");
  if (aj) {
    const c = tarjetaPorSlug(aj.dataset.ajustar);
    if (c) dialogoAjustar(c);
    return;
  }
  const rs = e.target.closest("[data-raise-id]");
  if (rs) { dialogoSubirHallazgo(rs.dataset.raiseSlug, rs.dataset.raiseId); return; }
  const rp = e.target.closest("[data-responder]");
  if (rp) {
    const c = tarjetaPorSlug(rp.dataset.responder);
    if (c) dialogoResponder(c);
  }
});
