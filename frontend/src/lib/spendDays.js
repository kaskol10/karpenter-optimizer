// Who made each day cost what it did, for the day chart of Spend (series of
// GET /costs/spent).
import { moveName } from './costHistory';
import { SERIES_COLORS, OTHERS_COLOR } from './gatewayHistory';

const LEAST = 0.005; // money nobody would see

// dayStack is the parts of the bars, from the bottom up, each with what it cost
// on every day. Empty when there is only one: then a bar says it all.
export function dayStack({ days, series }, group) {
  const lines = (group === 'namespace' ? series?.namespaces : series?.workloads) || [];
  const parts = lines.map((l, i) => ({
    key: `${l.kind || ''}/${l.namespace}/${l.name || ''}`,
    name: group === 'namespace' ? l.namespace : moveName(l),
    namespace: group === 'namespace' ? '' : l.namespace,
    color: SERIES_COLORS[i],
    values: l.days,
  }));
  const free = series?.free;
  const rest = days.map((d, i) => Math.max(d.cost - parts.reduce((sum, p) => sum + p.values[i], 0) - (free?.[i] || 0), 0));
  parts.push({ key: 'others', name: 'Everything else', color: OTHERS_COLOR, values: rest });
  if (free) parts.push({ key: 'free', name: 'Free room on nodes', free: true, values: free });
  const seen = parts.filter((p) => p.values.reduce((a, b) => a + b, 0) >= LEAST);
  return series && seen.length > 1 ? seen : [];
}

// dayLegend is the same parts with what they cost on one day, or on all of them.
export const dayLegend = (stack, index) => stack.map((p) => ({ ...p, cost: index >= 0 ? p.values[index] : p.values.reduce((a, b) => a + b, 0) }));
