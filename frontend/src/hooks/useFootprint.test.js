import { describe, test, expect, vi, afterEach } from 'vitest';
import { renderHook, waitFor, act } from '@testing-library/react';
import axios from 'axios';
import { useFootprint } from './useFootprint';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const httpError = (status, data) => Object.assign(new Error(`HTTP ${status}`), { response: { status, data } });
const answer = (extra) => ({ data: { enabled: true, provider: 'scaleway', totals: { kgCO2e: 1, m3Water: 0 }, byDay: [], byCategory: [], bySku: [], ...extra } });

describe('useFootprint', () => {
  afterEach(() => vi.clearAllMocks());

  test('asks for the period and returns the answer', async () => {
    axios.get.mockResolvedValue(answer());
    const { result } = renderHook(() => useFootprint('last-month'));
    expect(result.current.status).toBe('loading');
    await waitFor(() => expect(result.current.status).toBe('ready'));
    const [url, { params }] = axios.get.mock.calls[0];
    expect(url).toMatch(/\/api\/v1\/footprint$/);
    expect(params.month).toMatch(/^\d{4}-\d{2}$/);
    expect(result.current.data.provider).toBe('scaleway');
  });

  test('no provider configured and an older backend are unavailable', async () => {
    axios.get.mockResolvedValue({ data: { enabled: false, byDay: [] } });
    const a = renderHook(() => useFootprint());
    await waitFor(() => expect(a.result.current.status).toBe('unavailable'));

    axios.get.mockRejectedValue(httpError(404, {}));
    const b = renderHook(() => useFootprint());
    await waitFor(() => expect(b.result.current.status).toBe('unavailable'));
  });

  test('keeps the last answer when a refresh fails', async () => {
    axios.get.mockResolvedValue(answer());
    const { result } = renderHook(() => useFootprint());
    await waitFor(() => expect(result.current.status).toBe('ready'));

    axios.get.mockRejectedValue(httpError(500, { error: 'boom' }));
    await act(() => result.current.reload());
    expect(result.current.status).toBe('error');
    expect(result.current.error).toBe('boom');
    expect(result.current.data.provider).toBe('scaleway');
  });
});
