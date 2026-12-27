import { describe, expect, test } from 'vitest';
import { outOf100, percent, slices, tilesOf, treemap, workloadRows } from './costs';

const w = (name, used, idle, unmeasured = 0) => ({ name, usedPerMonth: used, idlePerMonth: idle, unmeasuredPerMonth: unmeasured, costPerMonth: used + idle + unmeasured });
const data = {
  costPerMonth: 100, usedPerMonth: 30, idlePerMonth: 30, unmeasuredPerMonth: 5, freePerMonth: 30, unusedVolumesPerMonth: 5, unsplitPerMonth: 0,
  namespaces: [
    { ...w('shop', 30, 10), unusedVolumesPerMonth: 5, workloads: [w('web', 25, 1), w('db', 5, 9)] },
    { ...w('', 0, 20, 5), unusedVolumesPerMonth: 0, workloads: [w('batch', 0, 20), w('probe', 0, 0, 5), w('nothing', 0, 0)] },
  ],
  freeRoom: [{ nodePool: 'general', costPerMonth: 30 }, { nodePool: '', costPerMonth: 0 }],
};

describe('costs', () => {
  test('slices leave out what has no amount', () => {
    expect(slices(data).map((s) => s.id)).toEqual(['used', 'idle', 'unmeasured', 'free', 'orphan']);
  });

  test('the map has every namespace and the free room, or one namespace', () => {
    expect(tilesOf(data, '').map((t) => [t.label, t.value])).toEqual([['shop', 45], ['Free room, general', 30], ['No namespace', 25]]);
    expect(tilesOf(data, 'shop').map((t) => [t.label, t.value])).toEqual([['web', 26], ['db', 14], ['Volumes no pod uses', 5]]);
    expect(tilesOf({ ...data, freeRoom: [{ nodePool: '', costPerMonth: 3 }] }, 'gone').at(-1).label).toBe('Free room, nodes without a NodePool');
  });

  test('the treemap gives each tile its share, inside the box and without overlap', () => {
    const tiles = [40, 25, 12, 9, 6, 5, 2, 1].map((value, id) => ({ id, value }));
    for (const [width, height] of [[900, 400], [300, 460]]) {
      const out = treemap(tiles, width, height);
      expect(out).toHaveLength(8);
      out.forEach((t) => {
        expect((t.w * t.h) / (width * height)).toBeCloseTo(t.value / 100, 6);
        expect(t.x).toBeGreaterThanOrEqual(0);
        expect(t.y).toBeGreaterThanOrEqual(0);
        expect(t.x + t.w).toBeLessThanOrEqual(width + 1e-6);
        expect(t.y + t.h).toBeLessThanOrEqual(height + 1e-6);
        out.filter((o) => o.id > t.id).forEach((o) => {
          const apart = o.x >= t.x + t.w - 1e-6 || t.x >= o.x + o.w - 1e-6 || o.y >= t.y + t.h - 1e-6 || t.y >= o.y + o.h - 1e-6;
          expect(apart).toBe(true);
        });
      });
    }
    expect(treemap([], 100, 100)).toEqual([]);
    expect(treemap(tiles, 0, 100)).toEqual([]);
  });

  test('workloads by cost or by what is not used, of a namespace or by text', () => {
    expect(workloadRows(data).map((r) => r.name)).toEqual(['web', 'batch', 'db', 'probe']);
    expect(workloadRows(data, { sort: 'idle' }).map((r) => r.name)).toEqual(['batch', 'db', 'web']);
    expect(workloadRows(data, { namespace: 'shop' }).map((r) => r.name)).toEqual(['web', 'db']);
    expect(workloadRows(data, { text: 'SHOP/d' }).map((r) => r.name)).toEqual(['db']);
  });

  test('says no share when too much is not measured', () => {
    expect(outOf100(data)).toBe(30);
    expect(outOf100({ ...data, unmeasuredPerMonth: 20 })).toBeNull();
    expect(outOf100({ ...data, costPerMonth: 0 })).toBeNull();
    expect(outOf100({ ...data, usedPerMonth: 0, idlePerMonth: 0, unmeasuredPerMonth: 0 })).toBeNull();
  });

  test('percent', () => {
    expect([percent(1, 4), percent(1, 400), percent(0, 4), percent(1, 0)]).toEqual(['25%', '<1%', '0%', '0%']);
  });
});
