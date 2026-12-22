import { describe, test, expect } from 'vitest';
import { bubbleRadius, dayParts, formatDrive, formatVolume, gasVolume, layoutScene, packBubbles, pickReference } from './carbonScene';

describe('gas volume', () => {
  test('a kilogram of CO2 is about 0.556 m³, a ball 1.02 m across', () => {
    expect(gasVolume(1)).toBeCloseTo(0.556, 3);
    expect(bubbleRadius(1) * 2).toBeCloseTo(1.02, 2);
    // Eight times the carbon is twice as wide.
    expect(bubbleRadius(8)).toBeCloseTo(bubbleRadius(1) * 2, 9);
  });

  test('is written in litres below one cubic metre', () => {
    expect([formatVolume(0.0042), formatVolume(0.15), formatVolume(2.34), formatVolume(1234.5)]).toEqual(['4.2 L', '150 L', '2.3 m³', '1,235 m³']);
  });
});

test('a carbon amount as a drive in a diesel car', () => {
  expect([formatDrive(0.05), formatDrive(1), formatDrive(21.4), formatDrive(2140)]).toEqual(['234 m', '4.7 km', '100 km', '10,000 km']);
});

describe('packBubbles', () => {
  test('nothing overlaps, sinks or floats', () => {
    const radii = [3, 1, 2, 0.1, 1.5, 2.5, 0.7, 0.7, 3, 0.05, 1, 1, 1, 2, 0.4];
    const pile = packBubbles(radii);
    expect(pile.map((c) => c.r)).toEqual(radii);
    pile.forEach((a, i) => {
      expect(a.y).toBeGreaterThanOrEqual(a.r - 1e-6);
      const touching = pile.some((b, j) => j !== i && Math.abs(Math.hypot(a.x - b.x, a.y - b.y) - a.r - b.r) < 1e-3);
      expect(touching || i === 0).toBe(true);
      pile.slice(i + 1).forEach((b) => expect(Math.hypot(a.x - b.x, a.y - b.y)).toBeGreaterThan((a.r + b.r) * 0.999));
    });
  });
});

describe('layoutScene', () => {
  test('keeps one scale, everything inside the box, and the size true', () => {
    const parts = [{ key: 'a', kgCO2e: 1 }, { key: 'b', kgCO2e: 20 }, { key: 'zero', kgCO2e: 0 }];
    const s = layoutScene(parts, { width: 600, height: 280 });
    expect(s.bubbles.map((b) => b.key)).toEqual(['b', 'a']);
    expect(s.reference.kind).toBe('person');
    expect(s.reference.height / 1.7).toBeCloseTo(s.scale, 9);
    s.bubbles.forEach((b) => {
      expect(b.r / s.scale).toBeCloseTo(bubbleRadius(b.kgCO2e), 9);
      expect(b.cx - b.r).toBeGreaterThan(s.reference.x + s.reference.width);
      expect(b.cx + b.r).toBeLessThanOrEqual(600.001);
      expect(b.cy - b.r).toBeGreaterThanOrEqual(-0.001);
    });
    expect(layoutScene([], { width: 1, height: 1 })).toBe(null);
  });

  test('compares with something of its own size', () => {
    expect([pickReference(0.05), pickReference(2), pickReference(40)].map((r) => r.kind)).toEqual(['ball', 'person', 'building']);
  });
});

describe('dayParts', () => {
  const days = (n) => Array.from({ length: n }, (_, i) => ({ day: new Date(Date.UTC(2026, 0, 1 + i)).toISOString().slice(0, 10), kgCO2e: 1 }));
  test('one part per day, one per week when there are many', () => {
    expect(dayParts(days(31))).toHaveLength(31);
    const weeks = dayParts(days(90));
    expect(weeks).toHaveLength(13);
    expect(weeks[0]).toEqual({ key: '2026-01-01', label: '01-01 → 01-07', kgCO2e: 7 });
    expect(weeks.reduce((s, w) => s + w.kgCO2e, 0)).toBe(90);
  });
});
