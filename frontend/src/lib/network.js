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
  const [senders, routes] = [own(network.senders), own(network.routes)];
  if (senders.length + routes.length === 0) return null;
  return { ...network, whole: !namespace, senders, routes, gbPerDay: sum(senders, 'gbPerDay'), perMonth: sum(routes, 'costPerMonth') };
}

// networkLimits says what the amounts leave out, and how much that could be.
export function networkLimits(n, money) {
  if (!n.prices) return ['The price list in use has no price for traffic, so it is in no amount.'];
  return [
    n.perMonth > 0 && `At ${money(n.prices.internet)} a GB, the list price of the first step. The GB that the provider gives for free are not taken off.`,
    n.whole && n.exposedAtMostPerMonth > 0 && `Workloads right behind a public load balancer (${n.exposed.map((e) => e.name).slice(0, 3).join(', ')}${n.exposed.length > 3 ? '…' : ''}) would add at most ${money(n.exposedAtMostPerMonth)} a month, if all that they send goes to the internet.`,
    n.whole && n.zonesAtMostPerMonth > 0 && `Traffic between zones is billed too. If all of it crossed between the ${n.zones} zones it would be ${money(n.zonesAtMostPerMonth)} a month: a limit, not an estimate.`,
    n.whole && (n.exposedAtMostPerMonth > 0 || n.zonesAtMostPerMonth > 0) && 'Neither is in any total.',
  ].filter(Boolean);
}
