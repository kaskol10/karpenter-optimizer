// Helpers for "What changed" on the Costs page (GET /costs/history).

const UNITS = { workload: ['pod', 'pods'], free: ['node', 'nodes'], volumes: ['volume', 'volumes'] };

export function moveName(m) {
  if (m.kind === 'free') return `Free room, ${m.name || 'nodes without a NodePool'}`;
  if (m.kind === 'volumes') return 'Volumes no pod uses';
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
  if (m.unitsBefore > 0 && Math.abs(m.unitsAfter - m.unitsBefore) >= Math.max(0.1, m.unitsBefore * 0.1)) {
    const after = amount(m.unitsAfter);
    return `${amount(m.unitsBefore)} to ${after} ${after === '1' ? one : many} on average`;
  }
  const more = m.change > 0;
  if (m.kind === 'free') return `as many nodes, pods hold ${more ? 'less' : 'more'} of them or the price changed`;
  if (m.kind === 'volumes') return `as many volumes, ${more ? 'larger' : 'smaller'} ones`;
  return `as many pods, each ${more ? 'holds more or costs more' : 'holds less or costs less'}`;
}

const dayText = (day, options) => new Date(`${day}T00:00:00Z`).toLocaleDateString('en-US', { timeZone: 'UTC', ...options });
export const shortDay = (day) => dayText(day, { month: 'short', day: 'numeric' });
export const longDay = (day) => dayText(day, { weekday: 'short', month: 'short', day: 'numeric' });

const count = (n) => (n === 1 ? 'day' : `${n} days`);

// changeHeadline compares the two periods in one line.
export function changeHeadline(h, money) {
  const change = h.after.costPerMonth - h.before.costPerMonth;
  const share = h.before.costPerMonth > 0 ? Math.abs(change) / h.before.costPerMonth : 0;
  if (share < 0.01) return 'The cost has not changed';
  return `${change > 0 ? 'Up' : 'Down'} ${money(Math.abs(change))} a month (${Math.round(share * 100)}%)`;
}

export const comparedText = (h) => `The last ${count(h.after.days)} (${range(h.after)}) against the ${count(h.before.days)} before (${range(h.before)}), at their rate per month.${h.after.days < 7 ? ' Less than a week each, so weekends weigh in.' : ''}`;

export const range = (p) => (p.from === p.to ? shortDay(p.from) : `${shortDay(p.from)} to ${shortDay(p.to)}`);

// periodOf says in which of the compared periods a day is.
export function periodOf(h, day) {
  if (h.after && day >= h.after.from && day <= h.after.to) return 'after';
  if (h.before && day >= h.before.from && day <= h.before.to) return 'before';
  return '';
}
