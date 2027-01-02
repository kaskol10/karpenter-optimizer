import { finder, workloadsFound } from './find';

// Helpers for the Storage page (GET /storage): volumes with their list price
// and how full they are.

export const FULL = 85; // percent, the backend's volumeFullPct

export const isUnused = (v) => v.state === 'unused' || v.state === 'released';
// Nothing writes to what no pod uses, so it cannot run out of room.
export const isFull = (v) => !isUnused(v) && (v.usedPercent ?? 0) >= FULL;
// Mostly empty: a measured volume of some size with under a fifth in use.
export const isRoomy = (v) => !isUnused(v) && v.usedPercent != null && v.usedPercent < 20 && v.sizeGiB >= 5;

// Larger than it needs to be, as the backend worked out (fitsGiB).
export const isLarge = (v) => v.fitsGiB > 0;
// Days until it is full that are worth a word, and those that are a warning
// (the backend's volumeSoonDays).
const FILLING = 90;
export const SOON = 14;
export const isFilling = (v) => !isFull(v) && v.fullInDays != null && v.fullInDays <= FILLING;

export const FILTERS = [
  { id: 'all', label: 'All', test: () => true },
  { id: 'unused', label: 'Not used by a pod', test: isUnused },
  { id: 'empty', label: 'Mostly empty', test: isRoomy },
  { id: 'large', label: 'Far too large', test: isLarge },
  { id: 'filling', label: 'Filling up', test: isFilling },
  { id: 'full', label: 'Almost full', test: isFull },
];

export const volumeKey = (v) => v.pv || `${v.namespace}/${v.name}`;

export function formatGiB(gib) {
  if (gib >= 1024) return `${(gib / 1024).toFixed(1)} TiB`;
  if (gib >= 10 || gib === 0) return `${Math.round(gib)} GiB`;
  if (gib >= 1) return `${gib.toFixed(1).replace(/\.0$/, '')} GiB`;
  return `${Math.max(1, Math.round(gib * 1024))} MiB`;
}

// emptyCost is the part of the price that pays for free space. All of it when
// no pod uses the volume, null when it is not known.
export function emptyCost(v) {
  if (v.costPerMonth == null) return null;
  if (isUnused(v)) return v.costPerMonth;
  return v.usedPercent == null ? null : v.costPerMonth * (1 - v.usedPercent / 100);
}

// byWaste sorts what pays for the most free space first; what has no price or
// no reading goes last, larger volumes first.
export function byWaste(a, b) {
  return (emptyCost(b) ?? -1) - (emptyCost(a) ?? -1) || b.sizeGiB - a.sizeGiB || volumeKey(a).localeCompare(volumeKey(b));
}

// byRoom sorts what runs out of room first: the fullest of those that are almost
// full, then by the days until they are full.
export function byRoom(a, b) {
  const days = (v) => (isFull(v) ? -1 : v.fullInDays ?? Infinity);
  if (days(a) !== days(b)) return days(a) < days(b) ? -1 : 1;
  return (b.usedPercent ?? -1) - (a.usedPercent ?? -1) || volumeKey(a).localeCompare(volumeKey(b));
}

export function matches(v, filter, text) {
  const found = finder(text);
  const named = found(...[v.name, ...(v.workloads || [])].flatMap((s) => [s, `${v.namespace}/${s}`]));
  return (named || workloadsFound((v.workloads || []).map((name) => ({ namespace: v.namespace, name })), text).length > 0) && (FILTERS.find((f) => f.id === filter) || FILTERS[0]).test(v);
}

// groupByNamespace puts the namespaces with the most storage first.
export function groupByNamespace(volumes) {
  const groups = new Map();
  volumes.forEach((v) => {
    const name = v.namespace || 'No namespace';
    if (!groups.has(name)) groups.set(name, { name, volumes: [], sizeGiB: 0, cost: null });
    const g = groups.get(name);
    g.volumes.push(v);
    g.sizeGiB += v.sizeGiB;
    if (v.costPerMonth != null) g.cost = (g.cost ?? 0) + v.costPerMonth;
  });
  const out = [...groups.values()];
  out.forEach((g) => g.volumes.sort((a, b) => b.sizeGiB - a.sizeGiB || a.name.localeCompare(b.name)));
  return out.sort((a, b) => b.sizeGiB - a.sizeGiB || a.name.localeCompare(b.name));
}

const daysSince = (at, now) => Math.floor((now - new Date(at).getTime()) / 86400000);

// stateText says who uses a volume, in words.
export function stateText(v, now = Date.now()) {
  switch (v.state) {
    case 'in-use':
      return `Used by ${v.workloads.join(', ')}`;
    case 'unused':
      return v.notMountedDays > 0 ? `No pod uses it now, and Prometheus saw none with it in the last ${v.notMountedDays} days` : 'No pod uses it now';
    case 'released': {
      const days = v.releasedAt ? daysSince(v.releasedAt, now) : null;
      return days > 0 ? `Its claim was deleted ${days} ${days === 1 ? 'day' : 'days'} ago, the disk was kept` : 'Its claim was deleted, the disk was kept';
    }
    case 'pending':
      return 'Waiting for a disk';
    default:
      return 'Its disk is gone';
  }
}

// lastText says when a volume that no pod has mounted now was measured.
export function lastText(v, now = Date.now()) {
  if (!v.measuredAt) return null;
  const hours = Math.round((now - new Date(v.measuredAt).getTime()) / 3600000);
  const ago = hours < 1 ? 'less than an hour ago' : hours < 48 ? `${hours} ${hours === 1 ? 'hour' : 'hours'} ago` : `${Math.round(hours / 24)} days ago`;
  return `How full it is was read ${ago}, when a pod last had it mounted`;
}

// growthText says how fast it fills on a normal day; nothing when it hardly does.
export function growthText(v) {
  if (!(v.growthPerDayGiB >= 0.01)) {
    // No habit, but one import can fill what is almost full.
    return isFull(v) && v.changeGiB >= v.sizeGiB / 100 ? `holds ${formatGiB(v.changeGiB)} more than ${v.growthDays} days ago` : null;
  }
  const grows = `fills by ${formatGiB(v.growthPerDayGiB)} on a normal day`;
  if (v.levelsAtGiB > 0) return `${grows}, until about ${formatGiB(v.levelsAtGiB)} (estimated): Prometheus then has all ${v.keepsDays > 0 ? `the ${Math.round(v.keepsDays)} days ` : ''}that it keeps`;
  return isFilling(v) ? `${grows}: at that pace it is full in about ${v.fullInDays} ${v.fullInDays === 1 ? 'day' : 'days'}` : grows;
}

export function usedText(v) {
  if (v.usedPercent == null) return isUnused(v) ? 'not mounted' : 'not measured';
  return `${formatGiB(v.usedGiB)} (${v.usedPercent < 1 ? '<1' : Math.round(v.usedPercent)}%)`;
}
