// Helpers for "why nodes stay" (GET /disruptions/holds): each Karpenter node
// with the reasons Karpenter gave for not removing or replacing it.

// Karpenter does not touch a node held by one of these, not even an almost
// empty one. The others only rule out swapping it for something cheaper.
const STUCK = ['budget', 'annotation', 'blocked', 'restless', 'policy'];

// The order is the order of the page: what somebody can change comes first.
export const REASONS = [
  { id: 'budget', title: 'A disruption budget allows no evictions', text: 'Karpenter does not move a pod when its PodDisruptionBudget allows none. A budget for a single pod often never does. If a short restart is fine, loosen it.' },
  { id: 'annotation', title: 'A pod asks not to be moved', text: 'It carries karpenter.sh/do-not-disrupt. Right for a job that must finish, but a pod that never ends keeps its node for good.' },
  { id: 'blocked', title: 'Something else blocks them', text: 'In Karpenter’s own words.' },
  { id: 'restless', title: 'Pods start on them all the time', text: 'Karpenter only looks at a node after a while without a pod that starts or ends: consolidateAfter in the NodePool. A CronJob that runs every minute keeps a node for good. Make that time shorter than the pause between the jobs, or run them less often.' },
  { id: 'policy', title: 'The NodePool has consolidation off', text: 'Karpenter does not look for savings there. It is set under spec.disruption of the NodePool.' },
  { id: 'spot-off', title: 'Swapping Spot for cheaper Spot is off', text: 'Karpenter looked, and their pods need a node in their place. It does not look for a cheaper Spot type: that is its feature gate SpotToSpotConsolidation. When their pods fit on others it still removes them.' },
  { id: 'spot-choice', title: 'Too few cheaper Spot types to choose from', text: 'Karpenter wants many cheaper types before it swaps one Spot node for another. Let the NodePool use more types.' },
  { id: 'other', title: 'Other reasons', text: 'In Karpenter’s own words.' },
  { id: 'fits', title: 'Nothing cheaper would hold their pods', text: 'Karpenter looked, and there is nothing to do.' },
  { id: '', title: 'No reason given lately', text: 'Karpenter wrote nothing about them in the last two hours.' },
];

const sum = (nodes, field) => nodes.reduce((total, n) => total + (n[field] || 0), 0);

export const isStuck = (node) => STUCK.includes(node.why);

// noRoomFound: Karpenter only writes that it cannot swap a node after it found
// that it cannot remove it, because its pods need a node in its place.
export const noRoomFound = (node) => ['spot-off', 'spot-choice', 'fits'].includes(node.why);

// groupByReason puts every node under the reason that weighs most.
export function groupByReason(nodes) {
  const known = new Set(REASONS.map((r) => r.id));
  const of = (n) => (known.has(n.why || '') ? n.why || '' : 'other');
  return REASONS
    .map((r) => ({ ...r, nodes: nodes.filter((n) => of(n) === r.id) }))
    .filter((r) => r.nodes.length > 0)
    .map((r) => ({ ...r, cost: sum(r.nodes, 'costPerMonth') }));
}

export function totals(nodes) {
  const stuck = nodes.filter(isStuck);
  return { nodes: nodes.length, stuck: stuck.length, cost: sum(nodes, 'costPerMonth'), stuckCost: sum(stuck, 'costPerMonth'), stuckFree: sum(stuck, 'freePerMonth') };
}

// holdLines is what holds a node, a line each. Workloads that start all the
// time share one line, after what was counted.
export function holdLines(holds) {
  const restless = holds.filter((h) => h.kind === 'restless');
  const lines = holds.filter((h) => h.kind !== 'restless').map(holdText).filter(Boolean);
  return restless.length > 0 ? [...lines, restless[0].message, `Most often: ${restless.map(holdText).join(', ')}`] : lines;
}

// holdText names what holds a node: the budget or pod, else what Karpenter
// wrote when the group's title does not say it already.
export function holdText(hold) {
  if (hold.object) {
    const covers = hold.covers == null ? '' : ` (for ${hold.covers} ${hold.covers === 1 ? 'pod' : 'pods'})`;
    return `${hold.object}${covers}${hold.maker && !hold.object.endsWith(`/${hold.maker.name}-primary`) ? `, made by ${hold.maker.kind} ${hold.maker.name}` : ''}`;
  }
  return ['blocked', 'other', 'budget', 'policy'].includes(hold.kind) ? hold.message : '';
}

const isCloudNativePG = (m) => m?.group === 'postgresql.cnpg.io' && m.kind === 'Cluster';

// makerNotes says where to change budgets that an operator makes: it puts them
// back when somebody changes the budget itself.
export function makerNotes(nodes) {
  const made = new Map();
  nodes.forEach((n) => n.holds.forEach((h) => { if (h.kind === 'budget' && h.maker) made.set(h.object, h.maker); }));
  const makers = [...made.values()];
  const databases = makers.filter(isCloudNativePG).length;
  const are = (n) => (n === 1 ? '1 of the budgets is' : `${n} of the budgets are`);
  return [
    databases > 0 && `${are(databases)} made by CloudNativePG, which puts a budget back when you change it. For a database that may stop while its pod moves to another node, such as one for tests, set spec.enablePDB: false in its Cluster. A replica does not help: the primary keeps a budget of its own.`,
    makers.length > databases && `${are(makers.length - databases)} made by another operator: change it in the object named next to it.`,
  ].filter(Boolean);
}
