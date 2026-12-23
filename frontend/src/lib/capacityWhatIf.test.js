import { describe, test, expect } from 'vitest';
import { perMonth, riskiestType, whatIfOptions } from './capacityWhatIf';

const whatIf = {
  spotNodes: 1,
  onDemandNodes: 2,
  current: { perHour: 0.4, source: 'spot-market' },
  allSpot: { perHour: 0.2, source: 'spot-market' },
  allOnDemand: { perHour: 0.6, source: 'aws-pricing-api' },
  byType: [
    { instanceType: 'a', interruption: { band: 0, label: '<5%' } },
    { instanceType: 'b', interruption: { band: 3, label: '15-20%' } },
    { instanceType: 'c' },
  ],
};

describe('whatIfOptions', () => {
  test('compares now with the setups the pool is not on', () => {
    const o = whatIfOptions(whatIf);
    expect(o.map((x) => x.label)).toEqual(['Now (1 spot, 2 on-demand)', 'All on Spot', 'All on-demand']);
    expect(o.map((x) => x.diffPercent)).toEqual([0, -50, 50]);
    expect(o[1].diffPerHour).toBeCloseTo(-0.2);
    expect(whatIfOptions({ ...whatIf, onDemandNodes: 0 }).map((x) => x.id)).toEqual(['current', 'on-demand']);
    expect(whatIfOptions({ ...whatIf, spotNodes: 0 }).map((x) => x.id)).toEqual(['current', 'spot']);
  });

  test('no price is not zero', () => {
    const [, spot] = whatIfOptions({ ...whatIf, allSpot: { perHour: null } });
    expect([spot.perHour, spot.diffPerHour, spot.diffPercent]).toEqual([null, null, null]);
    const [, noNow] = whatIfOptions({ ...whatIf, current: { perHour: null } });
    expect([noNow.diffPerHour, noNow.diffPercent]).toEqual([null, null]);
    expect(whatIfOptions({})).toHaveLength(1);
    expect(whatIfOptions(null)).toEqual([]);
  });
});

test('riskiestType and perMonth', () => {
  expect(riskiestType(whatIf).instanceType).toBe('b');
  expect(riskiestType({ byType: [{ instanceType: 'c' }] })).toBeNull();
  expect(riskiestType(null)).toBeNull();
  expect(perMonth(1)).toBe(730);
});
