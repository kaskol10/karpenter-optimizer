import { describe, test, expect } from 'vitest';
import { allUnattributed, namedSplit, OTHERS_COLOR, shareText, usageByDay } from './gatewayHistory';

const row = (name, tokensTotal) => ({ name, tokensTotal });
const use = (day, value, spend, tokens = spend * 1000) => ({ day, value, spend, tokens });

describe('namedSplit', () => {
  test('opens on the first split that names most of the tokens', () => {
    const none = [row('(unattributed)', 100)];
    expect(namedSplit({ apps: [row('shop', 60), row('(unattributed)', 40)], teams: [row('web', 100)] })).toBe('app');
    expect(namedSplit({ apps: none, apiKeys: [row('key-1', 100)], teams: [row('web', 98), row('(unattributed)', 2)] })).toBe('team');
    expect(namedSplit({ apps: none, apiKeys: [row('key-1', 100)], teams: none })).toBe('apikey');
  });

  test('without a split that names half, takes the one that names most; without any name, none', () => {
    expect(namedSplit({ apps: [row('shop', 5), row('(unattributed)', 95)], teams: [row('web', 20), row('(unattributed)', 80)] })).toBe('team');
    expect(namedSplit({ apps: [row('(unattributed)', 100)], teams: [] })).toBeNull();
    expect(namedSplit(null)).toBeNull();
  });

  test('an empty split is not one without names', () => {
    expect(allUnattributed([])).toBe(false);
    expect(allUnattributed([row('(unattributed)', 1)])).toBe(true);
    expect(allUnattributed([row('(unattributed)', 1), row('shop', 1)])).toBe(false);
  });
});

describe('usageByDay', () => {
  const eight = 'abcdefgh'.split('').map((n, i) => use('2026-03-02', n, 10 - i));

  test('names the five largest, each in a colour of its own, and adds up the others', () => {
    const { series, folded, rows, total } = usageByDay([...eight, use('2026-03-01', 'h', 1)], { today: '2026-03-02' });
    expect(series.map((s) => s.name)).toEqual(['a', 'b', 'c', 'd', 'e', '3 others']);
    expect(new Set(series.map((s) => s.color)).size).toBe(6);
    expect(series[5]).toMatchObject({ sum: 13, days: 2, color: OTHERS_COLOR, others: true });
    expect(folded).toEqual(['f', 'g', 'h']);
    expect(rows.map((r) => [r.day, r.today, r.total, r.top])).toEqual([['2026-03-01', false, 1, 'h'], ['2026-03-02', true, 52, 'a']]);
    expect(rows[1].values.others).toBe(12);
    expect(rows[1].topShare).toBeCloseTo((10 / 52) * 100);
    expect(total).toBe(53);
  });

  test('six names are all shown', () => {
    const { series, folded } = usageByDay(eight.slice(0, 6));
    expect(series.map((s) => s.name)).toEqual(['a', 'b', 'c', 'd', 'e', 'f']);
    expect(folded).toEqual([]);
  });

  test('the followed one stands on the axis and keeps its colour, also when it is a small one', () => {
    const before = usageByDay(eight).series;
    const { series } = usageByDay(eight, { follow: 'c' });
    expect(series.map((s) => s.name)).toEqual(['c', 'a', 'b', 'd', 'e', '3 others']);
    expect(series[0].color).toBe(before[2].color);
    const small = usageByDay(eight, { follow: 'h' }).series;
    expect(small.map((s) => s.name)).toEqual(['h', 'a', 'b', 'c', 'd', 'e', '2 others']);
    expect(new Set(small.map((s) => s.color)).size).toBe(7);
    expect(usageByDay(eight, { follow: 'gone' }).series[0].name).toBe('a');
  });

  test('ranks by the metric shown; the fleet total is not counted next to the names', () => {
    const days = [use('2026-03-01', 'a', 5, 10), use('2026-03-01', 'b', 1, 90), use('2026-03-01', '', 6, 100)];
    expect(usageByDay(days).names).toEqual(['a', 'b']);
    expect(usageByDay(days, { metric: 'tokens' })).toMatchObject({ names: ['b', 'a'], total: 100 });
    expect(usageByDay([use('2026-03-01', '', 6)])).toMatchObject({ names: ['Fleet'], total: 6 });
  });

  test('a day without use has no largest one, and a broken answer no days', () => {
    expect(usageByDay([use('2026-03-01', 'a', 0)]).rows[0]).toMatchObject({ top: null, topShare: 0, total: 0 });
    expect(usageByDay(undefined).rows).toEqual([]);
  });
});

test('a small share is not 0%', () => {
  expect([shareText(0.2, 100), shareText(35, 100), shareText(0, 100), shareText(1, 0)]).toEqual(['<1%', '35%', '0%', '0%']);
});
