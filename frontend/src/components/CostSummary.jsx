import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { ArrowRight } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { Skeleton } from './ui/skeleton';
import { CostBill } from './CostBill';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { countedText, gpuNote, notUsed, nowNote, outOf100, paceNotes, ranNote, ranText, realMonth, workloadRows, spotGuessNote } from '../lib/costs';
import { oldNote, refreshEvery } from '../lib/loading';
import { usePolling } from '../hooks/usePolling';

const TOP = 3;
const BUTTON = 'inline-flex items-center gap-1 rounded-md border px-3 py-1.5 text-sm font-medium hover:bg-muted';

// CostSummary is the month on the Overview: what it costs, what that pays for
// and which workloads hold most of what is not used. Same figures as the Costs
// page, which has the rest.
export function CostSummary({ onOpenPath }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);

  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/costs`);
      setData(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, refreshEvery(data));

  if (!data) {
    return (
      <Card>
        <CardContent className="pt-6">
          {error ? <p role="alert" className="text-sm">Could not read the costs: {error}</p> : <Skeleton className="h-24 w-full" />}
        </CardContent>
      </Card>
    );
  }
  if (!(data.costPerMonth > 0)) return null; // the cluster's figures say that no price is known

  const money = (v) => formatCurrency(v, data.currency);
  const symbol = money(0).replace('0.00', '');
  const share = outOf100(data);
  const real = realMonth(data);
  const held = (real?.holders || []).filter((h) => h.kind === 'workload').slice(0, TOP);
  const named = new Set(held.map((h) => `${h.namespace}/${h.name}`));
  let idle = workloadRows(data, { sort: 'idle' }).slice(0, TOP);
  if (idle.every((w) => named.has(`${w.namespace}/${w.name}`))) idle = []; // the list above has them
  const link = (path, children, className) => (
    <a href={path} className={className} onClick={(e) => { if (!e.metaKey && !e.ctrlKey && !e.shiftKey) { e.preventDefault(); onOpenPath(path); } }}>{children}</a>
  );

  return (
    <Card>
      <CardHeader className="flex-col gap-3 space-y-0 pb-4 sm:flex-row sm:items-start sm:justify-between">
        <div>
          <CardTitle className="text-lg">{real ? `${money(real.costPerMonth)} a month, as it ran ${ranText(real)}` : `${money(data.costPerMonth)} a month at today's size`}, {countedText(data, real)}</CardTitle>
          {real && <p className="text-sm text-muted-foreground">{ranNote(data, money)}</p>}
          <p className="text-sm text-muted-foreground">
            {!real && share != null && `Of every ${symbol}100, ${symbol}${share} pays for what is really used. `}
            Estimated from {real ? 'the prices of those days' : 'today\'s prices'}.
          </p>
        </div>
        <div className="flex shrink-0 flex-wrap gap-2">
          {link('/optimize/savings', <>Ways to pay less<ArrowRight className="h-4 w-4" aria-hidden="true" /></>, BUTTON)}
          {link('/cluster/costs', <>See who holds it<ArrowRight className="h-4 w-4" aria-hidden="true" /></>, BUTTON)}
        </div>
      </CardHeader>
      <CardContent className="space-y-4">
        {oldNote(data) && <p role="status" className="text-sm text-muted-foreground">{oldNote(data)}</p>}
        {error && <p role="alert" className="text-sm">Could not refresh: {error}. These are the last figures.</p>}
        {held.length > 0 && (
          <div className="text-sm">
            <p className="text-muted-foreground">Held the most {ranText(real)}</p>
            <ul className="mt-1 max-w-xl space-y-1" aria-label="Held the most">
              {held.map((h) => (
                <li key={`${h.namespace}/${h.name}`} className="flex items-baseline justify-between gap-4">
                  {link(`/cluster/costs?namespace=${encodeURIComponent(h.namespace || '')}`, `${h.namespace}/${h.name}`, 'min-w-0 break-words text-primary hover:underline')}
                  <span className="shrink-0 tabular-nums">{money(h.costPerMonth)}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
        {real && <p className="text-sm font-medium">{nowNote(data, money)}</p>}
        {spotGuessNote(data, money) && <p className="text-sm font-medium">{spotGuessNote(data, money)}</p>}
        {paceNotes(data, money).map((n) => <p key={n} className="text-sm font-medium">{n}</p>)}
        {!real && gpuNote(data, money) && <p className="text-sm font-medium">{gpuNote(data, money)}</p>}
        <CostBill data={data} money={money} />
        {data.notes.map((n) => <p key={n} className="text-sm text-amber-800 dark:text-amber-300">{n}</p>)}
        {idle.length > 0 && (
          <div className="text-sm">
            <p className="text-muted-foreground">Most requested and not used</p>
            <ul className="mt-1 max-w-xl space-y-1" aria-label="Most requested and not used">
              {idle.map((w) => (
                <li key={`${w.namespace}/${w.name}`} className="flex items-baseline justify-between gap-4">
                  {link(`/cluster/costs?namespace=${encodeURIComponent(w.namespace)}&sort=idle`, `${w.namespace}/${w.name}`, 'min-w-0 break-words text-primary hover:underline')}
                  <span className="shrink-0 tabular-nums">{money(notUsed(w))} of {money(w.costPerMonth)}</span>
                </li>
              ))}
            </ul>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
