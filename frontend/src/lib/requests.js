// Helpers for the Requests page (GET /requests): what workloads request next
// to what they used, and what would fit.

export const VIEWS = [
  { id: 'lower', label: 'Request too much', test: (w) => w.lower },
  { id: 'raise', label: 'Request too little', test: (w) => w.raise },
];

export const workloadKey = (w) => `${w.namespace}/${w.type}/${w.name}`;

export function rowsOf(workloads, view, text = '') {
  const t = text.trim().toLowerCase();
  const { test } = VIEWS.find((v) => v.id === view) || VIEWS[0];
  const rows = workloads.filter((w) => test(w) && (!t || `${w.namespace}/${w.name}`.toLowerCase().includes(t)));
  if (view !== 'raise') return rows; // the backend's order: most room first
  return rows.sort((a, b) => shortfall(b) - shortfall(a) || workloadKey(a).localeCompare(workloadKey(b)));
}

// shortfall is the memory a workload uses beyond its requests, over its pods.
export function shortfall(w) {
  return w.pods * w.containers.reduce((sum, c) => sum + Math.max(c.memory.used - c.memory.request, 0), 0);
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

// spareText warns when nodes look spare only because requests are too low.
export function spareText(data) {
  const now = data.spareNow.nodes;
  const fit = data.spareAfter.nodes;
  if (fit >= now) return '';
  return `By what pods request today, ${nodes(now)} could go. With requests that fit what they used, ${fit === 0 ? 'none' : `only ${fit}`} could: raise the ones that are too low before you make the cluster smaller.`;
}
