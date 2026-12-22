// Geometry of the CarbonRoad: a footprint as a drive. Each part is a stretch
// of one winding road, as long as a car drives for that carbon, or a lane of
// its own next to the others.

// CAR_KG_PER_KM is the fuel of an average diesel car, one person on board,
// without building the car: ADEME, Impact CO2 (impactco2.fr), read 2026-12.
export const CAR_KG_PER_KM = 0.214;

export const driveKm = (kg) => Math.max(kg, 0) / CAR_KG_PER_KM;

// formatDrive writes a carbon amount as the distance that car drives for it.
export const formatDrive = (kg) => formatKm(driveKm(kg));

export function formatKm(km) {
  if (km >= 10) return `${Math.round(km).toLocaleString('en-US')} km`;
  if (km >= 1) return `${Number(km.toFixed(1))} km`;
  return `${Math.round(km * 1000)} m`;
}

export const WIDTH = 712;
const LEFT = 80; // where the bends begin
const RIGHT = 610;
const START = 20;
const END = 690;
const BEND = 50;
const ROWS = [40, 140, 240];
const TURN = Math.PI * BEND;
export const ROAD_HEIGHT = 292;
export const LANE_PITCH = 32;
const CHAR = 6.7; // width of a character at 12px, generous

// The straight rows of the road, by distance from the start.
const STRAIGHTS = [
  { from: 0, to: RIGHT - START, y: ROWS[0], x: (d) => START + d },
  { from: RIGHT - START + TURN, to: 2 * RIGHT - START - LEFT + TURN, y: ROWS[1], x: (d) => 2 * RIGHT - START + TURN - d },
  { from: 2 * RIGHT - START - LEFT + 2 * TURN, to: 2 * RIGHT - START - 2 * LEFT + END + 2 * TURN, y: ROWS[2], x: (d) => d - (2 * RIGHT - START - 2 * LEFT + 2 * TURN) },
];
export const ROAD_LENGTH = STRAIGHTS[2].to;

// roadPoint returns the middle of the road at a distance from its start.
export function roadPoint(distance) {
  const d = Math.min(Math.max(distance, 0), ROAD_LENGTH);
  const row = STRAIGHTS.find((s) => d >= s.from && d <= s.to);
  if (row) return [row.x(d), row.y];
  const right = d < STRAIGHTS[1].from;
  const angle = (d - (right ? STRAIGHTS[0].to : STRAIGHTS[1].to)) / BEND;
  const side = right ? 1 : -1;
  return [(right ? RIGHT : LEFT) + side * BEND * Math.sin(angle), (right ? 90 : 190) - BEND * Math.cos(angle)];
}

const MAX_PARTS = 12;

// foldParts drops empty parts and merges the smallest ones when there are
// too many to tell apart.
export function foldParts(parts) {
  const shown = parts.filter((p) => p.kgCO2e > 0);
  if (shown.length <= MAX_PARTS) return shown;
  const bySize = [...shown].sort((a, b) => b.kgCO2e - a.kgCO2e);
  const kept = new Set(bySize.slice(0, MAX_PARTS - 1));
  const rest = bySize.slice(MAX_PARTS - 1);
  return [
    ...shown.filter((p) => kept.has(p)),
    { key: 'folded', label: `${rest.length} smaller ones`, kind: 'other', kgCO2e: rest.reduce((sum, p) => sum + p.kgCO2e, 0) },
  ];
}

// tickStep returns a round distance that fits in `km` at most `most` times.
export function tickStep(km, most) {
  const raw = km / most;
  const power = 10 ** Math.floor(Math.log10(raw));
  return [1, 2, 2.5, 5, 10].map((n) => n * power).find((step) => step >= raw * 0.999);
}

const clip = (text, chars) => (text.length > chars ? `${text.slice(0, chars - 1)}…` : text);
const POINTS = 240; // per stretch: the bends must look round

// layoutRoad places every part on the road, in the order given, and in its
// lane, longest first. Both use the true length: a stretch is never made
// longer to be seen. `road` and `lane` have the same number of points, so one
// can move into the other.
export function layoutRoad(parts) {
  const shown = foldParts(parts);
  if (shown.length === 0) return null;
  const total = shown.reduce((sum, p) => sum + p.kgCO2e, 0);
  const lanes = [...shown].sort((a, b) => b.kgCO2e - a.kgCO2e);
  const nameChars = Math.min(29, Math.max(...shown.map((p) => p.label.length)));
  const laneStart = nameChars * CHAR + 14;
  const laneScale = (WIDTH - laneStart - 160) / lanes[0].kgCO2e;

  let at = 0;
  const stretches = shown.map((p) => {
    const from = at;
    const length = (p.kgCO2e / total) * ROAD_LENGTH;
    at += length;
    const gap = Math.min(1, length / 4);
    const y = lanes.indexOf(p) * LANE_PITCH + 18;
    const laneEnd = laneStart + p.kgCO2e * laneScale;
    const road = [];
    const lane = [];
    for (let i = 0; i <= POINTS; i++) {
      road.push(roadPoint(from + gap + ((length - 2 * gap) * i) / POINTS));
      lane.push([laneStart + ((laneEnd - laneStart) * i) / POINTS, y]);
    }
    return { ...p, share: p.kgCO2e / total, road, lane, laneEnd, laneY: y, laneLabel: clip(p.label, nameChars), roadLabel: labelSpot(p, from, at) };
  });

  const km = driveKm(total);
  const roadStep = tickStep(km, 5);
  const roadTicks = [];
  for (let k = roadStep; k < km; k += roadStep) {
    const d = (k / km) * ROAD_LENGTH;
    // Not in a bend, and not on top of the total at the end.
    if (STRAIGHTS.some((s) => d >= s.from && d <= s.to) && d < ROAD_LENGTH - 80) {
      const [x, y] = roadPoint(d);
      roadTicks.push({ label: formatKm(k), x, y });
    }
  }
  const longest = driveKm(lanes[0].kgCO2e);
  const laneStep = tickStep(longest, 5);
  const laneTicks = [];
  for (let k = 0; k <= longest * 1.001; k += laneStep) {
    laneTicks.push({ label: k === 0 ? '0' : formatKm(k), x: laneStart + k * CAR_KG_PER_KM * laneScale });
  }
  return { total, stretches, laneStart, roadTicks, laneTicks, lanesHeight: lanes.length * LANE_PITCH + 4 };
}

// labelSpot returns where a stretch's name goes on the road: under its
// longest straight piece, or nowhere when the name is wider than that.
function labelSpot(part, from, to) {
  return spotFor(part.label, part, from, to) || (part.short ? spotFor(part.short, part, from, to) : null);
}

function spotFor(text, part, from, to) {
  const width = Math.max(text.length, formatDrive(part.kgCO2e).length) * CHAR;
  let best = null;
  for (const s of STRAIGHTS) {
    const a = Math.max(from, s.from);
    const b = Math.min(to, s.to);
    if (b - a >= width && (!best || b - a > best.length)) best = { length: b - a, x: s.x((a + b) / 2), y: s.y };
  }
  return best && { text, x: best.x, y: best.y };
}
