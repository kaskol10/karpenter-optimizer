// Helpers for the network part of the Costs page (network of GET /costs).

export function gbText(gb) {
  if (gb >= 10) return `${Math.round(gb).toLocaleString('en-US')} GB`;
  if (gb >= 0.1) return `${Number(gb.toFixed(1))} GB`;
  const mb = gb * 1024;
  return mb >= 1 ? `${Math.round(mb)} MB` : 'under 1 MB';
}

const sum = (rows, key) => rows.reduce((total, r) => total + r[key], 0);

// networkOf is the network of a namespace, or of all; null when nothing was
// sent. The limits are only known for the whole cluster.
export function networkOf(data, namespace) {
  const { network } = data;
  if (!network) return null;
  const own = (rows = []) => (namespace ? rows.filter((r) => r.namespace === namespace) : rows);
  const [senders, receivers, routes] = [own(network.senders), own(network.receivers), own(network.routes)];
  if (senders.length + receivers.length + routes.length === 0) return null;
  return { ...network, whole: !namespace, senders, receivers, routes, gbPerDay: sum(senders, 'gbPerDay'), receivedGBPerDay: sum(receivers, 'gbPerDay'), perMonth: sum(routes, 'costPerMonth') };
}

// outsideText says how much came from outside the cluster and what that may
// cost; null for a namespace, or when nodes are not measured.
export function outsideText(n, money) {
  if (!n.whole || !(n.outsideGBPerDay >= 0.1)) return null;
  return {
    title: `At least ${gbText(n.outsideGBPerDay)} a day came from outside the cluster`,
    detail: `Images and downloads, for example. Nodes received that much more than all nodes sent.${n.outsideNATPerMonth > 0
      ? ` If they reach the internet through a NAT gateway, a month like the last 24 hours costs about ${money(n.outsideNATPerMonth)}, less what comes by a VPC endpoint. It is in no total.` : ''}`,
  };
}

// missedText says that some hours are not in it; null when all are.
export const missedText = (n) => (n.missedHours > 0
  ? `${n.missedHours} of the 24 hours could not be read yet. Pods that came and went in them are missing, so it was more.` : null);

// networkLimits says what the amounts leave out, and how much that could be.
export function networkLimits(n, money) {
  if (!n.prices) return ['The price list in use has no price for traffic, so it is in no amount.'];
  return [
    n.perMonth > 0 && `At ${money(n.prices.internet)} a GB, the list price of the first step. The GB that the provider gives for free are not taken off.`,
    n.whole && n.exposedAtMostPerMonth > 0 && `Workloads right behind a public load balancer (${n.exposed.map((e) => e.name).slice(0, 3).join(', ')}${n.exposed.length > 3 ? '…' : ''}) would add at most ${money(n.exposedAtMostPerMonth)} a month, if all that they send goes to the internet.`,
    n.whole && n.zonesAtMostPerMonth > 0 && `Traffic between zones is billed too. If all that left a node crossed between the ${n.zones} zones it would be ${money(n.zonesAtMostPerMonth)} a month: a limit, not an estimate.`,
    n.whole && (n.exposedAtMostPerMonth > 0 || n.zonesAtMostPerMonth > 0) && 'Neither is in any total.',
  ].filter(Boolean);
}
