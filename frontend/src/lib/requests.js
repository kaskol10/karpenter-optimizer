import { findsWorkload, finder } from './find';

// Helpers for the Requests page (GET /requests): what workloads request next
// to what they used, and what would fit.

export const VIEWS = [
  { id: 'lower', label: 'Request too much', test: (w) => w.lower },
  { id: 'raise', label: 'Request too little', test: (w) => w.raise },
];

export const workloadKey = (w) => `${w.namespace}/${w.type}/${w.name}`;

export function rowsOf(workloads, view, text = '') {
  const found = finder(text);
  const { test } = VIEWS.find((v) => v.id === view) || VIEWS[0];
  const rows = workloads.filter((w) => test(w) && findsWorkload(found, w));
  if (view !== 'raise') return rows; // the backend's order: most room first
  return rows.sort((a, b) => urgency(b) - urgency(a) || workloadKey(a).localeCompare(workloadKey(b)));
}

// shortfall is the memory a workload uses beyond its requests, over its pods.
export function shortfall(w) {
  return w.pods * w.containers.reduce((sum, c) => sum + Math.max(c.memory.used - c.memory.request, 0), 0);
}

// A limit that was too low comes before any request that is.
const urgency = (w) => shortfall(w) + (w.containers.some((c) => c.oomKilled && c.memory.limit > 0) ? 1e6 : 0);

const alike = (w) => JSON.stringify([w.name, w.type, w.containers.map((c) => [c.name, c.cpu.request, c.cpu.limit, c.memory.request, c.memory.limit])]);
const total = (list, of) => list.reduce((sum, w) => sum + of(w), 0);
const most = (list, i, resource) => {
  const fits = list.map((w) => w.containers[i][resource]);
  return { ...fits[0], used: Math.max(...fits.map((f) => f.used)), suggested: Math.max(...fits.map((f) => f.suggested)) };
};

// togetherOf makes one row of the same workload in several namespaces, when it
// has the same requests in each: mostly one chart, so one change. What it
// suggests fits the one that uses the most. each is the rows it stands for.
export function togetherOf(rows, view) {
  const groups = new Map();
  rows.forEach((w) => groups.set(alike(w), [...(groups.get(alike(w)) || []), w]));
  const out = [...groups.values()].map((each) => (each.length === 1 ? each[0] : {
    ...each[0],
    each,
    namespace: '*',
    pods: total(each, (w) => w.pods),
    days: Math.min(...each.map((w) => w.days)),
    roomPerMonth: total(each, (w) => w.roomPerMonth),
    containers: each[0].containers.map((c, i) => ({ ...c, cpu: most(each, i, 'cpu'), memory: most(each, i, 'memory'), oomKilled: each.some((w) => w.containers[i].oomKilled), nearLimit: each.some((w) => w.containers[i].nearLimit) })),
  }));
  const size = view === 'raise' ? (w) => total(w.each || [w], urgency) : (w) => w.roomPerMonth;
  return out.sort((a, b) => size(b) - size(a)); // stable: the order of the rows for the same size
}

// limitNote says when a memory limit is too low, or nearly: use cannot go above
// it, so the use says little about the need.
export function limitNote(c) {
  const { limit, used } = c.memory;
  if (c.oomKilled && limit > 0) return `It was stopped for lack of memory, with a limit of ${memoryText(limit)}. Use cannot go above the limit, so what it needs is not known: raise the limit in steps until the use settles. If it keeps growing, it is a leak.`;
  if (c.oomKilled) return 'It was stopped for lack of memory without a limit: the node was full. Less memory is not suggested.';
  if (c.nearLimit) return `It used ${memoryText(used)} of its limit of ${memoryText(limit)}, and is stopped if it needs more. Part of that can be file cache, which is given back first.`;
  return '';
}

const trim = (n, digits) => String(Number(n.toFixed(digits)));

// Quantities as Kubernetes writes them.
export const cpuQuantity = (cores) => (cores >= 1 && Number.isInteger(Math.round(cores * 1000) / 1000) ? String(Math.round(cores)) : `${Math.round(cores * 1000)}m`);
export const memoryQuantity = (gib) => (gib >= 1 && Number.isInteger(gib) ? `${gib}Gi` : `${Math.ceil(gib * 1024 - 1e-6)}Mi`);

export const cpuText = (cores) => (cores >= 1 ? `${trim(cores, 1)} ${trim(cores, 1) === '1' ? 'core' : 'cores'}` : `${cores > 0 ? Math.max(1, Math.round(cores * 1000)) : 0}m`);
export const memoryText = (gib) => (gib >= 1 ? `${trim(gib, 1)} GiB` : `${gib > 0 ? Math.max(1, Math.round(gib * 1024)) : 0} MiB`);

export const changed = (r) => r.suggested !== r.request;

// requestsYaml is the resources of the containers that change, to paste in the
// manifest or the chart values.
export function requestsYaml(w) {
  return w.containers
    .filter((c) => changed(c.cpu) || changed(c.memory))
    .map((c) => [
      `- name: ${c.name}`,
      '  resources:',
      '    requests:',
      c.cpu.suggested > 0 && `      cpu: ${cpuQuantity(c.cpu.suggested)}`,
      c.memory.suggested > 0 && `      memory: ${memoryQuantity(c.memory.suggested)}`,
    ].filter(Boolean).join('\n'))
    .join('\n');
}

// gauge places the parts of a resource on a track, in percent of the largest.
export function gauge(r) {
  const top = Math.max(r.request, r.used, r.suggested);
  const at = (v) => (top > 0 ? (v / top) * 100 : 0);
  return { request: at(r.request), used: at(r.used), suggested: at(r.suggested) };
}

const nodes = (n) => `${n} ${n === 1 ? 'node' : 'nodes'}`;

// headline says what the suggested requests would change, in one sentence.
export function headline(data, money) {
  const more = data.spareAfter.nodes - data.spareNow.nodes;
  if (more > 0) {
    const cost = data.spareAfter.costPerMonth - data.spareNow.costPerMonth;
    return `Requests that fit could free ${nodes(more)}${cost > 0 ? `, ${money(cost)} a month` : ''}`;
  }
  if (more < 0) return `${nodes(data.spareNow.nodes)} ${data.spareNow.nodes === 1 ? 'looks' : 'look'} spare, but some pods use more than they request`;
  const lower = data.workloads.filter((w) => w.lower).length;
  if (lower > 0) return `${lower} ${lower === 1 ? 'workload requests' : 'workloads request'} much more than ${lower === 1 ? 'it uses' : 'they use'}`;
  return data.workloads.length > 0 ? 'Some workloads use more than they request' : 'Requests fit what the workloads use';
}

const sum = (s) => [s.cpu >= 0.005 && `${cpuText(s.cpu)}${s.cpu < 1 ? ' of CPU' : ''}`, s.memory >= 1 / 1024 && memoryText(s.memory)].filter(Boolean).join(' and ');

// sidesText says what all suggestions together take and give. The difference
// alone hides that some need what others give back.
export function sidesText({ less, more }) {
  const down = less && sum(less);
  const up = more && sum(more);
  if (!down && !up) return '';
  if (!up) return `With every change below, pods would request ${down} less.`;
  if (!down) return `With every change below, pods would request ${up} more.`;
  return `With every change below, containers that request too much would give back ${down}, and those that request too little would take ${up} more.`;
}

// billText says so when all of that saves nothing.
export function billText(data) {
  const lower = data.workloads.some((w) => w.lower);
  if (!lower || !(data.nodes > 0) || data.poolsPending || data.pools?.length > 0 || data.spareAfter.nodes !== data.spareNow.nodes) return '';
  return 'That would not lower the bill now: no node could go because of it. It makes room where there is too little, so that fewer pods are slowed down or evicted when a node is full.';
}

// spareText warns when nodes look spare only because requests are too low.
export function spareText(data) {
  const now = data.spareNow.nodes;
  const fit = data.spareAfter.nodes;
  if (fit >= now) return '';
  return `By what pods request today, ${nodes(now)} could go. With requests that fit what they used, ${fit === 0 ? 'none' : `only ${fit}`} could: raise the ones that are too low before you make the cluster smaller.`;
}
