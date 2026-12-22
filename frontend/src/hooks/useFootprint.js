import { useCallback, useEffect, useRef, useState } from 'react';
import axios from 'axios';
import { API_URL } from '../lib/api';
import { periodParams } from '../lib/footprint';
import { usePollingTick } from './usePolling';

// The provider publishes a day once, the day after: a slow refresh is enough.
const REFRESH_MS = 10 * 60 * 1000;

// useFootprint loads the footprint the cloud provider reports for `period`
// (/footprint). useFootprintEstimate loads this project's own estimate for
// the AWS nodes (/footprint/estimate): a separate answer, never merged.
export const useFootprint = (period = 'month') => usePeriod('footprint', period);
export const useFootprintEstimate = (period = 'month') => usePeriod('footprint/estimate', period);

// usePeriod drops answers for a period no longer selected.
// status: 'loading' | 'ready' | 'error' | 'unavailable' (not configured, or
// an older backend). On an error the last answer is kept.
function usePeriod(path, period) {
  const [state, setState] = useState({ status: 'loading', data: null, error: null });
  const seq = useRef(0);

  const load = useCallback(async () => {
    const id = ++seq.current;
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/${path}`, { params: periodParams(period) });
      if (id !== seq.current) return;
      setState(data?.enabled ? { status: 'ready', data, error: null } : { status: 'unavailable', data: null, error: null });
    } catch (err) {
      if (id !== seq.current) return;
      const res = err.response;
      if (res?.status === 404) {
        setState({ status: 'unavailable', data: null, error: null });
      } else {
        setState((s) => ({ status: 'error', data: s.data, error: res?.data?.error || err.message }));
      }
    }
  }, [path, period]);

  useEffect(() => {
    load();
  }, [load]);
  usePollingTick(load, REFRESH_MS, true);

  return { ...state, reload: load };
}
