// Helpers for "What changed" on the Costs page (GET /costs/history).

const UNITS = { workload: ['pod', 'pods'], free: ['node', 'nodes'], volumes: ['volume', 'volumes'], balancers: ['load balancer', 'load balancers'], internet: ['GB a day', 'GB a day'] };

// roomOf is the NodePool or node group that free room is of, as the history
// names it: "general" or "group/general".
export const roomOf = (name = '') => (name.startsWith('group/') ? { nodePool: '', nodeGroup: name.slice(6) } : { nodePool: name });

const roomName = ({ nodePool, nodeGroup }) => nodePool || (nodeGroup ? `node group ${nodeGroup}` : 'nodes without a NodePool');

export function moveName(m) {
  if (m.kind === 'free') return `Free room, ${roomName(roomOf(m.name))}`;
  if (m.kind === 'volumes') return 'Volumes no pod uses';
  if (m.kind === 'balancers') return `Load balancer, ${m.name}`;
  if (m.kind === 'internet') return `Internet traffic, ${m.name}`;
  if (m.kind === 'unsplit') return 'Nodes of unknown size';
  return m.name;
}

const amount = (n) => (n >= 10 || Number.isInteger(Math.round(n * 10) / 10) ? String(Math.round(n)) : n.toFixed(1));

// moveReason says what went with the change, from what was recorded: how many
// there were, and otherwise what is left as a cause.
export function moveReason(m) {
  const [one, many] = UNITS[m.kind] || [];
  if (!one) return '';
  if (m.before === 0) return 'new';
  if (m.after === 0) return 'gone';
  if (m.unitsBefore > 0 && amount(m.unitsBefore) !== amount(m.unitsAfter) && Math.abs(m.unitsAfter - m.unitsBefore) >= Math.max(0.1, m.unitsBefore * 0.05)) {
    const after = amount(m.unitsAfter);
    return `${amount(m.unitsBefore)} to ${after} ${after === '1' ? one : many} on average`;
  }
  const more = m.change > 0;
  if (m.kind === 'free') return `as many nodes, pods hold ${more ? 'less' : 'more'} of them or the price changed`;
  if (m.kind === 'volumes') return `as many volumes, ${more ? 'larger' : 'smaller'} ones`;
  if (m.kind === 'balancers' || m.kind === 'internet') return 'the price changed';
  return `as many pods, each ${more ? 'holds more or costs more' : 'holds less or costs less'}`;
}

const dayText = (day, options) => new Date(`${day}T00:00:00Z`).toLocaleDateString('en-US', { timeZone: 'UTC', ...options });
export const shortDay = (day) => dayText(day, { month: 'short', day: 'numeric' });
export const longDay = (day) => dayText(day, { weekday: 'short', month: 'short', day: 'numeric' });

const count = (n) => (n === 1 ? 'day' : `${n} days`);

// movedCost is what went down in one place and up in another: the smaller of
// both sums, so it is never more than what the listed moves show.
export function movedCost(moves) {
  const sum = (sign) => moves.reduce((total, m) => total + Math.max(sign * m.change, 0), 0);
  return Math.min(sum(1), sum(-1));
}

// changeHeadline compares the two periods in one line. A total that stayed the
// same can hide one workload that took the place of another.
export function changeHeadline(h, money) {
  const change = h.after.costPerMonth - h.before.costPerMonth;
  const share = h.before.costPerMonth > 0 ? Math.abs(change) / h.before.costPerMonth : 0;
  if (share < 0.01) {
    const moved = movedCost(h.moves || []);
    return moved >= h.before.costPerMonth * 0.05 && moved > 0 ? `${money(moved)} a month moved, the total stayed the same` : 'The cost has not changed';
  }
  return `${change > 0 ? 'Up' : 'Down'} ${money(Math.abs(change))} a month (${Math.round(share * 100)}%)`;
}

export const comparedText = (h) => `The last ${count(h.after.days)} (${range(h.after)}) against the ${count(h.before.days)} before (${range(h.before)}), at their rate per month.${h.after.days < 7 ? ' Less than a week each, so weekends weigh in.' : ''}`;

export const range = (p) => (p.from === p.to ? shortDay(p.from) : `${shortDay(p.from)} to ${shortDay(p.to)}`);

const LATE = { balancers: 'Load balancers', internet: 'Internet traffic' };

// lateText says what is recorded for less time than the days shown.
export const lateText = (h) => Object.entries(h.leftOut || {}).map(([kind, from]) => `${LATE[kind] || kind}: recorded since ${shortDay(from)}, and left out here until every day shown has it.`).join(' ');

// periodOf says in which of the compared periods a day is.
export function periodOf(h, day) {
  if (h.after && day >= h.after.from && day <= h.after.to) return 'after';
  if (h.before && day >= h.before.from && day <= h.before.to) return 'before';
  return '';
}

const partly = (d) => d.hours < 23;

// recordedText says which of the compared days were not recorded whole: their
// rate stands for the hours that are missing.
export function recordedText(h) {
  const filled = (h.before?.filled || 0) + (h.after?.filled || 0);
  const before = filled > 0 ? `${filled === 1 ? 'One of these days was' : `${filled} of these days were`} before this was installed, and worked out from Prometheus.` : '';
  return [partText(h), before].filter(Boolean).join(' ');
}

function partText(h) {
  const days = h.days.filter((d) => partly(d) && periodOf(h, d.day));
  if (days.length === 0) return '';
  if (days.length === 1) return `${shortDay(days[0].day)} was recorded for ${Math.round(days[0].hours)} of its 24 hours.`;
  return `${days.length} of these days were recorded only in part.`;
}

// Under this a day does not count: minDayHours in the backend.
const MIN_DAY_HOURS = 6;

// leftOutText says why the other days are not compared, or '' without any.
export function leftOutText(h, now = new Date()) {
  const today = now.toISOString().slice(0, 10);
  const days = h.days.filter((d) => !periodOf(h, d.day));
  if (days.length === 0) return '';
  const reasons = [
    days.some((d) => d.day !== today && d.hours < MIN_DAY_HOURS) && `recorded for less than ${MIN_DAY_HOURS} hours`,
    days.some((d) => d.day !== today && d.hours >= MIN_DAY_HOURS) && 'older',
    days.some((d) => d.day === today) && 'today, not over yet',
  ].filter(Boolean);
  return `not compared: ${reasons.join('; ')}`;
}

const sign = (v, money) => `${v < 0 ? '-' : '+'}${money(Math.abs(v))}`;
const PRICED = { balancer: 'Load balancer ', spot: 'Spot ' };

// pricesNote says how much of the change is other prices, not the cluster.
export function pricesNote(h, money) {
  const prices = h.prices || [];
  if (prices.length === 0) return '';
  const sum = prices.reduce((total, p) => total + p.change, 0);
  return `Because prices changed, not the cluster: ${sign(sum, money)} a month`;
}

// priceLine is one of those prices, as the average of the days compared.
export const priceLine = (p, money, perHour) => `${PRICED[p.what] || ''}${p.type}: ${perHour(p.before)} to ${perHour(p.after)} an hour on average (${p.after > p.before ? '+' : '-'}${Math.round(Math.abs(p.after / p.before - 1) * 100)}%), ${sign(p.change, money)} a month`;
