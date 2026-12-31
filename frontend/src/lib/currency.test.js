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

  test.each([
    [0, '$0.00'],
    [999.99, '$999.99'],
    [999.996, '$1,000'],
    [2345.67, '$2,346'],
    [1234567, '$1,234,567'],
    [-1234.5, '$-1,234'],
  ])('%s has cents below a thousand only', (value, want) => {
    expect(formatCurrency(value)).toBe(want);
  });
});
