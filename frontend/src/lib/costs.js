// Helpers for the Costs page (GET /costs): a month of the cluster, by who
// holds it and what it pays for.
import { range, roomOf } from './costHistory';
import { busyText, poolLabel } from './nodes';
import { workloadsFound } from './find';

// slices splits the whole month into what it pays for. Only what has an amount.
export function slices(data) {
  return [
    { id: 'used', label: 'Really used', value: data.usedPerMonth },
    { id: 'idle', label: 'Requested, not used', value: data.idlePerMonth },
    { id: 'gpuIdle', label: 'GPUs held, doing nothing', value: data.gpuIdlePerMonth },
    { id: 'unmeasured', label: 'Requested, not measured', value: data.unmeasuredPerMonth },
    { id: 'free', label: 'Free room on nodes', value: data.freePerMonth },
    { id: 'orphan', label: 'Volumes no pod uses', value: data.unusedVolumesPerMonth },
    { id: 'balancer', label: 'Load balancers', value: data.loadBalancersPerMonth },
    { id: 'internet', label: 'Internet traffic of routes', value: data.internetPerMonth },
    { id: 'unsplit', label: 'Not split', value: data.unsplitPerMonth },
  ].filter((s) => s.value > 0);
}

export const totalOf = (ns) => ns.costPerMonth + ns.unusedVolumesPerMonth + (ns.loadBalancersPerMonth || 0) + (ns.internetPerMonth || 0);

// notUsed is what is held and not used, GPUs that did nothing included.
export const notUsed = (c) => c.idlePerMonth + (c.gpuIdlePerMonth || 0);

// PARTS is what a tile is filled with, from the bottom up.
export const PARTS = ['used', 'idle', 'gpuIdle', 'unmeasured', 'held', 'balancer', 'internet', 'orphan', 'free'];

const parts = (c) => ({ used: c.usedPerMonth, idle: c.idlePerMonth, gpuIdle: c.gpuIdlePerMonth, unmeasured: c.unmeasuredPerMonth, held: c.heldPerMonth });

// sharedStarts is, by name, the start that another name has too, up to a dash:
// "team-" of team-red and team-blue. Cut at the end they would all read "team-…".
export function sharedStarts(names) {
  const sorted = [...new Set(names)].sort();
  const common = (a, b = '') => {
    let i = 0;
    while (i < a.length && a[i] === b[i]) i++;
    return a.slice(0, i);
  };
  const out = {};
  sorted.forEach((name, i) => {
    // Next to each other in order are those that share the most.
    const next = sorted[i + 1] || '';
    if (next.startsWith(`${name}-`)) return; // the others are named after it
    const [a, b] = [common(name, sorted[i - 1]), common(name, next)];
    const start = (a.length > b.length ? a : b).replace(/[^-]*$/, '');
    if (start.length > 3) out[name] = start;
  });
  return out;
}

// tilesOf is what the map draws: every namespace and the free room of every
// NodePool, or the workloads of one namespace. short is what a small box has
// room for: whose free room it is matters more than the words "free room".
export function tilesOf(data, namespace) {
  const ns = namespace && data.namespaces.find((n) => n.name === namespace);
  const tiles = ns
    ? [
      ...ns.workloads.map((w) => ({ id: `w/${w.name}`, label: w.name, value: w.costPerMonth, ...parts(w) })),
      { id: 'orphan', kind: 'orphan', label: 'Volumes no pod uses', value: ns.unusedVolumesPerMonth },
      { id: 'balancer', kind: 'balancer', label: 'Load balancers', value: ns.loadBalancersPerMonth },
      { id: 'internet', kind: 'internet', label: 'Internet traffic', value: ns.internetPerMonth },
    ]
    : [
      ...data.namespaces.map((n) => ({ id: `ns/${n.name}`, namespace: n.name, label: n.name || 'No namespace', value: totalOf(n), ...parts(n), orphan: n.unusedVolumesPerMonth, balancer: n.loadBalancersPerMonth, internet: n.internetPerMonth })),
      ...data.freeRoom.map((p) => ({ id: `free/${poolLabel(p, '')}`, kind: 'free', short: p.label ? '' : p.nodePool || p.nodeGroup || 'no NodePool', label: p.label || `Free room, ${p.nodePool || (p.nodeGroup ? `node group ${p.nodeGroup}` : 'nodes without a NodePool')}`, value: p.costPerMonth })),
    ];
  const shown = tiles.filter((t) => t.value > 0).sort((a, b) => b.value - a.value);
  const starts = sharedStarts(shown.filter((t) => !t.kind).map((t) => t.label));
  return shown.map((t) => (!t.kind && starts[t.label] ? { ...t, start: starts[t.label] } : t));
}

// foldSmall puts what is too small to name in one tile, with those it is made
// of: a phone has room for a dozen boxes, and a cluster has a hundred.
export function foldSmall(tiles, most) {
  if (tiles.length <= most) return tiles;
  const small = tiles.slice(most - 1);
  const rest = { id: 'rest', label: `${small.length} smaller ones`, small, value: 0 };
  small.forEach((t) => {
    rest.value += t.value;
    if (t.kind) rest[t.kind] = (rest[t.kind] || 0) + t.value;
    else PARTS.forEach((id) => { rest[id] = (rest[id] || 0) + (t[id] || 0); });
  });
  return [...tiles.slice(0, most - 1), rest];
}

const worst = (row, side) => {
  const sum = row.reduce((a, t) => a + t.area, 0);
  return Math.max(...row.map((t) => Math.max((side * side * t.area) / (sum * sum), (sum * sum) / (side * side * t.area))));
};

// treemap lays the tiles (largest first) out in a width × height box, each as
// large as its value and as square as it goes (Bruls, Huizing and Van Wijk).
export function treemap(tiles, width, height) {
  const sum = tiles.reduce((a, t) => a + t.value, 0);
  if (!(sum > 0) || !(width > 0) || !(height > 0)) return [];
  const rest = tiles.map((t) => ({ ...t, area: (t.value / sum) * width * height }));
  const out = [];
  let box = { x: 0, y: 0, w: width, h: height };
  while (rest.length > 0) {
    const { x, y, w, h } = box;
    const side = Math.min(w, h);
    const row = [rest.shift()];
    while (rest.length > 0 && worst([...row, rest[0]], side) <= worst(row, side)) row.push(rest.shift());
    const thick = row.reduce((sofar, t) => sofar + t.area, 0) / side;
    let at = 0;
    for (const { area, ...t } of row) {
      const long = area / thick;
      out.push(w >= h ? { ...t, x, y: y + at, w: thick, h: long } : { ...t, x: x + at, y, w: long, h: thick });
      at += long;
    }
    box = w >= h ? { x: x + thick, y, w: w - thick, h } : { x, y: y + thick, w, h: h - thick };
  }
  return out;
}

const MOST_BOXES = 60;
const LEAST_BOXES = 4;
// A name is wide and low, so boxes of about this many times their height carry
// more names than square ones.
const WIDE = 2;

// wideMap is the treemap of a map that much higher, pressed flat.
const wideMap = (tiles, width, height) => treemap(tiles, width, height * WIDE).map((t) => ({ ...t, y: t.y / WIDE, h: t.h / WIDE }));

// readableMap is the treemap with as many boxes as can carry their name; the
// smaller ones share one.
export function readableMap(tiles, width, height, named) {
  for (let most = Math.min(tiles.length, MOST_BOXES); ; most -= 1) {
    const boxes = wideMap(foldSmall(tiles, most), width, height);
    if (most <= LEAST_BOXES || boxes.every(named)) return boxes;
  }
}

// From this part of the map on, a namespace is drawn as its workloads: one box
// for most of the money says nothing.
export const MOST_OF_IT = 0.6;

// largestOpen is the namespace that the map draws as its workloads, null when
// there is none so large or it has nothing to split.
export function largestOpen(data, tiles) {
  const [first] = tiles;
  const all = tiles.reduce((sum, t) => sum + t.value, 0);
  if (!first?.namespace || first.value < all * MOST_OF_IT) return null;
  const parts = tilesOf(data, first.namespace);
  return parts.length > 1 ? { tile: first, parts, share: first.value / all } : null;
}

// mapBoxes is the map: the boxes of readableMap, with the workloads of the
// largest namespace in the place of its box when that is most of the map.
export function mapBoxes(data, tiles, width, height, named) {
  const boxes = readableMap(tiles, width, height, named);
  const large = largestOpen(data, tiles);
  return boxes.flatMap((b) => {
    if (b.id !== large?.tile.id) return [b];
    return readableMap(large.parts, b.w, b.h, named).map(({ small, ...t }) => ({ ...t, id: `${b.id}/${t.id}`, x: b.x + t.x, y: b.y + t.y, namespace: b.namespace, within: b.namespace }));
  });
}

export const SORTS = [
  { id: 'cost', label: 'Costs the most' },
  { id: 'idle', label: 'Most requested and not used' },
  { id: 'room', label: 'Most to free' },
];

// workloadRows is every workload, of one namespace or all, that has a cost and
// matches the text.
export function workloadRows(data, { namespace = '', text = '', sort = 'cost' } = {}) {
  const by = { idle: notUsed, room: (w) => w.roomPerMonth || 0 }[sort] || ((w) => w.costPerMonth);
  const all = data.namespaces
    .filter((n) => !namespace || n.name === namespace)
    .flatMap((n) => n.workloads.map((w) => ({ ...w, namespace: n.name })));
  return workloadsFound(all, text)
    .filter((w) => by(w) > 0)
    .sort((a, b) => by(b) - by(a) || `${a.namespace}/${a.name}`.localeCompare(`${b.namespace}/${b.name}`));
}

// recordedCosts is who held what the last days really cost, in the shape of
// /costs, for the map. null when the cluster of now says it well enough. What
// has no known use is unmeasured, or only held when none of it has.
export function recordedCosts({ recorded: r }) {
  if (!r?.holders?.length) return null;
  const byName = new Map();
  const freeRoom = [];
  const knowsUse = r.holders.some((h) => h.measuredPerMonth > 0);
  const splitOf = ({ costPerMonth, usedPerMonth = 0, measuredPerMonth = 0 }) => (knowsUse
    ? { costPerMonth, usedPerMonth, idlePerMonth: Math.max(measuredPerMonth - usedPerMonth, 0), unmeasuredPerMonth: Math.max(costPerMonth - measuredPerMonth, 0) }
    : { costPerMonth, heldPerMonth: costPerMonth });
  r.holders.forEach((h) => {
    if (h.kind === 'free') freeRoom.push({ ...roomOf(h.name), costPerMonth: h.costPerMonth });
    else if (h.kind === 'unsplit') freeRoom.push({ nodePool: '', label: 'Nodes of unknown size', costPerMonth: h.costPerMonth });
    else {
      const name = h.namespace || '';
      const ns = byName.get(name) || { name, workloads: [], costPerMonth: 0, unusedVolumes: 0, unusedVolumesPerMonth: 0, loadBalancersPerMonth: 0, internetPerMonth: 0 };
      if (h.kind === 'volumes') ns.unusedVolumesPerMonth += h.costPerMonth;
      else if (h.kind === 'balancers') ns.loadBalancersPerMonth += h.costPerMonth;
      else if (h.kind === 'internet') ns.internetPerMonth += h.costPerMonth;
      else {
        const split = splitOf(h);
        ns.workloads.push({ name: h.name, ...split });
        Object.entries(split).forEach(([k, v]) => {
          ns[k] = (ns[k] || 0) + v;
        });
      }
      byName.set(name, ns);
    }
  });
  return { costPerMonth: r.costPerMonth, knowsUse, namespaces: [...byName.values()], freeRoom };
}

const BALANCERS = { network: 'Network Load Balancer', application: 'Application Load Balancer', classic: 'Classic Load Balancer' };

// balancersOf is the load balancers with a price, of one namespace or all, the
// most expensive first.
export const balancersOf = (data, namespace) => (data.loadBalancers || [])
  .filter((b) => b.costPerMonth > 0 && (!namespace || b.namespace === namespace))
  .map((b) => ({ ...b, what: `${BALANCERS[b.type] || b.type}${b.sharedBy > 1 ? `, shared by ${b.sharedBy} Ingresses` : ''}${b.empty ? ', no pod behind it' : ''}` }))
  .sort((a, b) => b.costPerMonth - a.costPerMonth || a.name.localeCompare(b.name));

// countedText is what the amount in the title is for.
export function countedText(data, real) {
  const balancers = real ? (real.holders || []).some((h) => h.kind === 'balancers') : data.loadBalancersPerMonth > 0;
  if (!(data.storagePerMonth > 0)) return balancers ? 'nodes and load balancers' : 'nodes only';
  return balancers ? 'nodes, volumes and load balancers' : 'nodes and volumes';
}

// comparable is the month of now without what the recorded days do not have yet.
function comparable({ costPerMonth, recorded: r, loadBalancersPerMonth = 0, internetPerMonth = 0 }) {
  const { balancers, internet } = r?.leftOut || {};
  return costPerMonth - (balancers ? loadBalancersPerMonth : 0) - (internet ? internetPerMonth : 0);
}

// leftOutNote says what is not in the amount of the recorded days, and which of
// them were not recorded.
function leftOutNote({ leftOut = {}, filled = 0 }) {
  const before = filled > 0 ? ` ${filled === 1 ? 'One of those days was' : `${filled} of those days were`} before this was installed, and worked out from Prometheus.` : '';
  const from = leftOut.balancers || leftOut.internet;
  if (!from) return before;
  const what = [leftOut.balancers && 'load balancers', leftOut.internet && 'internet traffic'].filter(Boolean).join(' and ');
  return `${before} Without ${what}, recorded since ${range({ from, to: from })}.`;
}

// realMonth is the recorded days when the cluster of now is so far from them
// that its cost would mislead: at night without the GPU nodes, or by day with
// them. Then they come first on every page. null otherwise.
const FAR_FROM_NOW = 0.25;
export function realMonth(data) {
  const { recorded: r } = data;
  return r?.costPerMonth > 0 && Math.abs(r.costPerMonth - comparable(data)) >= FAR_FROM_NOW * r.costPerMonth ? r : null;
}

// ranText is when that was: "on Jan 1".
export const ranText = (r) => `${r.from === r.to ? 'on' : 'from'} ${range(r)}`;

// The same as minPaceShare in the backend.
const MIN_PACE_SHARE = 0.05;

// atPace is the month with the GPU nodes at the hours they ran in a week.
const atPace = ({ costPerMonth, gpuPace: g }) => costPerMonth - g.nowPerMonth + g.costPerMonth;

// ranNote goes with the amount of realMonth. Of less than a week it says what
// the hours of the GPU nodes make of it, which are known for a whole one.
export function ranNote(data, money) {
  const { recorded: r, gpuPace: g } = data;
  const start = `With the nodes that came and went.${leftOutNote(r)}`;
  if (r.days >= 7) return start;
  if (!g || Math.abs(atPace(data) - r.costPerMonth) < r.costPerMonth * MIN_PACE_SHARE) return `${start} That is less than a whole week.`;
  return `${start} That is less than a whole week: with the GPU nodes at their hours of the last ${g.days} days it is about ${money(atPace(data))}.`;
}

// nowNote goes with the bar when realMonth comes first: the bar is of now.
export function nowNote(data, money) {
  const { gpu, gpuPace } = data;
  const start = `If the nodes of now ran all month, it would be ${money(data.costPerMonth)}`;
  if (gpu?.nodes > 0) return `${start}, ${money(gpu.costPerMonth)} of it for ${gpu.nodes === 1 ? '1 GPU node' : `${gpu.nodes} GPU nodes`}.${gpuWork(gpu)}`;
  return `${start}${gpuPace ? ', without a GPU node' : ''}.`;
}

// holderCosts is what each workload cost on those days, by namespace/name.
export const holderCosts = (r) => Object.fromEntries((r?.holders || []).filter((h) => h.kind === 'workload').map((h) => [`${h.namespace || ''}/${h.name}`, h.costPerMonth]));

// outOf100 says what part of the month is really used, null when too little of
// what is held is measured to say.
export function outOf100(data) {
  const held = data.usedPerMonth + notUsed(data) + data.unmeasuredPerMonth;
  if (!(data.costPerMonth > 0) || held <= 0 || data.unmeasuredPerMonth + data.unsplitPerMonth > data.costPerMonth * 0.1) return null;
  return Math.round((data.usedPerMonth / data.costPerMonth) * 100);
}

export function percent(value, total) {
  const p = total > 0 ? (value / total) * 100 : 0;
  return p > 0 && p < 1 ? '<1%' : `${Math.round(p)}%`;
}

// spotGuessNote says how far off the month can be when Spot prices are guessed.
export function spotGuessNote({ spotGuess: g }, money) {
  if (!g) return '';
  const one = g.nodes === 1;
  return `Likely between ${money(g.lowPerMonth)} and ${money(g.highPerMonth)}: the market price of ${one ? '1 Spot node' : `${g.nodes} Spot nodes`} is not known. ${one ? 'It counts' : 'They count'} as ${g.sharePercent}% of the on-demand price, and most types cost ${g.lowPercent}% to ${g.highPercent}%.${g.marketOff ? ' Set SPOT_MARKET_URL to count current prices.' : ''}`;
}

// paceNotes says when the month at its current size is not what the cluster
// really costs, because nodes come and go.
export function paceNotes(data, money) {
  if (realMonth(data)) return []; // ranNote and nowNote say it
  const notes = [];
  const { recorded: r, newNodes, newNodesPerMonth, gpuPace: g } = data;
  const least = data.costPerMonth * MIN_PACE_SHARE;
  // The hours of a week of the GPU nodes say more than fewer days of all.
  if (r && (!g || r.days >= 7) && Math.abs(r.costPerMonth - comparable(data)) >= least) {
    notes.push(`It really ran at ${money(r.costPerMonth)} a month ${ranText(r)}, with the nodes that came and went.${leftOutNote(r)}${r.days < 7 ? ' That is less than a whole week.' : ''}`);
  }
  if (r?.days >= 7) return notes;
  if (g) {
    const total = money(atPace(data));
    notes.push(g.nowPerMonth > 0
      ? `Closer to ${total} a month: at the hours they ran in the last ${g.days} days, the GPU nodes cost ${money(g.costPerMonth)}, not ${money(g.nowPerMonth)}.`
      : `No GPU node runs now, so none is counted. At the hours they ran in the last ${g.days} days they cost ${money(g.costPerMonth)} a month, about ${total} in all.`);
  }
  if (newNodesPerMonth - (g?.newPerMonth || 0) >= least) {
    const one = newNodes === 1;
    notes.push(`${money(newNodesPerMonth)} of it is for ${one ? '1 node' : `${newNodes} nodes`} started in the last 24 hours, counted as if running all month. It costs less if ${one ? 'it does' : 'they do'} not.`);
  }
  return notes;
}

function gpuWork(g) {
  if (g.busyPercent == null) return '';
  const part = g.measuredNodes < g.nodes ? ` Measured on ${g.measuredNodes} of the ${g.nodes}.` : '';
  return ` The GPUs worked ${busyText(g.busyPercent)} of the time in the last 24 hours.${part}`;
}

// gpuNote says what the GPU nodes cost and how much their GPUs work. Empty
// when that is not measured.
export function gpuNote(data, money) {
  const g = data.gpu;
  if (g?.busyPercent == null) return '';
  const nodes = g.nodes === 1 ? '1 GPU node' : `${g.nodes} GPU nodes`;
  return `${money(g.costPerMonth)} of it is for ${nodes}.${gpuWork(g)}`;
}

// restText names what the cluster costs besides what workloads hold.
export function restText(data) {
  const rest = ['free room on nodes', 'volumes no pod uses'];
  if (data.loadBalancersPerMonth > 0) rest.push('load balancers');
  if (data.internetPerMonth > 0) rest.push('internet traffic');
  return `${rest.slice(0, -1).join(', ')} and ${rest[rest.length - 1]}`;
}
