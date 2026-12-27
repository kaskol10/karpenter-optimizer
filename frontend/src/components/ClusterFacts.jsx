import React, { Suspense, lazy, useCallback, useMemo, useRef, useState } from 'react';
import axios from 'axios';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { SimpleSelect } from './ui/simple-select';
import { Skeleton } from './ui/skeleton';
import { MetaLine, PricingSourceLabel } from './NodeBits';
import { useCurrencyFormatter } from '../lib/currency';
import { API_URL } from '../lib/api';
import { usePolling } from '../hooks/usePolling';

// The charting library is the largest dependency; the trend sparklines load
// it after the overview's numbers are on screen.
const Sparkline = lazy(() => import('./Sparkline'));

const WINDOWS = [
  { value: '1h', label: 'Last 1h' },
  { value: '6h', label: 'Last 6h' },
  { value: '24h', label: 'Last 24h' },
];

const percentOf = (part, whole) => (whole > 0 ? (part / whole) * 100 : 0);
const percentText = (v) => `${v.toFixed(0)}%`;
const gib = (mib) => `${(mib / 1024).toFixed(0)}`;

// gpuFact is what the GPUs hold: memory when it is shared out in slices
// (HAMi), whole cards otherwise.
function gpuFact(gpu) {
  if (gpu.hamiDetected && gpu.memoryTotalMiB > 0) {
    return {
      value: percentText(percentOf(gpu.memoryAllocatedMiB, gpu.memoryTotalMiB)),
      label: 'GPU memory requested',
      detail: `${gib(gpu.memoryAllocatedMiB)} of ${gib(gpu.memoryTotalMiB)} GiB, ${gpu.podsWithGPU || 0} pods`,
    };
  }
  return { value: `${gpu.allocated} / ${gpu.total}`, label: 'GPUs requested', detail: `${gpu.free} free` };
}

function Fact({ label, value, detail, trend, format = percentText }) {
  return (
    <div className="min-w-0">
      <p className="text-sm text-muted-foreground">{label}</p>
      <p className="text-2xl font-semibold tabular-nums">{value}</p>
      {detail && <div className="text-xs text-muted-foreground">{detail}</div>}
      {trend?.length > 1 && (
        <div className="mt-2">
          <Suspense fallback={<div style={{ height: 32 }} />}>
            <Sparkline points={trend} stroke="#64748b" height={32} formatValue={format} />
          </Suspense>
        </div>
      )}
    </div>
  );
}

// ClusterFacts is the size and cost of the cluster now, each figure with its
// trend. CPU and memory are what the pods request, not what they use.
export function ClusterFacts() {
  const currency = useCurrencyFormatter();
  const [summary, setSummary] = useState(null);
  const [error, setError] = useState(null);
  const [window, setWindow] = useState('6h');
  const [points, setPoints] = useState([]);

  const loadSummary = useCallback(async () => {
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/cluster/summary`);
      setSummary(data.summary);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message || 'Failed to load');
    }
  }, []);
  usePolling(loadSummary, 60000);

  // Only the newest request may set points, so a slow response for the old
  // window cannot overwrite the new window's series.
  const latest = useRef(0);
  const loadTrends = useCallback(async () => {
    latest.current += 1;
    const seq = latest.current;
    let next = [];
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/history`, { params: { window } });
      next = data.points || [];
    } catch {
      next = []; // trends are extra: the figures stay
    }
    if (seq === latest.current) setPoints(next);
  }, [window]);
  usePolling(loadTrends, 60000);

  const trends = useMemo(() => {
    const series = (fn) => points.map((p) => ({ t: p.t, value: fn(p) }));
    return {
      cpu: series((p) => percentOf(p.cpuUsed, p.cpuAllocatable)),
      memory: series((p) => percentOf(p.memoryUsed, p.memoryAllocatable)),
      gpu: series((p) => percentOf(p.gpuMemUsedMiB, p.gpuMemTotalMiB)),
      cost: series((p) => p.costPerHour ?? p.costUSDPerHour ?? 0),
    };
  }, [points]);

  if (!summary) {
    return (
      <Card>
        <CardContent className="pt-6">
          {error ? <p role="alert" className="text-sm">Could not read the cluster: {error}</p> : <Skeleton className="h-24 w-full" />}
        </CardContent>
      </Card>
    );
  }

  const gpu = summary.gpu?.total > 0 ? gpuFact(summary.gpu) : null;
  const priced = summary.estimatedCost > 0;
  return (
    <Card>
      <CardHeader className="flex-row items-center justify-between space-y-0 pb-3">
        <CardTitle className="text-lg">The cluster now</CardTitle>
        <SimpleSelect value={window} onValueChange={setWindow} options={WINDOWS} ariaLabel="Trend window" className="h-8 w-[110px] text-xs" />
      </CardHeader>
      <CardContent>
        {error && <p role="alert" className="mb-3 text-sm">Could not refresh: {error}. These are the last figures.</p>}
        <div className="grid grid-cols-2 gap-x-6 gap-y-5 md:grid-cols-3 lg:grid-cols-5">
          <Fact
            label="Cost of the nodes"
            value={priced ? `${currency(summary.estimatedCost)}/h` : 'n/a'}
            detail={priced ? (
              <>
                <MetaLine items={[`${currency(summary.estimatedCost * 730)} a month`, summary.costUnknown && 'some nodes have no price']} />
                <PricingSourceLabel source={summary.pricingSource} />
              </>
            ) : 'No price known for these nodes'}
            trend={priced ? trends.cost : undefined}
            format={(v) => `${currency(v)}/h`}
          />
          <Fact
            label="Nodes"
            value={summary.totalNodes}
            detail={`${summary.spotNodes} Spot, ${summary.onDemandNodes} on-demand, ${summary.totalPods} pods`}
          />
          <Fact
            label="CPU requested"
            value={percentText(summary.cpuPercent)}
            detail={`${summary.cpuUsed.toFixed(1)} of ${summary.cpuAllocatable.toFixed(1)} cores`}
            trend={trends.cpu}
          />
          <Fact
            label="Memory requested"
            value={percentText(summary.memoryPercent)}
            detail={`${summary.memoryUsed.toFixed(0)} of ${summary.memoryAllocatable.toFixed(0)} GiB`}
            trend={trends.memory}
          />
          {gpu && <Fact {...gpu} trend={summary.gpu.memoryTotalMiB > 0 ? trends.gpu : undefined} />}
        </div>
        {summary.gpu?.byModel?.length > 1 && (
          <MetaLine className="mt-4" items={summary.gpu.byModel.map((m) => `${m.model}: ${m.allocated}/${m.total}`)} />
        )}
      </CardContent>
    </Card>
  );
}
