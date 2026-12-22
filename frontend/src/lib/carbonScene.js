// Geometry of the CarbonScene: each part of a footprint as a bubble holding
// the gas at its real size, piled on the ground next to something familiar.

// CO2_M3_PER_KG is the volume of a kilogram of CO2 as a gas at 25 °C and
// normal pressure: 24.465 L/mol over 44.01 g/mol.
export const CO2_M3_PER_KG = 24.465 / 44.01;

export const gasVolume = (kg) => Math.max(kg, 0) * CO2_M3_PER_KG;

// bubbleRadius is the radius in metres of a sphere holding that gas.
export const bubbleRadius = (kg) => Math.cbrt((3 * gasVolume(kg)) / (4 * Math.PI));

// CAR_KG_PER_KM is the fuel of an average diesel car, one person on board,
// without building the car: ADEME, Impact CO2 (impactco2.fr), read 2026-12.
export const CAR_KG_PER_KM = 0.214;

// formatDrive writes a carbon amount as the distance that car drives for it.
export function formatDrive(kg) {
  const km = Math.max(kg, 0) / CAR_KG_PER_KM;
  if (km >= 10) return `${Math.round(km).toLocaleString('en-US')} km`;
  if (km >= 1) return `${km.toFixed(1)} km`;
  return `${Math.round(km * 1000)} m`;
}

// REFERENCES are what the pile is compared with, tallest first. `width` is
// the room each takes, in metres.
export const REFERENCES = [
  { kind: 'building', name: 'building', size: '30 m', height: 30, width: 16 },
  { kind: 'person', name: 'person', size: '1.70 m', height: 1.7, width: 0.6 },
  { kind: 'ball', name: 'football', size: '22 cm', height: 0.22, width: 0.22 },
];

// pickReference returns the tallest one the pile is not lost beside.
export function pickReference(pileHeight) {
  return REFERENCES.find((r) => pileHeight >= r.height * 0.3) || REFERENCES[REFERENCES.length - 1];
}

const EPS = 1e-9;

// packBubbles piles circles on the ground (y = 0, up is positive) in the
// order given. Each goes to the free place nearest the middle of the ground
// that touches either the ground and a bubble, or two bubbles. The order is
// kept, so a pile of days grows in time. O(n³): meant for a few dozen.
export function packBubbles(radii) {
  const placed = [];
  for (const r of radii) {
    if (placed.length === 0) {
      placed.push({ x: 0, y: r, r });
      continue;
    }
    const spots = [];
    placed.forEach((a, i) => {
      const dx = Math.sqrt(Math.max((a.r + r) ** 2 - (a.y - r) ** 2, 0));
      if (Math.abs(a.y - r) <= a.r + r) spots.push([a.x - dx, r], [a.x + dx, r]);
      for (let j = i + 1; j < placed.length; j++) spots.push(...touchingBoth(a, placed[j], r));
    });
    let best = null;
    let bestDistance = Infinity;
    for (const [x, y] of spots) {
      const distance = x * x + y * y;
      if (y < r - EPS || distance >= bestDistance) continue;
      if (placed.every((p) => (p.x - x) ** 2 + (p.y - y) ** 2 >= (p.r + r) ** 2 * (1 - 1e-6))) {
        best = { x, y, r };
        bestDistance = distance;
      }
    }
    placed.push(best);
  }
  return placed;
}

// touchingBoth returns the centres of the circles of radius r tangent to a
// and b.
function touchingBoth(a, b, r) {
  const dx = b.x - a.x;
  const dy = b.y - a.y;
  const d = Math.hypot(dx, dy);
  const ra = a.r + r;
  const rb = b.r + r;
  if (d < EPS || d > ra + rb) return [];
  const t = (ra * ra - rb * rb + d * d) / (2 * d);
  const h = Math.sqrt(Math.max(ra * ra - t * t, 0));
  const mx = a.x + (t * dx) / d;
  const my = a.y + (t * dy) / d;
  return [
    [mx + (h * dy) / d, my - (h * dx) / d],
    [mx - (h * dy) / d, my + (h * dx) / d],
  ];
}

const MAX_DAYS = 31;

// dayParts makes one part per day, or per seven days when the period is long,
// so the pile stays countable.
export function dayParts(byDay) {
  const days = (byDay || []).filter((d) => d.kgCO2e > 0);
  if (days.length <= MAX_DAYS) return days.map((d) => ({ key: d.day, label: d.day.slice(5), kgCO2e: d.kgCO2e }));
  const out = [];
  for (let i = 0; i < days.length; i += 7) {
    const week = days.slice(i, i + 7);
    out.push({
      key: week[0].day,
      label: `${week[0].day.slice(5)} → ${week[week.length - 1].day.slice(5)}`,
      kgCO2e: week.reduce((sum, d) => sum + d.kgCO2e, 0),
    });
  }
  return out;
}

// layoutScene places the reference and the pile in a width x height box, both
// at the same scale. `sorted` keeps the parts' order (time) or not (largest
// at the bottom).
export function layoutScene(parts, { width, height, chronological = false }) {
  const shown = parts.filter((p) => p.kgCO2e > 0);
  if (shown.length === 0) return null;
  const order = chronological ? shown : [...shown].sort((a, b) => b.kgCO2e - a.kgCO2e);
  const pile = packBubbles(order.map((p) => bubbleRadius(p.kgCO2e)));
  const left = Math.min(...pile.map((c) => c.x - c.r));
  const right = Math.max(...pile.map((c) => c.x + c.r));
  const top = Math.max(...pile.map((c) => c.y + c.r));
  const reference = pickReference(top);
  const gap = Math.max(reference.width, right - left) * 0.12;
  const metresWide = reference.width + gap + (right - left);
  const scale = Math.min(width / metresWide, height / Math.max(top, reference.height));
  const x0 = (width - metresWide * scale) / 2;
  return {
    scale,
    reference: { ...reference, x: x0, width: reference.width * scale, height: reference.height * scale },
    bubbles: order.map((part, i) => ({
      ...part,
      cx: x0 + (reference.width + gap + pile[i].x - left) * scale,
      cy: height - pile[i].y * scale,
      r: pile[i].r * scale,
    })),
  };
}

// formatVolume writes cubic metres of gas, in litres below one.
export function formatVolume(m3) {
  if (m3 >= 10) return `${Math.round(m3).toLocaleString('en-US')} m³`;
  if (m3 >= 1) return `${m3.toFixed(1)} m³`;
  return `${(m3 * 1000).toFixed(m3 >= 0.01 ? 0 : 1)} L`;
}
