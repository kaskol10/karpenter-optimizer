import { describe, test, expect } from 'vitest';
import { ROAD_LENGTH, WIDTH, driveKm, foldParts, formatDrive, layoutRoad, roadPoint, tickStep } from './carbonRoad';

const part = (key, kgCO2e) => ({ key, label: key, kgCO2e });
const measure = (points) => points.slice(1).reduce((sum, [x, y], i) => sum + Math.hypot(x - points[i][0], y - points[i][1]), 0);

test('a carbon amount as a drive in a diesel car', () => {
  expect([0.05, 1, 21.4, 2140].map(formatDrive)).toEqual(['234 m', '4.7 km', '100 km', '10,000 km']);
});

test('the road has no jumps', () => {
  for (let d = 0; d < ROAD_LENGTH; d++) {
    const [a, b] = [roadPoint(d), roadPoint(d + 1)];
    const step = Math.hypot(a[0] - b[0], a[1] - b[1]);
    expect(step).toBeLessThan(1.001);
    expect(step).toBeGreaterThan(d + 1 < ROAD_LENGTH ? 0.99 : -1);
  }
});

describe('layoutRoad', () => {
  const layout = layoutRoad([part('small', 1), part('big', 20), part('none', 0), part('tiny', 0.01), part('mid', 5)]);
  const by = (key) => layout.stretches.find((s) => s.key === key);

  test('lengths are true, on the road and in the lanes', () => {
    expect(layout.stretches.map((s) => s.key)).toEqual(['small', 'big', 'tiny', 'mid']);
    layout.stretches.forEach((s) => {
      const expected = (s.kgCO2e / layout.total) * ROAD_LENGTH;
      expect(Math.abs(measure(s.road) - expected)).toBeLessThan(2.5); // the gap between two stretches
      expect(measure(s.lane) / measure(by('big').lane)).toBeCloseTo(s.kgCO2e / 20, 6);
      expect(s.road).toHaveLength(s.lane.length);
    });
  });

  test('lanes go from the longest down, from one start, inside the box', () => {
    expect([...layout.stretches].sort((a, b) => a.laneY - b.laneY).map((s) => s.key)).toEqual(['big', 'mid', 'small', 'tiny']);
    layout.stretches.forEach((s) => {
      expect(s.lane[0][0]).toBe(layout.laneStart);
      expect(s.laneEnd).toBeLessThan(WIDTH - 150);
    });
  });

  test('a stretch too short for its name has no label on the road', () => {
    expect(by('tiny').roadLabel).toBe(null);
    expect(by('big').roadLabel.text).toBe('big');
    const [idle] = layoutRoad([{ ...part('i', 1), label: 'a name far too long for its stretch', short: 'Idle' }, part('rest', 12)]).stretches;
    expect(idle.roadLabel.text).toBe('Idle');
  });

  test('nothing to draw without carbon', () => {
    expect(layoutRoad([part('none', 0)])).toBe(null);
  });
});

test('foldParts keeps the total and at most twelve', () => {
  const parts = Array.from({ length: 20 }, (_, i) => part(`p${i}`, i + 1));
  const out = foldParts(parts);
  expect(out).toHaveLength(12);
  expect(out[11].label).toBe('9 smaller ones');
  expect(out.reduce((s, p) => s + p.kgCO2e, 0)).toBe(210);
});

test('tickStep is round and gives few marks', () => {
  expect([175, 52, 3.2, 0.4].map((km) => tickStep(km, 5))).toEqual([50, 20, 1, 0.1]);
  expect(driveKm(-1)).toBe(0);
});
