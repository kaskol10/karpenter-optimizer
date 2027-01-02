import { expect, test } from 'vitest';
import { gbText, missedText, networkLimits, networkOf, outsideText } from './network';

const money = (v) => `$${v.toFixed(2)}`;
const network = {
  gbPerDay: 12, zones: 3, zonesAtMostPerMonth: 7, exposedAtMostPerMonth: 3, prices: { internet: 0.09, zone: 0.01 },
  senders: [{ namespace: 'shop', name: 'web', gbPerDay: 10 }, { namespace: 'search', name: 'index', gbPerDay: 2 }],
  receivers: [{ namespace: 'scan', name: 'pods that are gone', gbPerDay: 30 }], outsideGBPerDay: 25, outsideNATPerMonth: 36,
  routes: [{ namespace: 'shop', name: 'public', gbPerDay: 4, costPerMonth: 11 }],
  exposed: ['a', 'b', 'c', 'd'].map((name) => ({ namespace: 'x', name, gbPerDay: 1 })),
};

test('gbText', () => {
  expect([1234.4, 10, 1.25, 0.1, 0.05, 0.0001].map(gbText)).toEqual(['1,234 GB', '10 GB', '1.3 GB', '0.1 GB', '51 MB', 'under 1 MB']);
});

test('the network of the cluster and of a namespace', () => {
  expect(networkOf({}, '')).toBeNull();
  expect(networkOf({ network }, 'none')).toBeNull();
  expect(networkOf({ network }, '')).toMatchObject({ gbPerDay: 12, perMonth: 11, whole: true });
  expect(networkOf({ network }, 'search')).toMatchObject({ gbPerDay: 2, perMonth: 0, whole: false, routes: [] });
});

test('what came from outside the cluster', () => {
  const all = networkOf({ network }, '');
  expect(all.receivedGBPerDay).toBe(30);
  expect(networkOf({ network }, 'scan')).toMatchObject({ gbPerDay: 0, receivedGBPerDay: 30 });
  expect(outsideText(all, money).title).toBe('At least 25 GB a day came from outside the cluster');
  expect(outsideText(all, money).detail).toContain('NAT gateway, a month like the last 24 hours costs about $36.00');
  expect(outsideText({ ...all, outsideNATPerMonth: 0 }, money).detail).not.toContain('NAT');
  expect(outsideText({ ...all, outsideGBPerDay: undefined }, money)).toBeNull();
  expect(outsideText(networkOf({ network }, 'scan'), money)).toBeNull();
});

test('hours that could not be read', () => {
  expect(missedText({})).toBeNull();
  expect(missedText({ missedHours: 4 })).toContain('4 of the 24 hours could not be read yet');
});

test('what is not in the amounts', () => {
  const all = networkLimits(networkOf({ network }, ''), money);
  expect(all).toHaveLength(4);
  expect(all[1]).toContain('(a, b, c…) would add at most $3.00');
  expect(all[2]).toContain('between the 3 zones it would be $7.00');
  expect(networkLimits(networkOf({ network }, 'shop'), money)).toHaveLength(1);
  expect(networkLimits(networkOf({ network: { ...network, prices: undefined } }, ''), money)[0]).toContain('no price for traffic');
});
