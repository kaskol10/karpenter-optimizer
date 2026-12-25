import { describe, expect, test } from 'vitest';
import { formatCurrency } from './currency';

describe('formatCurrency', () => {
  test.each([
    ['USD', '$12.50'],
    ['CNY', 'CN¥12.50'],
    ['EUR', '€12.50'],
    [undefined, '$12.50'],
  ])('%s', (currency, want) => {
    expect(formatCurrency(12.5, currency)).toBe(want);
  });
});
