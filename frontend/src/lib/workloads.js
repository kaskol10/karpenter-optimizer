import { findsWorkload, finder } from './find';

// Helpers for the Workloads page: every workload of GET /costs, with what it
// requests, really uses and costs.

export const TYPES = [
  { id: 'all', label: 'All' },
  { id: 'deployment', label: 'Deployments' },
  { id: 'statefulset', label: 'StatefulSets' },
  { id: 'daemonset', label: 'DaemonSets' },
  { id: 'job', label: 'Jobs' },
  { id: 'other', label: 'Other' },
];
const NAMES = { deployment: 'Deployment', statefulset: 'StatefulSet', daemonset: 'DaemonSet', job: 'Job' };

export const typeName = (type) => NAMES[type] || '';
const typeId = (type) => (NAMES[type] ? type : 'other');

export const SORTS = [
  { value: 'cost', label: 'Costs the most', by: (w) => w.costPerMonth },
  { value: 'room', label: 'Most to free', by: (w) => w.roomPerMonth || 0 },
  { value: 'footprint', label: 'Largest footprint', by: (w) => w.kgPerMonth || 0 },
  { value: 'cpu', label: 'Uses the most CPU', by: (w) => w.cpuUsed },
  { value: 'memory', label: 'Uses the most memory', by: (w) => w.memoryUsed },
  { value: 'volumes', label: 'Largest volumes', by: (w) => w.volumeGiB || 0 },
  { value: 'pods', label: 'Most pods', by: (w) => w.pods },
];

export const allWorkloads = (data) => data.namespaces.flatMap((n) => n.workloads.map((w) => ({ ...w, namespace: n.name })));

const key = (w) => `${w.namespace}/${w.name}`;

// withFootprint adds the estimated kilograms of CO₂e a month to each workload
// (/footprint/workloads). Those on nodes without an estimate get none.
export function withFootprint(workloads, footprint) {
  if (!footprint) return workloads;
  const kg = new Map(footprint.workloads.map((w) => [key(w), w.kgPerMonth]));
  return workloads.map((w) => ({ ...w, kgPerMonth: kg.get(key(w)) || 0 }));
}

// withRecorded puts what each workload really cost on the recorded days (costs
// by namespace/name) in the place of its cost now, which stays as nowPerMonth.
// One that was not there then cost nothing.
export function withRecorded(workloads, costs) {
  return workloads.map((w) => ({ ...w, costPerMonth: costs[key(w)] || 0, nowPerMonth: w.costPerMonth }));
}

// isIdle is a workload that only its volumes cost something for: no pod of it is
// on a node.
export const isIdle = (w) => w.pods === 0;

// idleText says what those cost, together.
export function idleText(workloads, money) {
  const idle = workloads.filter(isIdle);
  const cost = idle.reduce((sum, w) => sum + w.costPerMonth, 0);
  if (cost <= 0) return '';
  return idle.length === 1
    ? `1 workload has no pod on a node and still costs ${money(cost)} a month: its volumes are paid for all the same.`
    : `${idle.length} workloads have no pod on a node and still cost ${money(cost)} a month: their volumes are paid for all the same.`;
}

export function rowsOf(workloads, { type = 'all', text = '', sort = 'cost', show = 'all' } = {}) {
  const found = finder(text);
  const { by } = SORTS.find((s) => s.value === sort) || SORTS[0];
  return workloads
    .filter((w) => (show === 'all' || (show === 'quiet' ? w.quiet : isIdle(w))) && (type === 'all' || typeId(w.type) === type) && findsWorkload(found, w))
    .sort((a, b) => by(b) - by(a) || key(a).localeCompare(key(b)));
}

// quietText is what a workload that hardly gets any traffic received.
export function quietText(w) {
  if (!w.quiet) return '';
  const { mbPerDay: mb, days } = w.quiet;
  return `Hardly any traffic: ${mb < 1 ? 'under 1' : `at most ${Math.ceil(mb)}`} MB a day in ${days} days`;
}

// keepsText is the nodes that are there for this workload alone.
export function keepsText(w, money) {
  if (!w.keeps) return '';
  const { nodes, costPerMonth } = w.keeps;
  return `Keeps ${nodes === 1 ? 'a node' : `${nodes} nodes`}: without it, ${money(costPerMonth)} less a month`;
}
export const KEEPS_NOTE = 'What a workload keeps is worked out from requests, by zone and architecture and without jobs, for the ones that cost the most.';

// typesOf is the filters that have something to show.
export function typesOf(workloads) {
  const there = new Set(workloads.map((w) => typeId(w.type)));
  return TYPES.filter((t) => t.id === 'all' || there.has(t.id));
}

const SUMS = ['costPerMonth', 'kgPerMonth', 'pods', 'cpuRequested', 'memoryRequested', 'measuredPods', 'cpuUsed', 'memoryUsed', 'measuredCpuRequested', 'measuredMemoryRequested', 'volumeGiB', 'measuredVolumeGiB', 'volumeUsedGiB', 'unpriced'];

// totals adds up the rows given, all of them and not only those on screen.
export function totals(rows) {
  return Object.fromEntries(SUMS.map((k) => [k, rows.reduce((sum, w) => sum + (w[k] || 0), 0)]));
}

// amount writes cores or GiB with the digits that matter.
export function amount(value) {
  if (value <= 0) return '0';
  if (value < 0.01) return '<0.01';
  if (value < 10) return String(Number(value.toFixed(2)));
  return value < 100 ? String(Number(value.toFixed(1))) : Math.round(value).toLocaleString('en-US');
}

export const unitOf = (m, value) => (m.unit === 'cores' && amount(value) === '1' ? 'core' : m.unit);

// gpuText is the GPUs a workload holds. Where pods share a card, how much of its
// memory they claim is what sets their cost, not the number of GPUs.
export function gpuText(w) {
  if (!(w.gpus > 0)) return '';
  const cards = `${amount(w.gpus)} ${w.gpus > 1 ? 'GPUs' : 'GPU'}`;
  return w.gpuMemoryGiB > 0 ? `${amount(w.gpuMemoryGiB)} GiB of GPU memory on ${cards}` : cards;
}

// meters is what a row shows for CPU, memory and volumes: `used` of `of`. used
// is null when nothing was measured. note says when only a part was.
export function meters(w) {
  const pods = w.measuredPods > 0;
  const some = pods && w.measuredPods < w.pods ? `${w.measuredPods} of ${w.pods} pods measured` : '';
  const list = [
    { id: 'cpu', label: 'CPU', unit: 'cores', used: pods ? w.cpuUsed : null, of: pods ? w.measuredCpuRequested : w.cpuRequested, note: some },
    { id: 'memory', label: 'Memory', unit: 'GiB', used: pods ? w.memoryUsed : null, of: pods ? w.measuredMemoryRequested : w.memoryRequested, note: some },
  ];
  const disk = w.measuredVolumeGiB > 0;
  if (w.volumeGiB > 0) {
    list.push({
      id: 'volumes', label: 'Volumes', unit: 'GiB', used: disk ? w.volumeUsedGiB : null, of: disk ? w.measuredVolumeGiB : w.volumeGiB,
      note: disk && w.measuredVolumeGiB < w.volumeGiB * 0.99 ? `${amount(w.measuredVolumeGiB)} of ${amount(w.volumeGiB)} GiB measured` : '',
    });
  }
  return list;
}

// over is whether pods use more than they request. Volumes cannot.
export const over = (m) => m.id !== 'volumes' && m.used !== null && m.used > m.of * 1.01 && m.used >= 0.01;
