// What right-sized requests (GET /requests) are worth, for the Costs and
// Workloads pages. Two figures that must not be mixed: the room a workload
// gives back, at the price of its node, and what the bill drops, which only
// happens when a node can go.

import { cpuText, memoryText } from './requests';

const key = (w) => `${w.namespace}/${w.name}`;

// readFits is what the pages need of /requests; null until every day was read
// (a quiet day alone suggests too little), without a whole day, or without use.
export function readFits(data) {
  if (!data?.spareAfter || data.loading || !(data.days > 0)) return null;
  const rooms = new Map();
  data.workloads.forEach((w) => rooms.set(key(w), (rooms.get(key(w)) || 0) + w.roomPerMonth));
  const nodes = data.spareAfter.nodes - data.spareNow.nodes;
  return {
    rooms,
    room: [...rooms.values()].reduce((a, b) => a + b, 0),
    days: data.days,
    takes: data.more, // by those that request too little
    looked: data.nodes > 0, // there are nodes of a NodePool or node group
    nodes: Math.max(nodes, 0),
    pools: data.pools || [],
    saved: nodes > 0 ? Math.max(data.spareAfter.costPerMonth - data.spareNow.costPerMonth, 0) : 0,
  };
}

// withRooms puts what right-sizing gives back on each workload of /costs.
export function withRooms(data, fits) {
  if (!data || !fits) return data;
  return {
    ...data,
    namespaces: data.namespaces.map((n) => ({
      ...n,
      workloads: n.workloads.map((w) => ({ ...w, roomPerMonth: fits.rooms.get(key({ namespace: n.name, name: w.name })) || 0 })),
    })),
  };
}

// poolText is a NodePool on other nodes, once its pods request what fits.
export function poolText(p, money) {
  const already = p.alreadyPerMonth >= 1 ? ` ${money(p.alreadyPerMonth)} of it needs no other requests.` : '';
  const pods = p.podsPerNode > 0 ? `, if each may take ${p.podsPerNode} pods: the limit is ${p.maxPods}` : '';
  return `NodePool ${p.name}: ${p.toNodes} × ${p.toType} instead of ${p.nodes} ${p.nodes === 1 ? 'node' : 'nodes'}, for about ${money(p.savePerMonth)} less a month${pods}.${already}`;
}

// rightsizeText says what the bill would do, and what the room is worth.
export function rightsizeText(fits, money) {
  const room = `Workloads would give back room worth ${money(fits.room)} a month`;
  const takes = fits.takes?.memory >= 1 || fits.takes?.cpu >= 1 ? ` Others request too little and would take ${cpuText(fits.takes.cpu)}${fits.takes.cpu < 1 ? ' of CPU' : ''} and ${memoryText(fits.takes.memory)} more.` : '';
  if (fits.nodes > 0) {
    return {
      title: `Right-sized, ${fits.nodes === 1 ? '1 node' : `${fits.nodes} nodes`} could go${fits.saved > 0 ? `: about ${money(fits.saved)} less a month` : ''}`,
      detail: `${room}. Only a node that goes lowers the bill; the rest stays as free room.`,
    };
  }
  const pools = fits.pools.reduce((sum, p) => sum + p.savePerMonth, 0);
  if (pools > 0) {
    return {
      title: `Right-sized, and then on other nodes: about ${money(pools)} less a month`,
      detail: `${room}. With the nodes of today no more could go, and the bill would stay the same.`,
    };
  }
  return {
    title: `Right-sized, workloads would give back room worth about ${money(fits.room)} a month`,
    detail: fits.looked
      ? `No node could go with that alone, so the bill would stay the same: it is room for other pods.${takes}`
      : 'The bill only drops when a node goes. Which ones could is worked out by NodePool or node group, and no node here is in one.',
  };
}
