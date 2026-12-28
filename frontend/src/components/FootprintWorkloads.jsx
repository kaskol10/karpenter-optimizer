import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { CostBill } from './CostBill';
import { API_URL } from '../lib/api';
import { carbonBill, carbonHeadline, formatCarbon, formatShare } from '../lib/footprint';
import { usePolling } from '../hooks/usePolling';

const TOP = 5;

// FootprintWorkloads says which workloads the estimated footprint is for, and
// how much of it is for work that was done (/footprint/workloads). It renders
// nothing with an older backend, or while no node that runs has an estimate.
export function FootprintWorkloads() {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const load = useCallback(async () => {
    try {
      setData((await axios.get(`${API_URL}/api/v1/footprint/workloads`)).data);
      setError(null);
    } catch (err) {
      setError(err.response?.status === 404 ? null : err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, 5 * 60 * 1000);

  if (!data?.enabled || !(data.kgPerMonth > 0)) {
    return error ? <p className="text-sm text-amber-600">Which workloads it is for could not be read: {error}</p> : null;
  }
  const top = data.workloads.slice(0, TOP);
  return (
    <section className="space-y-3">
      <div>
        <h3 className="text-sm font-medium">{carbonHeadline(data)}</h3>
        <p className="text-xs text-muted-foreground">
          The {data.nodes - data.notEstimated === 1 ? 'node that runs' : 'nodes that run'} now, all month, at the average of {data.nodes - data.notEstimated === 1 ? 'its' : 'their'} instance type {data.firstDay === data.lastDay ? `on ${data.firstDay}` : `from ${data.firstDay} to ${data.lastDay}`}. Split like the cost.
          {data.notEstimated > 0 && ` ${data.notEstimated} of the ${data.nodes} nodes left out: their type has no estimate yet.`}
        </p>
      </div>
      {error && <p className="text-sm text-amber-600">Could not refresh: {error}</p>}
      <CostBill data={carbonBill(data)} money={(kg) => `≈ ${formatCarbon(kg)}`} label="What the footprint is for" />
      {top.length > 0 && (
        <div className="text-sm">
          <p className="text-muted-foreground">Workloads that hold most of it</p>
          <ul className="mt-1 max-w-xl space-y-1" aria-label="Workloads that hold most of it">
            {top.map((w) => (
              <li key={`${w.namespace}/${w.name}`} className="flex items-baseline justify-between gap-4">
                <span className="min-w-0 break-words">{w.namespace}/{w.name}</span>
                <span className="shrink-0 tabular-nums">
                  ≈ {formatCarbon(w.kgPerMonth)}
                  {!(w.unmeasuredKgPerMonth > 0) && <span className="text-muted-foreground">, {formatShare(w.usedKgPerMonth / w.kgPerMonth)} used</span>}
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
      <p className="text-xs text-muted-foreground">Requesting less only lowers it when a node can go.</p>
    </section>
  );
}
