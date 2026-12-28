// The strips of a node tile on Topology: what the node can give to pods, cut
// into the workloads that request it.
import { amount } from './workloads';

const OTHER = 'Other pods';
const gib = (mib) => mib / 1024;

const RESOURCES = [
  {
    id: 'cpu', label: 'CPU', unit: 'cores',
    total: (n) => n.cpuUsage?.allocatable, requested: (n) => n.cpuUsage?.used,
    request: (p) => p.requests?.cpuCores, usage: (p) => p.usage?.cpuCores,
  },
  {
    id: 'memory', label: 'Mem', unit: 'GiB',
    total: (n) => n.memoryUsage?.allocatable, requested: (n) => n.memoryUsage?.used,
    request: (p) => p.requests?.memoryGiB, usage: (p) => p.usage?.memoryGiB,
  },
  {
    // GPU memory where cards are shared, else whole cards. Its use is not
    // known by pod.
    id: 'gpu', label: 'GPU', unit: 'GiB',
    total: (n) => gib(n.gpuMemTotalMiB || 0), requested: (n) => gib(n.gpuMemAllocatedMiB || 0),
    request: (p) => gib(p.requests?.gpuMemMiB || 0), usage: () => undefined,
  },
  {
    id: 'gpus', label: 'GPU', unit: 'GPUs',
    total: (n) => (n.gpuMemTotalMiB > 0 ? 0 : n.gpuCapacity), requested: (n) => n.gpuAllocated,
    request: (p) => p.requests?.gpu, usage: () => undefined,
  },
];

function cellOf(key, requested, used, total, unit, dim) {
  return {
    key,
    dim,
    share: requested / total,
    used: used === null ? null : Math.min(used / requested, 1),
    over: used !== null && used > requested,
    title: `${key}: ${used === null ? '' : `${amount(used)} used, `}${amount(requested)} requested of ${amount(total)} ${unit}`,
  };
}

function strip(node, r, matches) {
  const total = r.total(node) || 0;
  if (!(total > 0)) return null;
  const workloads = new Map();
  (node.pods || []).forEach((p) => {
    const key = `${p.namespace}/${p.workloadName || p.name}`;
    const w = workloads.get(key) || { requested: 0, used: 0, match: false };
    const usage = r.usage(p);
    w.requested += r.request(p) || 0;
    // One pod without a measure makes the whole workload "not measured".
    w.used = w.used === null || usage === undefined ? null : w.used + usage;
    w.match = w.match || matches(p);
    workloads.set(key, w);
  });
  const cells = [...workloads.entries()]
    .filter(([, w]) => w.requested > 0)
    .map(([key, w]) => cellOf(key, w.requested, w.used, total, r.unit, !w.match))
    .sort((a, b) => b.share - a.share);
  const named = cells.reduce((sum, c) => sum + c.share, 0);
  const requested = Math.max((r.requested(node) || 0) / total, named);
  if (requested - named > 0.01) cells.push(cellOf(OTHER, (requested - named) * total, null, total, r.unit, false));
  return { id: r.id, label: r.label, requested, cells };
}

// nodeStrips returns one strip per resource the node has. Cells are as wide as
// what the workload requests, and filled as far as it really uses it.
export const nodeStrips = (node, matches = () => true) => RESOURCES.map((r) => strip(node, r, matches)).filter(Boolean);

const WORDS = { cpu: 'CPU', memory: 'memory', gpu: 'GPU memory', gpus: 'GPUs' };

// largest names the workload that requests the most of what runs out first on
// the node: "Most memory: shop/web, 40%". '' when nothing is requested.
export function largest(strips) {
  const tightest = strips.reduce((a, b) => (!a || b.requested > a.requested ? b : a), null);
  const top = tightest?.cells.find((c) => c.key !== OTHER);
  return top ? `Most ${WORDS[tightest.id]}: ${top.key}, ${Math.max(Math.round(top.share * 100), 1)}%` : '';
}
