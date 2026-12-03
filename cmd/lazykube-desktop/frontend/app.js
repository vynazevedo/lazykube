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

function fill(id, items, build) {
  const node = document.getElementById(id);
  if (!node) return;
  node.replaceChildren(...(Array.isArray(items) ? items.slice(0, 20) : []).map(build));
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

load();
