// Helpers for "why is this node here" on the Nodes page: which nodes could go
// (GET /costs) and what keeps Karpenter from removing them
// (GET /disruptions/holds). Worked out from requests: an estimate.
import { holdText, isStuck, noRoomFound } from './nodeHolds';

const NAMED = 2;
const list = (names, word) => `${names.slice(0, NAMED).join(` ${word} `)}${names.length > NAMED ? ` ${word} ${names.length - NAMED} more` : ''}`;

export const WHY_NOTE = 'Which nodes could go is worked out from requests, by zone and architecture and without jobs. Often another node of the pool could go in its place.';

// spareNodes is the names of the nodes whose pods fit on the others.
export const spareNodes = (costs) => costs?.spare?.names || [];

// keptBy names, for each node, the workloads it could go without.
function keptBy(costs) {
  const out = new Map();
  (costs?.namespaces || []).forEach((ns) => ns.workloads.forEach((w) => (w.keeps?.names || []).forEach((node) => {
    out.set(node, [...(out.get(node) || []), `${ns.name}/${w.name}`]);
  })));
  return out;
}

const HOLDS = { budget: 'the disruption budget', annotation: 'a pod that asks not to be moved:', policy: 'its NodePool: consolidation is off', restless: 'the pods that start on it all the time:' };

function stays(held) {
  if (!held) return '';
  if (noRoomFound(held)) return ' That is by requests: Karpenter looked at it in the last hours and found that they need a new node in its place.';
  if (!isStuck(held)) return ' Nothing Karpenter named lately keeps it, so it may go by itself.';
  const what = held.why === 'policy' ? [] : held.holds.filter((h) => h.kind === held.why && h.object).map(holdText);
  return ` It stays because of ${HOLDS[held.why] || 'what Karpenter names under Disruptions'}${what.length > 0 ? ` ${list(what, 'and')}` : ''}.`;
}

// whyNodes says for a node, by name, why it is there or could go. Nodes with
// nothing to say are left out.
export function whyNodes(costs, holds) {
  const held = new Map((holds?.nodes || []).map((n) => [n.name, n]));
  const out = new Map();
  keptBy(costs).forEach((workloads, node) => out.set(node, `Could go without ${list(workloads, 'or')}.`));
  spareNodes(costs).forEach((node) => out.set(node, `Its pods fit on the other nodes.${stays(held.get(node))}`));
  // Karpenter does not manage these: nothing happens until somebody acts.
  (costs?.spare?.groups || []).forEach((g) => g.names.forEach((node) => {
    out.set(node, `By what they request, its pods fit on the other nodes of node group ${g.name}. Look at Requests before you make it smaller.`);
  }));
  return out;
}
