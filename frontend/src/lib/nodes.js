// Helpers for the Nodes page: the nodes of GET /topology, with what their pods
// request and really use.
import { finder } from './find';
import { amount } from './workloads';

const HOURS_PER_MONTH = 730;

export const monthly = (node) => (node.costPerHour == null ? null : node.costPerHour * HOURS_PER_MONTH);

// ip-10-0-1-2.eu-west-1.compute.internal → ip-10-0-1-2
export const shortName = (name) => name.split('.')[0];

export function ageText(since, now = Date.now()) {
  const mins = (now - new Date(since).getTime()) / 60000;
  if (!since || Number.isNaN(mins)) return '';
  if (mins < 90) return `up ${Math.max(Math.round(mins), 0)} min`;
  if (mins < 2880) return `up ${Math.round(mins / 60)} h`;
  return `up ${Math.round(mins / 1440)} days`;
}

const measured = (node) => node.pods.filter((p) => p.usage);

// roomOf is one resource of the nodes given: allocatable to pods, requested by
// them and really used (null when no pod was measured).
function roomOf(nodes, id) {
  const [field, request] = id === 'cpu' ? ['cpuUsage', 'cpuCores'] : ['memoryUsage', 'memoryGiB'];
  const pods = nodes.flatMap(measured);
  const sum = (key) => nodes.reduce((total, n) => total + (n[field]?.[key] || 0), 0);
  return {
    id,
    label: id === 'cpu' ? 'CPU' : 'Memory',
    unit: id === 'cpu' ? 'cores' : 'GiB',
    total: sum('allocatable'),
    requested: sum('used'),
    used: pods.length > 0 ? pods.reduce((total, p) => total + p.usage[request], 0) : null,
  };
}

export const rooms = (nodes) => [roomOf(nodes, 'cpu'), roomOf(nodes, 'memory')];

export const roomText = (r) => [r.used !== null && `${amount(r.used)} used`, `${amount(r.requested)} requested`, `of ${amount(r.total)} ${r.unit}`];

// fullness is the share of a node that is taken: the resource that runs out first.
export function fullness(node) {
  return Math.max(...rooms([node]).map((r) => (r.total > 0 ? r.requested / r.total : 0)));
}

// verdict names a node that is paid for and hardly needed. DaemonSets run on
// every node, so they are no reason to keep one. '' for the others, and for
// nodes that are down, on their way out, or have GPUs.
export function verdict(node, now = Date.now()) {
  if (node.notReady || node.leavingSince || node.gpuCapacity > 0) return '';
  if (now - new Date(node.creationTime).getTime() < 15 * 60000) return ''; // its pods may still be coming
  if (node.pods.length === node.podCount && node.pods.every((p) => p.workloadType === 'daemonset')) return 'Runs only DaemonSets';
  return fullness(node) < 0.25 && rooms([node])[0].total > 0 ? 'Mostly free' : '';
}

export const SORTS = [
  { value: 'cost', label: 'Costs the most', by: (n) => monthly(n) || 0 },
  { value: 'free', label: 'Most free room', by: (n) => 1 - fullness(n) },
  { value: 'pods', label: 'Most pods', by: (n) => n.podCount },
  { value: 'newest', label: 'Newest', by: (n) => new Date(n.creationTime || 0).getTime() },
];

const podKey = (p) => `${p.namespace}/${p.name}`;

// matchingPods is the pods of a node that a search finds, by their name or that
// of their workload, with the namespace or without.
export function matchingPods(node, text) {
  if (!text.trim()) return [];
  const found = finder(text);
  return node.pods.filter((p) => found(p.name, podKey(p), p.workloadName, p.workloadName && `${p.namespace}/${p.workloadName}`));
}

function matches(node, text) {
  return finder(text)(node.name, node.instanceType, node.nodePool, node.nodeGroup, node.zone, node.capacityType, node.architecture) || matchingPods(node, text).length > 0;
}

// podsCost is what pods hold of their nodes in a month; null when one has no price.
export const podsCost = (pods) => (pods.length > 0 && pods.every((p) => p.costPerMonth != null) ? pods.reduce((sum, p) => sum + p.costPerMonth, 0) : null);

// whereText says where the pods that a search finds run, and what they hold
// there. '' when it finds none.
export function whereText(nodes, text, money) {
  const on = nodes.map((n) => matchingPods(n, text)).filter((pods) => pods.length > 0);
  const pods = on.flat();
  if (pods.length === 0) return '';
  const cost = podsCost(pods);
  const one = pods.length === 1;
  return `${one ? '1 pod matches and runs' : `${pods.length} pods match and run`} on ${on.length} of ${nodes.length} ${nodes.length === 1 ? 'node' : 'nodes'}${cost === null ? '' : `, where ${one ? 'it holds' : 'they hold'} ${money(cost)} a month`}.`;
}

// poolLabel names the NodePool of a node or, without Karpenter, the provider's
// node group. The two can share a name, so a node group always says it is one.
export const poolLabel = (n, none = '(no NodePool)') => n.nodePool || (n.nodeGroup ? `Node group ${n.nodeGroup}` : none);

// poolsOf groups the nodes that match by poolLabel, the one that costs most
// first. name is the NodePool; '' for a node group and for nodes without either.
export function poolsOf(nodes, { text = '', sort = 'cost' } = {}) {
  const { by } = SORTS.find((s) => s.value === sort) || SORTS[0];
  const pools = new Map();
  nodes.filter((n) => matches(n, text)).forEach((n) => {
    const label = poolLabel(n, 'Nodes without a NodePool');
    pools.set(label, [...(pools.get(label) || []), n]);
  });
  return [...pools]
    .map(([label, list]) => ({ name: list[0].nodePool || '', label, nodes: list.sort((a, b) => by(b) - by(a) || a.name.localeCompare(b.name)), ...costOf(list) }))
    .sort((a, b) => b.cost - a.cost || a.label.localeCompare(b.label));
}

// costOf adds up the nodes that have a price and counts those that do not.
export function costOf(nodes) {
  const priced = nodes.filter((n) => n.costPerHour != null);
  return { cost: priced.reduce((sum, n) => sum + monthly(n), 0), unpriced: nodes.length - priced.length };
}

// podsByRequest is the pods of a node, the largest request first.
export function podsByRequest(node) {
  const [cpu, memory] = rooms([node]);
  const share = (p) => (cpu.total > 0 ? p.requests.cpuCores / cpu.total : 0) + (memory.total > 0 ? p.requests.memoryGiB / memory.total : 0);
  return [...node.pods].sort((a, b) => share(b) - share(a) || podKey(a).localeCompare(podKey(b)));
}

// podUse is one resource of a pod: what it really uses, when measured, of what
// it requests.
export const podUse = (pod, field) => `${pod.usage ? `${amount(pod.usage[field] || 0)} of ` : ''}${amount(pod.requests?.[field] || 0)}`;

export const podAmounts = (pod) => `${podUse(pod, 'cpuCores')} CPU, ${podUse(pod, 'memoryGiB')} GiB`;

// podCost is the part of its node's price that a pod holds in a month, '' when
// there is none.
export function podCost(pod, money) {
  if (pod.costPerMonth == null) return '';
  return pod.costPerMonth > 0 && pod.costPerMonth < 0.01 ? `<${money(0.01)}` : money(pod.costPerMonth);
}

// nodeMoney is the price of a node in a month, and how much of it no pod holds.
export function nodeMoney(node, money) {
  const cost = monthly(node);
  if (cost === null) return { cost: 'No price', rest: '' };
  const priced = node.pods.filter((p) => p.costPerMonth != null);
  if (priced.length === 0 || node.podCount > node.pods.length) return { cost: `${money(cost)} a month`, rest: '' };
  const held = priced.reduce((sum, p) => sum + p.costPerMonth, 0);
  const free = money(Math.max(cost - held, 0));
  return {
    cost: `${money(cost)} a month`,
    rest: node.gpuCapacity > 0
      ? `Pods with a GPU hold ${money(held)} of it, ${free} is for GPU room nobody asked for.`
      : `Pods hold ${money(held)} of it by what they request, or use when that is more. ${free} is free room.`,
  };
}

// busyText is how much of a day the GPUs of a node were working.
export const busyText = (percentage) => (percentage < 1 ? 'less than 1%' : `${Math.round(percentage)}%`);
