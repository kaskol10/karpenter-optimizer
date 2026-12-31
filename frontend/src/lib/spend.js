// Helpers for the Spend page (GET /costs/spent): what the last days cost.
import { moveName, range } from './costHistory';

export const PERIODS = [
  { id: '1', label: 'Today' },
  { id: '7', label: '7 days' },
  { id: '30', label: '30 days' },
  { id: '90', label: '90 days' },
];

// periodsKept leaves out the periods that only repeat a shorter one, because
// the history keeps fewer days. The chosen one, from a link, always stays.
export const periodsKept = (retentionDays, chosen) => PERIODS.filter((p, i) => i === 0 || p.id === chosen || !(retentionDays > 0) || Number(PERIODS[i - 1].id) < retentionDays);

const size = (bytes) => {
  const units = ['bytes', 'KB', 'MB', 'GB', 'TB', 'PB'];
  let v = bytes;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u += 1;
  }
  return `${Number(v.toFixed(1))} ${units[u]}`;
};

// keptNote says how long days are kept.
export function keptNote(data) {
  if (!(data.retentionDays > 0)) return '';
  return `Days are kept for ${data.retentionDays === 1 ? '1 day' : `${data.retentionDays} days`}${data.retentionBytes > 0 ? `, or until all of them take ${size(data.retentionBytes)}, whichever is first` : ''}.`;
}

// What money goes to, in the order it is drawn. id is the colour of CostBill.
const PARTS = [
  { id: 'held', label: 'Room held on nodes', short: 'nodes' },
  { id: 'volumes', label: 'Volumes in use', short: 'volumes' },
  { id: 'orphan', label: 'Volumes no pod uses', short: 'volumes no pod uses' },
  { id: 'balancer', label: 'Load balancers', short: 'load balancers' },
  { id: 'internet', label: 'Internet traffic of routes', short: 'internet traffic' },
  { id: 'unsplit', label: 'Nodes of unknown size', short: 'nodes of unknown size' },
  { id: 'free', label: 'Free room on nodes', short: 'free room' },
];
const KIND_PART = { volumes: 'orphan', balancers: 'balancer', internet: 'internet', unsplit: 'unsplit', free: 'free' };

const toParts = (values) => PARTS.filter((p) => values[p.id] > 0).map((p) => ({ ...p, value: values[p.id] }));
const partsOf = ({ kind, cost, volumesCost = 0 }) => toParts(kind === 'workload' ? { held: cost - volumesCost, volumes: volumesCost } : { [KIND_PART[kind]]: cost });
const addParts = (a, b) => {
  const values = {};
  [...a, ...b].forEach((p) => {
    values[p.id] = (values[p.id] || 0) + p.value;
  });
  return toParts(values);
};

// spendParts is what all rows went to.
export const spendParts = (rows) => rows.reduce((all, r) => addParts(all, partsOf(r)), []);

// partsText names what a row went to when it is not only nodes.
export function partsText(parts, money) {
  const seen = parts.filter((p) => p.value >= 0.005);
  return seen.length < 2 ? '' : seen.map((p) => `${p.short} ${money(p.value)}`).join(', ');
}

// volumesNote says when some recorded days count volumes with the nodes.
export function volumesNote(data) {
  const first = data.days.find((d) => d.hours > 0);
  if (!first || !data.rows.some((r) => r.kind === 'workload')) return '';
  if (!data.volumesFrom) return 'Volumes in use are counted with the nodes: they were not recorded apart.';
  return data.volumesFrom > first.day ? `Before ${range({ from: data.volumesFrom, to: data.volumesFrom })}, volumes in use are counted with the nodes.` : '';
}

// byNamespace adds the rows up by namespace; what has none keeps its own name.
export function byNamespace(rows) {
  const groups = new Map();
  rows.forEach((r) => {
    const key = r.namespace || `${r.kind}/${r.name || ''}`;
    if (!groups.has(key)) groups.set(key, { key, namespace: r.namespace, name: r.namespace || moveName(r), cost: 0, workloads: 0, parts: [] });
    const g = groups.get(key);
    g.cost += r.cost;
    g.parts = addParts(g.parts, partsOf(r));
    if (r.kind === 'workload') g.workloads += 1;
  });
  return [...groups.values()].sort((a, b) => b.cost - a.cost || a.name.localeCompare(b.name));
}

// byWorkload keeps the rows, with a name for each.
export const byWorkload = (rows) => rows.map((r) => ({ ...r, key: `${r.kind}/${r.namespace || ''}/${r.name || ''}`, name: moveName(r), parts: partsOf(r) }));

export const share = (part, whole) => {
  const p = (part / whole) * 100;
  return p > 0 && p < 1 ? 'under 1%' : `${Math.round(p)}%`;
};

export function headline(data, money) {
  return `${money(data.cost)} from ${range(data)}`;
}

// recordedNote says when hours are missing: nothing is made up for them.
export function recordedNote(data) {
  if (data.recordedHours >= data.hours - 1) return '';
  const first = data.days.find((d) => d.hours > 0);
  const since = first && first.day !== data.from ? ` The first day with costs is ${range({ from: first.day, to: first.day })}.` : '';
  return `Only ${Math.round(data.recordedHours)} of these ${Math.round(data.hours)} hours were recorded. Nothing is added for the others, so the real cost is higher.${since}`;
}

export const shareNote = (data, money) => (data.clusterCost > 0 && data.cost < data.clusterCost - 0.005 ? `${share(data.cost, data.clusterCost)} of the ${money(data.clusterCost)} of the whole cluster.` : '');

const UNITS = { workload: ['pod', 'pods'], free: ['node', 'nodes'], volumes: ['volume', 'volumes'], balancers: ['load balancer', 'load balancers'], internet: ['GB a day', 'GB a day'] };

// unitsText is the average number of pods; under one it was not always there.
export function unitsText(row) {
  const [one, many] = UNITS[row.kind] || [];
  if (!one || !(row.units > 0)) return '';
  const n = row.units >= 10 ? Math.round(row.units) : Number(row.units.toFixed(row.units < 0.1 ? 2 : 1));
  return n > 0 ? `${n} ${n === 1 ? one : many} on average` : `rarely a ${one}`;
}
