import { useCallback, useState } from 'react';
import axios from 'axios';
import { API_URL } from '../lib/api';
import { usePolling } from './usePolling';

// useWorkloadFootprint is the estimated footprint by workload. It is an extra: null
// without it (switched off, not ready, an older backend).
export function useWorkloadFootprint() {
  const [footprint, setFootprint] = useState(null);
  const load = useCallback(async () => {
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/footprint/workloads`);
      setFootprint(data?.enabled && data.kgPerMonth > 0 ? data : null);
    } catch {
      setFootprint(null);
    }
  }, []);
  usePolling(load, 5 * 60000);
  return footprint;
}
