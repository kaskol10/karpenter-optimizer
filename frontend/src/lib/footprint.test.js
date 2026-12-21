import { describe, test, expect } from 'vitest';
import { periodParams, formatCarbon, formatWater, categoryLabel, providerLabel, dailySeries, gpuModelSegments, formatShare, GPU_IDLE_COLOR } from './footprint';

describe('footprint helpers', () => {
  test('periodParams answers in UTC days', () => {
    const now = new Date('2026-03-15T10:00:00Z');
    expect(periodParams('month', now)).toEqual({ month: '2026-03' });
    expect(periodParams('last-month', now)).toEqual({ month: '2026-02' });
    expect(periodParams('90d', now)).toEqual({ from: '2025-12-16', to: '2026-03-15' });
    expect(periodParams('last-month', new Date('2026-01-03T00:00:00Z'))).toEqual({ month: '2025-12' });
    expect(periodParams('unknown', now)).toEqual({ month: '2026-03' });
  });

  test('formatCarbon picks grams, kilograms or tonnes', () => {
    expect(formatCarbon(0)).toBe('0 g');
    expect(formatCarbon(NaN)).toBe('0 g');
    expect(formatCarbon(0.0031)).toBe('3.10 g');
    expect(formatCarbon(0.47)).toBe('470 g');
    expect(formatCarbon(1.284)).toBe('1.28 kg');
    expect(formatCarbon(40.4)).toBe('40.4 kg');
    expect(formatCarbon(2500)).toBe('2.50 t');
  });

  test('formatWater picks litres or cubic metres', () => {
    expect(formatWater(0)).toBe('0 L');
    expect(formatWater(0.0155)).toBe('15.5 L');
    expect(formatWater(3.2)).toBe('3.20 m³');
  });

  test('labels', () => {
    expect(categoryLabel('block_storage')).toBe('Block storage');
    expect(categoryLabel('instances')).toBe('Instances');
    expect(categoryLabel('')).toBe('Other');
    expect(providerLabel('scaleway')).toBe('Scaleway');
    expect(providerLabel('')).toBe('the cloud provider');
  });

  test('gpuModelSegments lists models, then idle, then what could not be split', () => {
    expect(gpuModelSegments(null)).toEqual([]);
    const segs = gpuModelSegments({
      total: { kgCO2e: 10, m3Water: 0.01 },
      byModel: [
        { model: 'chat', kgCO2e: 6, m3Water: 0.006, gpuShare: 0.75 },
        { model: 'embed', kgCO2e: 1, m3Water: 0.001, gpuShare: 0.125 },
      ],
      idle: { kgCO2e: 1, m3Water: 0.001 },
      unattributed: { kgCO2e: 2, m3Water: 0.002 },
    });
    expect(segs.map((s) => s.kind)).toEqual(['model', 'model', 'idle', 'unattributed']);
    expect(segs[0]).toMatchObject({ label: 'chat', share: 0.6, gpuShare: 0.75 });
    expect(segs[2]).toMatchObject({ label: 'Idle GPU capacity', share: 0.1, color: GPU_IDLE_COLOR, gpuShare: null });
    expect(segs.reduce((t, s) => t + s.share, 0)).toBeCloseTo(1);
    // Nothing idle and nothing unsplit: only the models.
    const only = gpuModelSegments({ total: { kgCO2e: 1 }, byModel: [{ model: 'chat', kgCO2e: 1, m3Water: 0, gpuShare: 1 }], idle: { kgCO2e: 0 }, unattributed: { kgCO2e: 0 } });
    expect(only).toHaveLength(1);
  });

  test('formatShare', () => {
    expect(formatShare(0)).toBe('0%');
    expect(formatShare(0.004)).toBe('<1%');
    expect(formatShare(0.756)).toBe('76%');
    expect(formatShare(NaN)).toBe('0%');
  });

  test('dailySeries fills unreported days as gaps', () => {
    expect(dailySeries([])).toEqual([]);
    const s = dailySeries([
      { day: '2026-02-27', kgCO2e: 1, m3Water: 0.1 },
      { day: '2026-03-01', kgCO2e: 2, m3Water: 0.2 },
    ]);
    expect(s.map((d) => d.day)).toEqual(['2026-02-27', '2026-02-28', '2026-03-01']);
    expect(s[1]).toEqual({ day: '2026-02-28', kgCO2e: 0, m3Water: 0, reported: false });
    expect(s[2].reported).toBe(true);
  });
});
