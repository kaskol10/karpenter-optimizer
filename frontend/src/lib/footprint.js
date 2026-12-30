import { outOf100 } from './costs';

// Helpers for the two footprint cards: what the provider reports
// (/api/v1/footprint) and the estimate for AWS nodes
// (/api/v1/footprint/estimate). Nothing is computed here, only
// formatted.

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

// averagePower is the mean draw of an amount of energy over whole days, as
// "412 W" or "1.24 kW".
export function averagePower(kWh, days) {
  if (!(kWh > 0) || !(days > 0)) return '0 W';
  const watts = (kWh * 1000) / (days * 24);
  return watts < 1000 ? `${watts.toFixed(0)} W` : `${trim(watts / 1000)} kW`;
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

// GPU_MODEL_COLORS is one teal ramp, darkest for the model holding most.
// Idle capacity and days without placement are greys, so they never read as
// a model.
export const GPU_MODEL_COLORS = ['#134e4a', '#0f766e', '#0d9488', '#14b8a6', '#2dd4bf', '#5eead4'];
export const GPU_IDLE_COLOR = '#cbd5e1';
export const GPU_UNATTRIBUTED_COLOR = '#e2e8f0';

// gpuModelSegments turns the per-model split of the GPU footprint into the
// rows the card draws: the models (largest first, as the API sends them),
// then idle capacity, then what could not be split. Each carries its share
// of the provider's GPU figure, and every row with nothing in it is dropped.
export function gpuModelSegments(gpuModels) {
  if (!gpuModels) return [];
  const total = gpuModels.total?.kgCO2e || 0;
  const share = (kg) => (total > 0 ? kg / total : 0);
  const out = (gpuModels.byModel || []).map((m, i) => ({
    key: `model:${m.model}`,
    kind: 'model',
    label: m.model,
    kgCO2e: m.kgCO2e,
    m3Water: m.m3Water,
    gpuShare: m.gpuShare,
    share: share(m.kgCO2e),
    color: GPU_MODEL_COLORS[Math.min(i, GPU_MODEL_COLORS.length - 1)],
  }));
  const extra = (kind, label, impact, color) => {
    if (impact && impact.kgCO2e > 0) {
      out.push({ key: kind, kind, label, kgCO2e: impact.kgCO2e, m3Water: impact.m3Water, gpuShare: null, share: share(impact.kgCO2e), color });
    }
  };
  extra('idle', 'Idle GPU capacity', gpuModels.idle, GPU_IDLE_COLOR);
  extra('unattributed', 'Before placement was recorded', gpuModels.unattributed, GPU_UNATTRIBUTED_COLOR);
  return out;
}

// categoryKind is what a product category is drawn as.
function categoryKind(name) {
  if (/storage/i.test(name || '')) return 'storage';
  if (/instance|server|compute|metal/i.test(name || '')) return 'compute';
  return 'other';
}

// footprintParts lists what the provider's total is made of: its product
// categories, with the GPU instance types taken out of theirs and shown as
// the models that held them, idle capacity and what could not be split.
// Nothing is counted twice. Groups go from the heaviest down.
export function footprintParts(data) {
  if (!data) return [];
  const gpu = gpuModelSegments(data.gpuModels);
  const gpuSkus = new Set(gpu.length > 0 ? data.gpuModels.skus : []);
  const taken = {};
  (data.bySku || []).forEach((s) => {
    if (gpuSkus.has(s.name)) taken[s.category] = (taken[s.category] || 0) + s.kgCO2e;
  });
  const groups = (data.byCategory || []).map((c) => {
    const gpuKg = taken[c.name] || 0;
    const rest = c.kgCO2e - gpuKg;
    const label = categoryLabel(c.name);
    return [{ key: `category:${c.name}`, label: gpuKg > 0 ? `Other ${label.toLowerCase()}` : label, kind: categoryKind(c.name), kgCO2e: rest > c.kgCO2e * 1e-6 ? rest : 0 }];
  });
  const kinds = { model: 'compute', idle: 'idle', unattributed: 'other' };
  const short = { idle: 'Idle GPU', unattributed: 'Not recorded' };
  if (gpu.length > 0) groups.push(gpu.map((s) => ({ key: s.key, label: s.label, short: short[s.kind], kind: kinds[s.kind], kgCO2e: s.kgCO2e, zoom: true })));
  const weight = (group) => group.reduce((sum, p) => sum + p.kgCO2e, 0);
  return groups.sort((a, b) => weight(b) - weight(a)).flat().filter((p) => p.kgCO2e > 0);
}

// estimateParts lists the estimate per instance type, with the region only
// when there is more than one.
export function estimateParts(byInstanceType) {
  const types = byInstanceType || [];
  const manyRegions = new Set(types.map((i) => i.region)).size > 1;
  return types.map((i) => ({
    key: `${i.instanceType}/${i.region}`,
    label: manyRegions ? `${i.instanceType}, ${i.region}` : i.instanceType,
    kind: 'estimate',
    kgCO2e: i.kgCO2e,
  }));
}

const carbonParts = (c) => ({
  costPerMonth: c.kgPerMonth, usedPerMonth: c.usedKgPerMonth, idlePerMonth: c.idleKgPerMonth, gpuIdlePerMonth: c.gpuIdleKgPerMonth, unmeasuredPerMonth: c.unmeasuredKgPerMonth,
});

// carbonBill gives the split of /footprint/workloads the shape of /costs, so
// that the same bar draws both. The amounts are kilograms.
export const carbonBill = (data) => ({
  ...carbonParts(data), freePerMonth: data.freeKgPerMonth, unusedVolumesPerMonth: 0, unsplitPerMonth: data.unsplitKgPerMonth,
});

// carbonCosts is all of /footprint/workloads in the shape of /costs, for the map
// of who holds it. Its free room is not known by NodePool.
export function carbonCosts(data) {
  const byName = new Map();
  data.workloads.forEach((w) => byName.set(w.namespace, [...(byName.get(w.namespace) || []), { name: w.name, ...carbonParts(w) }]));
  const add = (workloads) => workloads.reduce((sum, w) => Object.fromEntries(Object.keys(sum).map((k) => [k, sum[k] + (w[k] || 0)])), carbonParts({ kgPerMonth: 0, usedKgPerMonth: 0, idleKgPerMonth: 0, gpuIdleKgPerMonth: 0, unmeasuredKgPerMonth: 0 }));
  return {
    ...carbonBill(data),
    namespaces: [...byName].map(([name, workloads]) => ({ name, workloads, ...add(workloads), unusedVolumesPerMonth: 0 })),
    freeRoom: [{ nodePool: '', label: 'Free room on nodes', costPerMonth: data.freeKgPerMonth }],
  };
}

// carbonHeadline says how much of the footprint is for work that was done.
export function carbonHeadline(data) {
  const share = outOf100(carbonBill(data));
  return `≈ ${formatCarbon(data.kgPerMonth)} CO₂e a month at today's size${share == null ? '' : `, ${share}% of it for what is really used`}`;
}

// formatShare writes a 0..1 fraction as a percentage.
export function formatShare(fraction) {
  if (!Number.isFinite(fraction) || fraction <= 0) return '0%';
  const pct = fraction * 100;
  return pct < 1 ? '<1%' : `${pct.toFixed(0)}%`;
}

// notEstimatedReason says why node hours are outside the estimate.
export function notEstimatedReason(reason) {
  switch (reason) {
    case 'unknown_instance_type':
      return 'Prometheus does not say what instance type it was';
    case 'no_hardware_profile':
      return 'Boavizta has no profile for this type';
    case 'no_daily_grid_data':
      return 'no daily grid data for this region';
    case 'grid_data_missing':
      return 'grid data was not published for some days';
    default:
      return reason;
  }
}

// estimateProblem says in words why the newest days are not estimated yet, who
// did not answer and when it is tried again. The raw error is shown apart.
export function estimateProblem({ error = '', lastDay, retryAt, byDay = [] }) {
  const who = error.startsWith('energy-charts')
    ? 'energy-charts.info, which says how the electricity of the country was made, gave no answer'
    : error.startsWith('boavizta')
      ? 'the BoaviztAPI server, which knows the hardware, gave no answer'
      : 'the last try failed';
  const at = retryAt ? new Date(retryAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : '';
  const again = `It is tried again ${at ? `at ${at}` : 'later'}.`;
  if (!lastDay) return `Nothing is estimated yet: ${who}. ${again}`;
  if (byDay.some((d) => d.provisional)) return `Days after ${lastDay} are provisional: ${who}. ${again}`;
  return `Days after ${lastDay} may be missing: ${who}. ${again} The days shown are not affected.`;
}
