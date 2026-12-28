import { useCallback, useState } from 'react';
import axios from 'axios';
import { API_URL } from '../lib/api';
import { readFits } from '../lib/rightsize';
import { usePolling } from './usePolling';

// useRightsize reads what right-sized requests would give back (/requests).
// null without it: the pages that show it are complete without.
export function useRightsize() {
  const [state, setState] = useState({ fits: null, loading: false });
  const load = useCallback(async () => {
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/requests`);
      setState({ fits: readFits(data), loading: Boolean(data?.loading) });
    } catch {
      setState((s) => ({ ...s, loading: false }));
    }
  }, []);
  // The first read of the days takes some minutes.
  usePolling(load, state.loading ? 30000 : 5 * 60000);
  return state.fits;
}
