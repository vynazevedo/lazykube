export const box = { w: 168, h: 60, gapX: 56, gapY: 24, head: 40, padX: 34, padY: 8, minScale: 0.8 };

const laneOffsets = [0, 5, -5, 10, -10, 15, -15, 20, -20];

function int(value, lo, hi) {
  const n = Math.trunc(Number(value));
  return Number.isFinite(n) ? Math.min(Math.max(n, lo), hi) : lo;
}

export function slotX(slot) {
  return box.padX + slot * (box.w + box.gapX);
}

export function rowY(row) {
  return box.head + row * (box.h + box.gapY);
}

function laneY(k) {
  return box.head + k * (box.h + box.gapY) - box.gapY / 2;
}

function lanes() {
  const used = new Map();
  return (key, limit) => {
    const n = used.get(key) || 0;
    used.set(key, n + 1);
    const off = laneOffsets[n % laneOffsets.length];
    return Math.max(-limit, Math.min(limit, off));
  };
}

function corridorRow(y1, y2, rows) {
  let best = 0;
  let cost = Infinity;
  for (let k = 0; k <= rows; k++) {
    const y = laneY(k);
    const c = Math.abs(y - y1) + Math.abs(y - y2);
    if (c < cost) {
      cost = c;
      best = k;
    }
  }
  return laneY(best);
}

export function route(a, b, rows, lane) {
  const vLimit = box.gapX / 2 - 4;
  const hLimit = box.gapY / 2 - 3;
  const y1 = a.y + box.h / 2;
  const y2 = b.y + box.h / 2;
  if (a.slot === b.slot) {
    const c = a.x - (a.slot === 0 ? box.padX : box.gapX) / 2 + lane(`v${a.slot - 1}`, a.slot === 0 ? box.padX / 2 - 4 : vLimit);
    return [[a.x, y1], [c, y1], [c, y2], [b.x, y2]];
  }
  if (b.slot > a.slot) {
    const x1 = a.x + box.w;
    const c1 = x1 + box.gapX / 2 + lane(`v${a.slot}`, vLimit);
    if (b.slot === a.slot + 1) return [[x1, y1], [c1, y1], [c1, y2], [b.x, y2]];
    const hy = corridorRow(y1, y2, rows) + lane(`h${corridorRow(y1, y2, rows)}`, hLimit);
    const c2 = b.x - box.gapX / 2 + lane(`v${b.slot - 1}`, vLimit);
    return [[x1, y1], [c1, y1], [c1, hy], [c2, hy], [c2, y2], [b.x, y2]];
  }
  const x1 = a.x;
  const x2 = b.x + box.w;
  const c1 = x1 - box.gapX / 2 + lane(`v${a.slot - 1}`, vLimit);
  if (b.slot === a.slot - 1) return [[x1, y1], [c1, y1], [c1, y2], [x2, y2]];
  const hy = corridorRow(y1, y2, rows) + lane(`h${corridorRow(y1, y2, rows)}`, hLimit);
  const c2 = x2 + box.gapX / 2 + lane(`v${b.slot}`, vLimit);
  return [[x1, y1], [c1, y1], [c1, hy], [c2, hy], [c2, y2], [x2, y2]];
}

export function pathOf(points) {
  let d = `M ${points[0][0]} ${points[0][1]}`;
  for (let i = 1; i < points.length - 1; i++) {
    const [px, py] = points[i - 1];
    const [cx, cy] = points[i];
    const [nx, ny] = points[i + 1];
    const r = Math.min(6, Math.hypot(cx - px, cy - py) / 2, Math.hypot(nx - cx, ny - cy) / 2);
    const inX = cx - Math.sign(cx - px) * r;
    const inY = cy - Math.sign(cy - py) * r;
    const outX = cx + Math.sign(nx - cx) * r;
    const outY = cy + Math.sign(ny - cy) * r;
    d += ` L ${inX} ${inY} Q ${cx} ${cy} ${outX} ${outY}`;
  }
  const last = points[points.length - 1];
  return `${d} L ${last[0]} ${last[1]}`;
}

export function layout(scene) {
  const cols = (Array.isArray(scene.columns) ? scene.columns.slice(0, 7) : []).map((c) => ({ index: int(c.index, 0, 6), label: String(c.label ?? "") }));
  const slot = new Map(cols.map((c, i) => [c.index, i]));
  const nodes = (Array.isArray(scene.nodes) ? scene.nodes.slice(0, 200) : []).filter((n) => slot.has(int(n.column, 0, 6)) && typeof n.id === "string" && n.id.length <= 8);
  const pos = new Map();
  let rows = 1;
  for (const n of nodes) {
    const row = int(n.row, 0, 200);
    rows = Math.max(rows, row + 1);
    const s = slot.get(int(n.column, 0, 6));
    pos.set(n.id, { x: slotX(s), y: rowY(row), slot: s, n });
  }
  const lane = lanes();
  const edges = (Array.isArray(scene.edges) ? scene.edges.slice(0, 400) : [])
    .filter((e) => pos.has(e.from) && pos.has(e.to) && e.from !== e.to)
    .map((e) => ({ e, points: route(pos.get(e.from), pos.get(e.to), rows, lane) }));
  const width = 2 * box.padX + Math.max(1, cols.length) * (box.w + box.gapX) - box.gapX;
  const height = box.head + rows * (box.h + box.gapY) + box.padY;
  return { cols, nodes, edges, pos, rows, width, height };
}

export function fitScale(natural, available) {
  if (!(natural > 0) || !(available > 0)) return 1;
  return Math.max(box.minScale, Math.min(1, available / natural));
}
