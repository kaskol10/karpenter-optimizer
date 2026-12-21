import { useCallback, useEffect, useRef, useState } from 'react';
import axios from 'axios';
import { API_URL } from '../lib/api';
import { periodParams } from '../lib/footprint';
import { usePollingTick } from './usePolling';

// The provider publishes a day once, the day after: a slow refresh is enough.
const REFRESH_MS = 10 * 60 * 1000;

// useFootprint loads the footprint the cloud provider reports for `period`
// (/footprint), dropping answers for a period no longer selected.
// status: 'loading' | 'ready' | 'error' | 'unavailable' (no provider is
// configured, or an older backend). On an error the last answer is kept.
export function useFootprint(period = 'month') {
  const [state, setState] = useState({ status: 'loading', data: null, error: null });
  const seq = useRef(0);

  const load = useCallback(async () => {
    const id = ++seq.current;
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/footprint`, { params: periodParams(period) });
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
  }, [period]);

  useEffect(() => {
    load();
  }, [load]);
  usePollingTick(load, REFRESH_MS, true);

  return { ...state, reload: load };
}
