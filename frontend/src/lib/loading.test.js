import { expect, test } from 'vitest';
import { refreshEvery } from './loading';

test('asks again soon while something is still being read', () => {
  expect(refreshEvery(null)).toBe(60000);
  expect(refreshEvery({ pricesLoading: true })).toBe(15000);
  expect(refreshEvery({ pricesLoading: true, usageLoading: true })).toBe(5000);
});
