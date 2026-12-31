import { expect, test } from 'vitest';
import { oldNote, refreshEvery } from './loading';

test('asks again soon while something is still being read', () => {
  expect(refreshEvery(null)).toBe(60000);
  expect(refreshEvery({ pricesLoading: true })).toBe(15000);
  expect(refreshEvery({ pricesLoading: true, usageLoading: true })).toBe(5000);
  expect(refreshEvery({ refreshing: true })).toBe(3000);
});

test('says how old an answer is only while a new one comes', () => {
  const now = Date.parse('2026-01-05T10:25:00Z');
  const checkedAt = '2026-01-05T10:00:00Z';
  expect(oldNote({ checkedAt, refreshing: true }, now)).toBe('From 25 minutes ago. The new figures come in some seconds.');
  expect(oldNote({ checkedAt }, now)).toBe('');
  expect(oldNote({ checkedAt: '2026-01-05T10:24:00Z', refreshing: true }, now)).toBe('');
  expect(oldNote(null, now)).toBe('');
});
