import { describe, expect, test } from 'vitest';
import { byWaste, emptyCost, formatGiB, growthText, groupByNamespace, isFull, isRoomy, lastText, matches, stateText, usedText, volumeKey } from './storage';

const db = { namespace: 'shop', name: 'db', pv: 'pv-1', sizeGiB: 100, state: 'in-use', workloads: ['postgres'], usedPercent: 10, usedGiB: 10, costPerMonth: 10 };
const logs = { namespace: 'ops', name: 'logs', pv: 'pv-2', sizeGiB: 20, state: 'in-use', workloads: ['loki'], usedPercent: 92, usedGiB: 18.4, costPerMonth: 2 };
const lost = { namespace: 'shop', name: 'old', pv: 'pv-3', sizeGiB: 40, state: 'released', costPerMonth: 4 };
const share = { namespace: '', name: 'share', sizeGiB: 5, state: 'in-use', workloads: ['web'] };

describe('storage', () => {
  test('sizes in words', () => {
    expect([0, 0.5, 1, 2.5, 9.99, 100, 1536].map(formatGiB)).toEqual(['0 GiB', '512 MiB', '1 GiB', '2.5 GiB', '10 GiB', '100 GiB', '1.5 TiB']);
  });

  test('the price of free space: all of it when no pod uses the volume, unknown when not measured', () => {
    expect(emptyCost(db)).toBeCloseTo(9);
    expect(emptyCost(lost)).toBe(4);
    expect(emptyCost({ ...db, usedPercent: undefined })).toBeNull();
    expect(emptyCost(share)).toBeNull();
    expect([share, logs, lost, db].sort(byWaste)).toEqual([db, lost, logs, share]);
  });

  test('filters and search', () => {
    const all = [db, logs, lost, share];
    const names = (filter, text = '') => all.filter((v) => matches(v, filter, text)).map((v) => v.name);
    expect(names('all')).toHaveLength(4);
    expect(names('unused')).toEqual(['old']);
    expect(names('empty')).toEqual(['db']);
    expect(names('full')).toEqual(['logs']);
    expect(names('all', ' POSTGRES')).toEqual(['db']);
    expect(names('nonsense', 'shop')).toEqual(['db', 'old']);
    expect(isRoomy({ ...db, sizeGiB: 1 })).toBe(false);
  });

  test('namespaces, the largest first', () => {
    const groups = groupByNamespace([logs, lost, db, share]);
    expect(groups.map((g) => [g.name, g.sizeGiB, g.cost])).toEqual([['shop', 140, 14], ['ops', 20, 2], ['No namespace', 5, null]]);
    expect(groups[0].volumes[0]).toBe(db);
  });

  test('who uses it', () => {
    const now = new Date('2026-01-11T00:00:00Z').getTime();
    expect(stateText(db)).toBe('Used by postgres');
    expect(stateText({ state: 'unused' })).toBe('No pod uses it now');
    expect(stateText({ state: 'unused', notMountedDays: 6 })).toBe('No pod uses it now, and Prometheus saw none with it in the last 6 days');
    expect(stateText({ ...lost, releasedAt: '2026-01-01T00:00:00Z' }, now)).toBe('Its claim was deleted 10 days ago, the disk was kept');
    expect(stateText({ ...lost, releasedAt: '2026-01-10T00:00:00Z' }, now)).toMatch('1 day ago');
    expect(stateText(lost)).toBe('Its claim was deleted, the disk was kept');
    expect(stateText({ state: 'pending' })).toBe('Waiting for a disk');
    expect(stateText({ state: 'lost' })).toBe('Its disk is gone');
  });

  test('how full it is', () => {
    expect(usedText(db)).toBe('10 GiB (10%)');
    expect(usedText({ ...db, usedPercent: 0.2, usedGiB: 0.2 })).toBe('205 MiB (<1%)');
    expect(usedText(lost)).toBe('not mounted');
    const at = (measuredAt) => lastText({ measuredAt }, new Date('2026-01-11T00:00:00Z').getTime());
    expect([undefined, '2026-01-10T23:50:00Z', '2026-01-10T23:00:00Z', '2026-01-10T18:00:00Z', '2026-01-08T00:00:00Z'].map(at)).toEqual([null, ...['less than an hour', '1 hour', '6 hours', '3 days'].map((t) => `How full it is was read ${t} ago, when a pod last had it mounted`)]);
    expect([isFull({ state: 'in-use', usedPercent: 91 }), isFull({ state: 'unused', usedPercent: 91 })]).toEqual([true, false]);
    expect(usedText(share)).toBe('not measured');
    expect(volumeKey({ namespace: 'a', name: 'b' })).toBe('a/b');
  });
});

test('growth is a habit, or what one import added to a volume that is almost full', () => {
  const v = { usedPercent: 91, sizeGiB: 300, growthPerDayGiB: 0, growthDays: 6, changeGiB: 18 };
  expect(growthText(v)).toBe('holds 18 GiB more than 6 days ago');
  expect(growthText({ ...v, usedPercent: 40 })).toBeNull();
  expect(growthText({ ...v, changeGiB: 1 })).toBeNull();
  expect(growthText({ ...v, growthPerDayGiB: 2 })).toBe('fills by 2 GiB on a normal day');
  expect(growthText({ ...v, growthPerDayGiB: 2, levelsAtGiB: 52, keepsDays: 14 })).toBe('fills by 2 GiB on a normal day, until about 52 GiB (estimated): Prometheus then has all the 14 days that it keeps');
});
