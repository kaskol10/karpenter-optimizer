import { describe, expect, test } from 'vitest';
import { changeHeadline, comparedText, leftOutText, longDay, movedCost, moveName, moveReason, periodOf, recordedText, lateText } from './costHistory';

const move = (m) => ({ kind: 'workload', name: 'web', before: 10, after: 20, change: 10, unitsBefore: 2, unitsAfter: 2, ...m });
const money = (v) => `$${v}`;
const history = (before, after, days = 7) => ({ before: { from: '2026-01-01', to: '2026-01-07', days, costPerMonth: before }, after: { from: '2026-01-08', to: '2026-01-14', days, costPerMonth: after } });

describe('cost history', () => {
  test('names', () => {
    expect([moveName(move()), moveName({ kind: 'free', name: 'general' }), moveName({ kind: 'free' }), moveName({ kind: 'volumes' }), moveName({ kind: 'unsplit' })])
      .toEqual(['web', 'Free room, general', 'Free room, nodes without a NodePool', 'Volumes no pod uses', 'Nodes of unknown size']);
  });

  test('the reason is what was recorded, and else what is left', () => {
    expect(moveReason(move({ before: 0 }))).toBe('new');
    expect(moveReason(move({ after: 0 }))).toBe('gone');
    expect(moveReason(move({ unitsAfter: 4.52 }))).toBe('2 to 4.5 pods on average');
    expect(moveReason(move({ unitsBefore: 12.3, unitsAfter: 1 }))).toBe('12 to 1 pod on average');
    expect(moveReason(move({ kind: 'free', unitsBefore: 5.53, unitsAfter: 5 }))).toBe('5.5 to 5 nodes on average');
    expect(moveReason(move({ unitsBefore: 40, unitsAfter: 41 }))).toContain('as many pods');
    expect(moveReason(move())).toBe('as many pods, each holds more or costs more');
    expect(moveReason(move({ change: -1 }))).toBe('as many pods, each holds less or costs less');
    expect(moveReason(move({ kind: 'free' }))).toContain('pods hold less of them');
    expect(moveReason(move({ kind: 'free', change: -1 }))).toContain('pods hold more of them');
    expect(moveReason(move({ kind: 'volumes' }))).toBe('as many volumes, larger ones');
    expect(moveReason(move({ kind: 'volumes', change: -1 }))).toBe('as many volumes, smaller ones');
    expect(moveReason({ kind: 'unsplit' })).toBe('');
  });

  test('headline and periods', () => {
    expect(changeHeadline(history(100, 120), money)).toBe('Up $20 a month (20%)');
    expect(changeHeadline(history(100, 75), money)).toBe('Down $25 a month (25%)');
    expect(changeHeadline(history(100, 100.5), money)).toBe('The cost has not changed');
    expect(comparedText(history(1, 1))).toBe('The last 7 days (Jan 8 to Jan 14) against the 7 days before (Jan 1 to Jan 7), at their rate per month.');
    const one = { before: { from: '2026-01-01', to: '2026-01-01', days: 1 }, after: { from: '2026-01-02', to: '2026-01-02', days: 1 } };
    expect(comparedText(one)).toBe('The last day (Jan 2) against the day before (Jan 1), at their rate per month. Less than a week each, so weekends weigh in.');
    expect(['2025-12-31', '2026-01-03', '2026-01-08', '2026-01-15'].map((d) => periodOf(history(1, 1), d))).toEqual(['', 'before', 'after', '']);
    expect(longDay('2026-01-01')).toBe('Thu, Jan 1');
  });
  test('a total that stayed the same can hide a swap', () => {
    const swap = [move({ change: -40 }), move({ change: 41 }), move({ change: 1 })];
    expect(movedCost(swap)).toBe(40);
    expect(changeHeadline({ ...history(100, 100), moves: swap }, money)).toBe('$40 a month moved, the total stayed the same');
    expect(changeHeadline({ ...history(100, 100), moves: [move({ change: -2 }), move({ change: 2 })] }, money)).toBe('The cost has not changed');
    expect(changeHeadline({ ...history(100, 150), moves: swap }, money)).toBe('Up $50 a month (50%)');
  });

  test('days recorded in part, and days left out', () => {
    const now = new Date('2026-01-15T10:00:00Z');
    const days = (...list) => ({ ...history(1, 1), days: list.map(([day, hours]) => ({ day, hours })) });
    expect(recordedText(days(['2026-01-02', 24], ['2026-01-15', 9]))).toBe('');
    expect(recordedText(days(['2026-01-02', 17.2], ['2026-01-15', 9]))).toBe('Jan 2 was recorded for 17 of its 24 hours.');
    expect(recordedText(days(['2026-01-02', 17], ['2026-01-09', 8]))).toBe('2 of these days were recorded only in part.');
    expect(leftOutText(days(['2026-01-02', 17]), now)).toBe('');
    expect(leftOutText(days(['2025-12-30', 6.5], ['2025-12-31', 3], ['2026-01-15', 9]), now)).toBe('not compared: recorded for less than 6 hours; older; today, not over yet');
  });
});

test('internet traffic, and what was not recorded from the start', () => {
  const m = { kind: 'internet', namespace: 'shop', name: 'web', before: 5, after: 10, change: 5, unitsBefore: 2, unitsAfter: 4 };
  expect(moveName(m)).toBe('Internet traffic, web');
  expect(moveReason(m)).toBe('2 to 4 GB a day on average');
  expect(lateText({})).toBe('');
  expect(lateText({ leftOut: { balancers: '2026-01-02', internet: '2026-01-03' } })).toBe('Load balancers: recorded since Jan 2, and left out here until every day shown has it. Internet traffic: recorded since Jan 3, and left out here until every day shown has it.');
});

test('a load balancer that moved', () => {
  const m = { kind: 'balancers', namespace: 'gateway', name: 'public', before: 0, after: 18, change: 18, unitsBefore: 0, unitsAfter: 1 };
  expect(moveName(m)).toBe('Load balancer, public');
  expect(moveReason(m)).toBe('new');
  expect(moveReason({ ...m, before: 9, change: 9, unitsBefore: 1 })).toBe('the price changed');
});

test('prices that changed', async () => {
  const { priceLine, pricesNote } = await import('./costHistory');
  const money = (v) => `$${v.toFixed(2)}`;
  const up = { what: 'on-demand', type: 'big', before: 1, after: 1.25, units: 2, change: 365 };
  const down = { what: 'spot', type: 'small', before: 0.1, after: 0.05, units: 1, change: -36.5 };
  expect(pricesNote({}, money)).toBe('');
  expect(pricesNote({ prices: [up, down] }, money)).toBe('Because prices changed, not the cluster: +$328.50 a month');
  expect(priceLine(up, money, money)).toBe('big: $1.00 to $1.25 an hour on average (+25%), +$365.00 a month');
  expect(priceLine(down, money, money)).toBe('Spot small: $0.10 to $0.05 an hour on average (-50%), -$36.50 a month');
  expect(priceLine({ ...up, what: 'balancer', type: 'network' }, money, money)).toContain('Load balancer network: ');
});

test('free room names the node group', () => {
  expect(moveName({ kind: 'free', name: 'group/gpu' })).toBe('Free room, node group gpu');
});
