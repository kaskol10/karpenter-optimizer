import { describe, expect, test } from 'vitest';
import { agoText, checksText, headline } from './attention';

describe('attention', () => {
  const now = Date.parse('2026-01-01T12:00:00Z');

  test('says how long ago in one unit', () => {
    expect(agoText('2026-01-01T11:59:30Z', now)).toBe('just now');
    expect(agoText('2026-01-01T11:35:00Z', now)).toBe('for 25 min');
    expect(agoText('2026-01-01T08:00:00Z', now)).toBe('for 4 h');
    expect(agoText('2025-12-22T12:00:00Z', now)).toBe('for 10 days');
    expect(agoText(undefined, now)).toBe('');
    expect(agoText('nonsense', now)).toBe('');
  });

  test('sums up by severity and skips what is not there', () => {
    expect(headline([{ severity: 'critical' }, { severity: 'warning' }, { severity: 'warning' }, { severity: 'saving' }])).toBe('1 down, 2 stuck or at risk, 1 to save on');
    expect(headline([{ severity: 'saving' }])).toBe('1 to save on');
    expect(headline([{ severity: 'warning' }, { severity: 'info' }])).toBe('1 stuck or at risk, 1 just to know');
    expect(headline([])).toBe('');
  });

  test('keeps the checks that failed apart, with the reason', () => {
    expect(checksText([{ name: 'Nodes', ok: true }, { name: 'LLM gateway', ok: true }, { name: 'NodePool sizes', ok: false, note: 'still being worked out' }, { name: 'X', ok: false }])).toEqual({
      ok: 'Checked: Nodes, LLM gateway.',
      failed: ['NodePool sizes: still being worked out', 'X: could not be checked'],
    });
    expect(checksText()).toEqual({ ok: '', failed: [] });
  });
});
