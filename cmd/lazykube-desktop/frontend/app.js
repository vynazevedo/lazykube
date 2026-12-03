import { Call } from "/wails/runtime.js";

const facade = "github.com/vynazevedo/lazykube/internal/desktop.Facade.";
const tones = new Set(["ok", "warn", "bad", "idle"]);

function text(value, max = 96) {
  const s = String(value ?? "");
  return s.length > max ? s.slice(0, max - 1) + "…" : s;
}

function tone(value) {
  return tones.has(value) ? value : "idle";
}

function el(tag, className, content) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (content !== undefined) node.textContent = text(content);
  return node;
}

function set(id, value) {
  const node = document.getElementById(id);
  if (node) node.textContent = text(value);
}

function fill(id, items, build, max = 20) {
  const node = document.getElementById(id);
  if (!node) return;
  node.replaceChildren(...(Array.isArray(items) ? items.slice(0, max) : []).map(build));
}

function render(o) {
  set("context", o.context);
  set("context-title", o.context);
  set("scope", o.scope);
  set("nodes", o.nodes);
  set("namespaces", o.namespaces);
  set("pods", o.pods);
  set("coverage", o.coverage);
  set("deployments", `${Number(o.deployments?.ready) || 0} de ${Number(o.deployments?.total) || 0}`);
  set("omitted", o.omitted > 0 ? `mais ${Number(o.omitted)} não mostrados` : "");
  set("mode", o.mode === "demo" ? "Dados de demonstração" : "");
  document.getElementById("mode-ro").hidden = o.readOnly !== true;
  fill("pod-health", o.podHealth, (c) => el("span", `chip tone-${tone(c.tone)}`, `${text(c.label, 24)} ${Number(c.value) || 0}`));
  fill("capacity", o.capacity, (row) => {
    const tr = el("tr", `tone-${tone(row.tone)}`);
    tr.append(el("th", "", row.resource), el("td", "mono", row.requests), el("td", "mono", row.limits), el("td", "mono", row.allocatable), el("td", "mono", row.requestsOfA), el("td", "mono", row.limitsOfA));
    tr.firstChild.scope = "row";
    return tr;
  });
  fill("incidents", o.incidents, (i) => {
    const li = el("li", `item tone-${tone(i.tone)}`);
    const head = el("div", "item-head");
    head.append(el("span", "mono strong", i.name), el("span", "pill", i.state));
    li.append(head, el("div", "muted", `${text(i.namespace, 63)} · ${Number(i.restarts) || 0} reinícios`));
    return li;
  });
  fill("changes", o.changes, (c) => {
    const li = el("li", `item tone-${tone(c.tone)}`);
    const head = el("div", "item-head");
    head.append(el("span", "strong", c.reason), el("span", "mono muted", c.age));
    li.append(head, el("div", "mono muted", `${text(c.namespace, 63)} ${text(c.object)} · ${Number(c.count) || 0}x`));
    return li;
  });
  const bad = (o.incidents || []).some((i) => i.tone === "bad");
  const status = document.getElementById("status");
  status.className = `status tone-${bad ? "bad" : "ok"}`;
  set("status-text", bad ? "Há incidentes" : "Sem incidentes");
  document.documentElement.dataset.rendered = "overview";
}

async function load() {
  try {
    const o = await Call.ByName(facade + "Overview");
    if (!o || o.schema !== 1) throw new Error("schema");
    render(o);
  } catch {
    document.getElementById("error").hidden = false;
    set("status-text", "erro");
    document.documentElement.dataset.rendered = "error";
  }
}

const states = new Map([["na", "não aplicável"], ["ready", "pronto"], ["unknown", "indeterminado"], ["attention", "atenção"], ["draining", "drenando"], ["broken", "quebrado"]]);
const box = { w: 178, h: 62, gapX: 60, gapY: 16, head: 30, pad: 6 };
const view = { topo: null, scene: 0, selected: "" };

function state(value) {
  return states.has(value) ? value : "unknown";
}

function int(value, lo, hi) {
  const n = Math.trunc(Number(value));
  return Number.isFinite(n) ? Math.min(Math.max(n, lo), hi) : lo;
}

function svgNode(tag, cls, attrs) {
  const svg = document.getElementById("topo-svg");
  const node = document.createElementNS(svg.namespaceURI, tag);
  if (cls) node.setAttribute("class", cls);
  for (const [k, v] of Object.entries(attrs || {})) node.setAttribute(k, String(v));
  return node;
}

function svgText(cls, x, y, content, max) {
  const t = svgNode("text", cls, { x, y });
  t.textContent = text(content, max);
  return t;
}

function sceneData() {
  const scenes = Array.isArray(view.topo?.scenes) ? view.topo.scenes.slice(0, 2) : [];
  return { scenes, s: scenes[view.scene] || scenes[0] };
}

function layout(s) {
  const cols = (Array.isArray(s.columns) ? s.columns.slice(0, 7) : []).map((c) => ({ index: int(c.index, 0, 6), label: text(c.label, 24) }));
  const slot = new Map(cols.map((c, i) => [c.index, i]));
  const nodes = (Array.isArray(s.nodes) ? s.nodes.slice(0, 200) : []).filter((n) => slot.has(int(n.column, 0, 6)) && typeof n.id === "string" && n.id.length <= 8);
  const pos = new Map();
  let rows = 1;
  for (const n of nodes) {
    const row = int(n.row, 0, 200);
    rows = Math.max(rows, row + 1);
    pos.set(n.id, { x: box.pad + slot.get(int(n.column, 0, 6)) * (box.w + box.gapX), y: box.head + row * (box.h + box.gapY), n });
  }
  const edges = (Array.isArray(s.edges) ? s.edges.slice(0, 400) : []).filter((e) => pos.has(e.from) && pos.has(e.to));
  const width = Math.max(1, cols.length) * (box.w + box.gapX) - box.gapX + 2 * box.pad;
  const height = box.head + rows * (box.h + box.gapY) + box.pad;
  return { cols, nodes, edges, pos, width, height };
}

function edgePath(a, b) {
  if (a.x === b.x) {
    const x = a.x;
    const y1 = a.y + box.h / 2;
    const y2 = b.y + box.h / 2;
    return `M ${x} ${y1} C ${x - 26} ${y1}, ${x - 26} ${y2}, ${x} ${y2}`;
  }
  const forward = a.x < b.x;
  const x1 = forward ? a.x + box.w : a.x;
  const x2 = forward ? b.x : b.x + box.w;
  const y1 = a.y + box.h / 2;
  const y2 = b.y + box.h / 2;
  const mid = (x1 + x2) / 2;
  return `M ${x1} ${y1} C ${mid} ${y1}, ${mid} ${y2}, ${x2} ${y2}`;
}

function label(n) {
  return `${text(n.kind, 24)} ${text(n.name)}`;
}

function renderDetail(g) {
  const holder = document.getElementById("topo-detail");
  const hit = g.pos.get(view.selected);
  if (!hit) {
    holder.replaceChildren(el("p", "muted", "Clique num objeto do grafo ou use Tab e Enter."));
    return;
  }
  const n = hit.n;
  const facts = el("dl", "facts");
  const add = (k, v) => facts.append(el("dt", "", k), el("dd", "", v));
  add("Estado", states.get(state(n.state)));
  add("Cobertura", n.coverage);
  if (n.conflict === true) add("Cópias", "conflitantes; nunca fica pronto");
  if (int(n.hidden, 0, 1 << 20) > 0) add("Agrupa", `${int(n.hidden, 0, 1 << 20)} objetos`);
  const rel = el("ul", "list");
  for (const e of g.edges) {
    if (e.from !== n.id && e.to !== n.id) continue;
    const other = g.pos.get(e.from === n.id ? e.to : e.from).n;
    const li = el("li", `item tone-${tone(e.tone)}`);
    li.append(el("div", "muted", e.from === n.id ? `${text(e.kind, 24)} →` : `← ${text(e.kind, 24)}`), el("div", "mono", label(other)));
    rel.append(li);
  }
  holder.replaceChildren(el("div", "detail-kind", n.kind), el("div", "detail-name", n.name), el("p", "", n.text), facts, el("h2", "", "Ligações"), rel);
}

function select(id) {
  view.selected = id;
  renderTopology();
}

function renderTopology() {
  const { scenes, s } = sceneData();
  if (!s) throw new Error("cena");
  const scenesBar = document.getElementById("topo-scenes");
  scenesBar.replaceChildren(...scenes.map((sc, i) => {
    const b = el("button", "scene", sc.label);
    b.type = "button";
    b.setAttribute("aria-pressed", String(sc === s));
    b.addEventListener("click", () => {
      view.scene = i;
      view.selected = "";
      renderTopology();
    });
    return b;
  }));
  set("topo-target", s.target);
  const st = document.getElementById("topo-status");
  st.className = `status tone-${tone(s.tone)}`;
  set("topo-status-text", s.stateLabel);
  const gaps = Array.isArray(s.gaps) ? s.gaps.slice(0, 8).map((x) => text(x)) : [];
  set("topo-cover", s.partial === true ? `parcial: ${gaps.join("; ") || "lacunas não detalhadas"}` : "cobertura completa");
  const omitted = int(s.omittedNodes, 0, 1 << 20) + int(s.omittedEdges, 0, 1 << 20);
  set("topo-omitted", omitted > 0 ? `${omitted} itens além do limite não mostrados` : "");

  const g = layout(s);
  const svg = document.getElementById("topo-svg");
  svg.setAttribute("viewBox", `0 0 ${g.width} ${g.height}`);
  svg.setAttribute("width", String(g.width));
  svg.setAttribute("height", String(g.height));
  const parts = [];
  g.cols.forEach((c, i) => parts.push(svgText("col-label", box.pad + i * (box.w + box.gapX), 16, c.label, 24)));
  for (const e of g.edges) {
    const active = view.selected !== "" && (e.from === view.selected || e.to === view.selected);
    const p = svgNode("path", `edge edge-${state(e.state)}${e.conflict === true ? " edge-conflict" : ""}${active ? " edge-active" : ""}`, { d: edgePath(g.pos.get(e.from), g.pos.get(e.to)) });
    const t = svgNode("title");
    t.textContent = `${label(g.pos.get(e.from).n)} ${text(e.kind, 24)} ${label(g.pos.get(e.to).n)}: ${states.get(state(e.state))}`;
    p.append(t);
    parts.push(p);
  }
  for (const { x, y, n } of g.pos.values()) {
    const node = svgNode("g", `node tone-${tone(n.tone)}${n.id === view.selected ? " node-selected" : ""}`, { tabindex: 0, role: "button", "aria-label": `${label(n)}: ${states.get(state(n.state))}`, "aria-pressed": String(n.id === view.selected) });
    node.append(
      svgNode("rect", "node-box", { x, y, width: box.w, height: box.h, rx: 10 }),
      svgNode("rect", "node-bar", { x, y: y + 6, width: 4, height: box.h - 12, rx: 2 }),
      svgText("node-kind", x + 14, y + 17, n.kind, 24),
      svgText("node-name", x + 14, y + 35, n.name, 20),
      svgText("node-state", x + 14, y + 53, `${states.get(state(n.state))}${n.conflict === true ? " · cópias" : ""}`, 24),
    );
    const t = svgNode("title");
    t.textContent = `${label(n)}: ${text(n.text)}`;
    node.append(t);
    node.addEventListener("click", () => select(n.id));
    node.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter" || ev.key === " ") {
        ev.preventDefault();
        select(n.id);
      }
    });
    parts.push(node);
  }
  svg.replaceChildren(...parts);
  fill("topo-links", g.edges, (e) => {
    const tr = el("tr", `tone-${tone(e.tone)}`);
    tr.append(el("th", "mono", label(g.pos.get(e.from).n)), el("td", "", e.kind), el("td", "mono", label(g.pos.get(e.to).n)), el("td", "", states.get(state(e.state))));
    tr.firstChild.scope = "row";
    return tr;
  }, 400);
  renderDetail(g);
  if (view.selected !== "") {
    const again = [...svg.querySelectorAll(".node")].find((x) => x.getAttribute("aria-pressed") === "true");
    if (again) again.focus();
  }
  document.documentElement.dataset.topology = "ready";
}

async function loadTopology() {
  try {
    const t = await Call.ByName(facade + "Topology");
    if (!t || t.schema !== 1) throw new Error("schema");
    view.topo = t;
    renderTopology();
  } catch {
    document.getElementById("topo-error").hidden = false;
    set("topo-status-text", "erro");
    document.documentElement.dataset.topology = "error";
  }
}

function show(name) {
  for (const id of ["overview", "topology"]) {
    document.getElementById(id).hidden = id !== name;
    const nav = document.getElementById(`nav-${id}`);
    nav.classList.toggle("nav-current", id === name);
    if (id === name) nav.setAttribute("aria-current", "page");
    else nav.removeAttribute("aria-current");
  }
  if (name === "topology" && view.topo === null) loadTopology();
}

for (const id of ["overview", "topology"]) {
  document.getElementById(`nav-${id}`).addEventListener("click", () => show(id));
}

load();
