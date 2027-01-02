// Helpers for the Spend page (GET /costs/spent): what the last days cost.
import { longDay, moveName, range } from './costHistory';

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
const partsOf = ({ kind, cost, volumesCost = 0, freeCost = 0 }) => toParts(kind === 'workload' ? { held: cost - volumesCost - freeCost, volumes: volumesCost, free: freeCost } : { [KIND_PART[kind]]: cost });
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

// WELL_KNOWN is from which part of what was held a share of it speaks for all.
// Under it the amount it is of is said too: the disk of a model on a GPU nobody
// measures would speak for the GPU.
const WELL_KNOWN = 0.9;
const shareUsed = (r) => (r.usedCost > 0 ? share(r.usedCost, r.measuredCost) : '0%');

// usedShare is how much of what it held was really used, when that is known.
export function usedShare(r, money) {
  if (!(r.measuredCost > 0)) return '';
  return `${shareUsed(r)} really used${r.measuredCost < r.heldCost * WELL_KNOWN ? ` of the ${money(r.measuredCost)} with a known use` : ''}`;
}

// useOf is what a workload held, without shared free room, and how much of that
// has a known use.
const useOf = ({ kind, cost, freeCost = 0, usedCost = 0, measuredCost = 0 }) => (kind === 'workload' ? { heldCost: cost - freeCost, usedCost, measuredCost } : { heldCost: 0, usedCost: 0, measuredCost: 0 });
const addUse = (a, b) => ({ heldCost: (a.heldCost || 0) + b.heldCost, usedCost: (a.usedCost || 0) + b.usedCost, measuredCost: (a.measuredCost || 0) + b.measuredCost });

// notUsed is the money of what was held, and measured, and not used.
export const notUsed = ({ usedCost = 0, measuredCost = 0 }) => Math.max(measuredCost - usedCost, 0);

// usedNote says how much of what workloads held they really used; usedText in
// internal/api/spent_used.go.
export function usedNote(data, money) {
  const all = data.rows.map(useOf).reduce(addUse, {});
  if (!(all.measuredCost > 0)) return '';
  const part = all.measuredCost < all.heldCost * WELL_KNOWN;
  const first = data.days.find((d) => d.hours > 0);
  const since = first && data.usedFrom > first.day ? ` That is of the days from ${range({ from: data.usedFrom, to: data.usedFrom })} on.` : '';
  return `Workloads really used ${shareUsed(all)} of ${part ? `the ${money(all.measuredCost)} they held with a known use` : 'what they held'}: ${money(notUsed(all))} of it did nothing.${part ? ` Of the other ${money(all.heldCost - all.measuredCost)} it is not known.` : ''}${since}`;
}

// bySort orders the groups: by cost, as they come, or by what was not used.
export const bySort = (rows, sort) => (sort === 'idle' ? rows.filter((r) => notUsed(r) > 0).sort((a, b) => notUsed(b) - notUsed(a)) : rows);

// sharedNote says how the free room was shared.
export function sharedNote(data) {
  if (!data.poolsFrom) return 'Free room is shared over the whole cluster, day by day: which NodePool each workload was on is not recorded.';
  const first = data.days.find((d) => d.hours > 0);
  const before = first && data.poolsFrom > first.day ? ` Before ${range({ from: data.poolsFrom, to: data.poolsFrom })}, all of it is shared over the whole cluster.` : '';
  return `Free room is shared inside each NodePool or node group, day by day. DaemonSets take no part of it. A pool with nothing else is shared over the whole cluster.${before}`;
}

const KIND_NAMES = { balancers: 'load balancers', internet: 'internet traffic' };

// beforeNote compares with the period before; beforeText in
// internal/api/spent_before.go.
export function beforeNote(data, money) {
  const b = data.before;
  if (!b) return '';
  const when = `${b.from === b.to ? 'on' : 'from'} ${range(b)}`;
  const diff = b.now - b.cost;
  const size = Math.abs(diff);
  let text;
  if (b.cost < 0.005) text = `It had no cost ${when}.`;
  else if (size < 0.005 || size < b.cost / 100) text = `About the same as ${when}.`;
  else text = `${money(size)} (${Math.round((size / b.cost) * 100)}%) ${diff > 0 ? 'more' : 'less'} than ${when}, for the same number of hours.`;
  if (b.leftOut?.length > 0) text += ` Compared without ${b.leftOut.map((k) => KIND_NAMES[k] || k).join(' and ')}, not recorded then.`;
  if (b.filled) text += ' Some or all of that was worked out from Prometheus.';
  if (b.prices?.length > 0) text += ` List prices changed in between, which counts where it runs on them: ${b.prices.slice(0, 3).map((p) => `${p.what === 'balancer' ? 'load balancer ' : ''}${p.type} (${p.after > p.before ? '+' : '-'}${Math.round(Math.abs(p.after / p.before - 1) * 100)}%)`).join(', ')}.`;
  return text;
}

// changeText is how much more or less a row cost than in the period before, or
// '' when that is nothing to speak of.
export function changeText({ now, before }, money) {
  if (before === undefined || now === undefined) return '';
  const diff = now - before;
  if (Math.abs(diff) < 0.01 || Math.abs(diff) < before / 100) return '';
  return before < 0.005 ? 'new' : `${money(Math.abs(diff))} ${diff > 0 ? 'more' : 'less'}`;
}

// goneText names what had a cost in the period before and has none now.
const GONE = 5;
export function goneText(groups, money) {
  const gone = groups.filter((g) => g.before >= 0.01);
  if (gone.length === 0) return '';
  const rest = gone.slice(GONE);
  const more = rest.length > 0 ? `, and ${rest.length} more for ${money(rest.reduce((sum, g) => sum + g.before, 0))}` : '';
  return `Without a cost now: ${gone.slice(0, GONE).map((g) => `${g.name} (${money(g.before)} before)`).join(', ')}${more}.`;
}

// goneGroups is what rows do not have any more, by namespace or by workload.
export function goneGroups(data, byNs) {
  const gone = (data.before?.gone || []).map((r) => ({ key: byNs ? r.namespace || `${r.kind}/${r.name || ''}` : `${r.kind}/${r.namespace || ''}/${r.name || ''}`, name: (byNs && r.namespace) || moveName(r), before: r.cost }));
  const groups = new Map();
  gone.forEach((g) => groups.set(g.key, { ...g, before: (groups.get(g.key)?.before || 0) + g.before }));
  return groups;
}

// withBefore adds to the groups what they cost in the period before.
export function withBefore(groups, data, byNs) {
  const gone = goneGroups(data, byNs);
  const rows = groups.map((g) => {
    const more = gone.get(g.key);
    gone.delete(g.key);
    return more && g.before !== undefined ? { ...g, before: g.before + more.before } : g;
  });
  return { rows, gone: [...gone.values()].sort((a, b) => b.before - a.before) };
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
    Object.assign(g, addUse(g, useOf(r)));
    if (r.before !== undefined) {
      g.now = (g.now || 0) + r.cost;
      g.before = (g.before || 0) + r.before;
    }
    if (r.kind === 'workload') g.workloads += 1;
  });
  return [...groups.values()].sort((a, b) => b.cost - a.cost || a.name.localeCompare(b.name));
}

// byWorkload keeps the rows, with a name for each.
export const byWorkload = (rows) => rows.map((r) => ({ ...r, ...useOf(r), now: r.before === undefined ? undefined : r.cost, key: `${r.kind}/${r.namespace || ''}/${r.name || ''}`, name: moveName(r), parts: partsOf(r) }));

export const share = (part, whole) => {
  const p = (part / whole) * 100;
  return p > 0 && p < 1 ? 'under 1%' : `${Math.round(p)}%`;
};

const monthName = (month) => new Date(`${month}-01T00:00:00Z`).toLocaleDateString('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' });

// monthsKept is the calendar months that have a day in the history, the newest
// first. The chosen one, from a link, always stays.
export function monthsKept(data, chosen) {
  const months = [];
  const now = new Date();
  const at = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1));
  const first = (data.firstDay || '').slice(0, 7);
  while (first && at.toISOString().slice(0, 7) >= first) {
    months.push(at.toISOString().slice(0, 7));
    at.setUTCMonth(at.getUTCMonth() - 1);
  }
  if (chosen && !months.includes(chosen)) months.push(chosen);
  return months.map((id) => ({ id, label: monthName(id) }));
}

export function headline(data, money, { month, day } = {}) {
  const cost = data.rows.length > 0 ? money(data.cost) : 'Nothing found';
  const soFar = data.running ? ' so far' : '';
  if (day) return `${cost} on ${longDay(day)}${soFar}`;
  return month ? `${cost} in ${monthName(month)}${soFar}` : `${cost} from ${range(data)}`;
}

const LATE = { balancers: ['balancer', 'load balancers'], internet: ['internet', 'internet traffic'] };

// lateNotes says when a part is only in some of the days: without it the
// amount looks like that of all of them.
export function lateNotes(data, parts) {
  return Object.entries(data.lateFrom || {})
    .filter(([kind]) => LATE[kind] && parts.some((p) => p.id === LATE[kind][0]))
    .map(([kind, from]) => `The first day with a cost of ${LATE[kind][1]} is ${range({ from, to: from })}: the days before have none of it.`);
}

// highest names the day that cost the most, when there is more than one.
export function highest(days, money) {
  const recorded = days.filter((d) => d.hours > 0);
  if (recorded.length < 2) return '';
  const top = recorded.reduce((a, b) => (b.cost > a.cost ? b : a));
  return top.cost > 0 ? `The highest is ${longDay(top.day)}, ${money(top.cost)}.` : '';
}

// recordedNote says when hours are missing: nothing is made up for them.
export function recordedNote(data) {
  if (data.recordedHours >= data.hours - 1) return '';
  const first = data.days.find((d) => d.hours > 0);
  const since = first && first.day !== data.from ? ` The first day with costs is ${range({ from: first.day, to: first.day })}.` : '';
  return `Only ${Math.round(data.recordedHours)} of these ${Math.round(data.hours)} hours ${data.days.some((d) => d.filled) ? 'have a cost' : 'were recorded'}. Nothing is added for the others, so the real cost is higher.${since}`;
}

// filledNote says which days were not recorded but worked out; filledText in
// internal/api/cost_spent.go.
export function filledNote(data) {
  const filled = data.days.filter((d) => d.filled);
  if (filled.length === 0) return '';
  const which = range({ from: filled[0].day, to: filled[filled.length - 1].day });
  return `${which}: before this was installed. Worked out from what Prometheus kept, at the prices of the day it was installed, with the volumes and load balancers that were still there and without internet traffic.`;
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

// monthAround is the month of a day that is not in the last days, '' when it is
// one of them. Days are UTC.
export function monthAround(day, days, now = Date.now()) {
  const first = new Date(now - (days - 1) * 86400000).toISOString().slice(0, 10);
  return /^\d{4}-\d{2}-\d{2}$/.test(day) && day < first ? day.slice(0, 7) : '';
}
