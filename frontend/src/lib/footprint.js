// Helpers for the provider-reported footprint card (/api/v1/footprint).
// Nothing here estimates anything: it only formats what the provider gave.

const DAY_MS = 24 * 60 * 60 * 1000;
const iso = (d) => d.toISOString().slice(0, 10);

export const FOOTPRINT_PERIODS = [
  { value: 'month', label: 'This month' },
  { value: 'last-month', label: 'Last month' },
  { value: '90d', label: 'Last 90 days' },
];

// periodParams turns a period into the endpoint's query (UTC days).
export function periodParams(period, now = new Date()) {
  if (period === 'last-month') {
    const d = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() - 1, 1));
    return { month: iso(d).slice(0, 7) };
  }
  if (period === '90d') {
    return { from: iso(new Date(now.getTime() - 89 * DAY_MS)), to: iso(now) };
  }
  return { month: iso(now).slice(0, 7) };
}

// formatCarbon writes kilograms of CO2e in the unit that keeps two or three
// significant digits: grams below one kilogram, tonnes from a thousand.
export function formatCarbon(kg) {
  if (!Number.isFinite(kg) || kg <= 0) return '0 g';
  if (kg < 1) return `${trim(kg * 1000)} g`;
  if (kg < 1000) return `${trim(kg)} kg`;
  return `${trim(kg / 1000)} t`;
}

// formatWater writes cubic metres as litres below one cubic metre.
export function formatWater(m3) {
  if (!Number.isFinite(m3) || m3 <= 0) return '0 L';
  if (m3 < 1) return `${trim(m3 * 1000)} L`;
  return `${trim(m3)} m³`;
}

function trim(n) {
  if (n >= 100) return n.toFixed(0);
  if (n >= 10) return n.toFixed(1);
  return n.toFixed(2);
}

// categoryLabel makes a provider's category readable: "block_storage"
// becomes "Block storage". Unknown and empty categories stay visible.
export function categoryLabel(name) {
  if (!name) return 'Other';
  const words = name.replace(/[_-]+/g, ' ').trim();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// providerLabel capitalises the provider's identifier ("scaleway").
export function providerLabel(name) {
  return name ? name.charAt(0).toUpperCase() + name.slice(1) : 'the cloud provider';
}

// dailySeries fills the days between the first and last reported day, so a
// day the provider reported nothing for shows as a gap, not as a jump.
export function dailySeries(byDay) {
  if (!byDay || byDay.length === 0) return [];
  const have = new Map(byDay.map((d) => [d.day, d]));
  const out = [];
  const end = Date.parse(`${byDay[byDay.length - 1].day}T00:00:00Z`);
  for (let t = Date.parse(`${byDay[0].day}T00:00:00Z`); t <= end; t += DAY_MS) {
    const day = iso(new Date(t));
    const d = have.get(day);
    out.push({ day, kgCO2e: d ? d.kgCO2e : 0, m3Water: d ? d.m3Water : 0, reported: Boolean(d) });
  }
  return out;
}
