// Gateway usage by day: who spent what, for GatewayCostHistory.jsx. Pure so
// it is tested on its own.

export const UNATTRIBUTED = '(unattributed)';
export const FLEET = 'Fleet'; // the label of a day without a split

// Series colours, largest first: Okabe-Ito, which people with any colour
// vision can tell apart. The last one is for a smaller name that is followed.
export const SERIES_COLORS = ['#0072b2', '#e69f00', '#009e73', '#d55e00', '#cc79a7', '#56b4e9'];
export const OTHERS_COLOR = '#94a3b8';
const MAX_SERIES = SERIES_COLORS.length - 1;

// The splits, coarsest names first: a team is easier to read than its keys.
const NAMED_ORDER = [['app', 'apps'], ['team', 'teams'], ['apikey', 'apiKeys']];

// namedSplit is the split to open on: the first that names who sent at least
// half of the tokens, else the one that names most. null when none has a name.
export function namedSplit(gateway) {
  const shares = NAMED_ORDER.map(([key, field]) => {
    let named = 0;
    let all = 0;
    (gateway?.[field] || []).forEach((row) => {
      const tokens = Number(row.tokensTotal) || 0;
      all += tokens;
      if (row.name !== UNATTRIBUTED) named += tokens;
    });
    return { key, share: all > 0 ? named / all : 0 };
  });
  const best = shares.find((s) => s.share >= 0.5) || shares.reduce((a, b) => (b.share > a.share ? b : a));
  return best.share > 0 ? best.key : null;
}

// allUnattributed says whether a split has rows but no name in any of them.
export function allUnattributed(rows) {
  return rows.length > 0 && rows.every((r) => r.name === UNATTRIBUTED);
}

// usageByDay turns the days of /serving/gateway/history into chart rows:
//   names:  every name, largest first by the metric over all days
//   series: [{key, name, color, sum, days}] the largest ones, the followed one
//           (first, so that it stands on the axis) and one for the others
//   rows:   [{day, today, spend, tokens, total, top, topShare, values: {key: n}}]
//   total:  the metric over all days
export function usageByDay(history, { metric = 'spend', follow = null, today = new Date().toISOString().slice(0, 10) } = {}) {
  const days = new Map();
  const totals = new Map();
  (Array.isArray(history) ? history : []).forEach((d) => {
    const name = d.value || FLEET;
    if (!days.has(d.day)) days.set(d.day, new Map());
    const cell = days.get(d.day).get(name) || { spend: 0, tokens: 0 };
    cell.spend += Number(d.spend) || 0;
    cell.tokens += Number(d.tokens) || 0;
    days.get(d.day).set(name, cell);
    totals.set(name, (totals.get(name) || 0) + (Number(d[metric]) || 0));
  });
  // The total of the fleet next to the names would count everything twice.
  if (totals.size > 1) totals.delete(FLEET);

  const names = [...totals.keys()].sort((a, b) => totals.get(b) - totals.get(a) || a.localeCompare(b));
  // One name too many is shown, not called "1 other".
  const largest = names.slice(0, names.length === MAX_SERIES + 1 ? names.length : MAX_SERIES);
  const kept = follow && totals.has(follow) && !largest.includes(follow) ? [...largest, follow] : largest;
  const folded = names.filter((n) => !kept.includes(n));

  const rows = [...days.keys()].sort().map((day) => {
    const cells = days.get(day);
    const row = { day, today: day === today, spend: 0, tokens: 0, total: 0, top: null, topShare: 0, values: {} };
    let most = 0;
    names.forEach((name) => {
      const cell = cells.get(name);
      if (!cell) return;
      row.spend += cell.spend;
      row.tokens += cell.tokens;
      row.total += cell[metric];
      const key = kept.includes(name) ? `s${kept.indexOf(name)}` : 'others';
      row.values[key] = (row.values[key] || 0) + cell[metric];
      if (cell[metric] > most) {
        most = cell[metric];
        row.top = name;
      }
    });
    if (row.total > 0) row.topShare = (most / row.total) * 100;
    return row;
  });

  const daysWith = (key) => rows.filter((r) => r.values[key] > 0).length;
  const series = kept.map((name, i) => ({ key: `s${i}`, name, color: SERIES_COLORS[i], sum: totals.get(name), days: daysWith(`s${i}`) }));
  if (follow) series.sort((a, b) => Number(b.name === follow) - Number(a.name === follow));
  if (folded.length > 0) {
    series.push({ key: 'others', name: `${folded.length} others`, color: OTHERS_COLOR, sum: folded.reduce((n, name) => n + totals.get(name), 0), days: daysWith('others'), others: true });
  }
  return { names, folded, series, rows, total: names.reduce((n, name) => n + totals.get(name), 0) };
}

// shareText never says 0% of something that is there.
export function shareText(part, total) {
  if (!(total > 0) || !(part > 0)) return '0%';
  const pct = (part / total) * 100;
  return pct < 1 ? '<1%' : `${Math.round(pct)}%`;
}
