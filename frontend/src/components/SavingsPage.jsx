import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { PiggyBank } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { API_URL } from '../lib/api';
import { percent, ranText, realMonth } from '../lib/costs';
import { formatCurrency } from '../lib/currency';
import { usePolling } from '../hooks/usePolling';

const CHECKED = 'GPUs that nobody uses or that hardly work, hours in which no GPU works, nearly empty nodes, nodes whose pods fit on the others, cheaper nodes, models that nobody asks, requests that fit, workloads that hardly get any traffic, load balancers without a pod or that could be one, downloads that start over and over, volumes no pod uses, and volumes far larger than their data';

function Row({ saving, cost: all, money, onOpenPath }) {
  const cost = saving.onlyIf ? 0 : all; // it is no part of it
  const open = (e) => {
    if (!onOpenPath || e.metaKey || e.ctrlKey || e.shiftKey) return;
    e.preventDefault();
    onOpenPath(saving.path);
  };
  return (
    <li className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-2 py-4">
      <p className="min-w-0 break-words font-medium">{saving.title}</p>
      <div className="text-right tabular-nums">
        <p className="font-semibold">{saving.upTo && <span className="text-xs font-normal text-muted-foreground">up to </span>}{money(saving.perMonth)}</p>
        {saving.onlyIf && <p className="ml-auto max-w-28 text-xs sm:max-w-none text-muted-foreground">{saving.onlyIf}</p>}
        {cost > 0 && <p className="text-xs text-muted-foreground">{percent(saving.perMonth, cost)} of the cost</p>}
      </div>
      {cost > 0 && (
        <div className="col-span-2 h-2 overflow-hidden rounded-sm bg-muted" aria-hidden="true">
          <div className={saving.upTo ? 'h-full min-w-[2px] bg-emerald-600/40' : 'h-full min-w-[2px] bg-emerald-600'} style={{ width: `${Math.min(saving.perMonth / cost, 1) * 100}%` }} />
        </div>
      )}
      <div className="col-span-2 max-w-3xl space-y-1 text-sm">
        <p>{saving.how}</p>
        {saving.mind.map((m) => <p key={m} className="text-muted-foreground">{m}</p>)}
        <p><a href={saving.path} onClick={open} className="text-primary hover:underline">{saving.action}</a></p>
      </div>
    </li>
  );
}

// SavingsPage is every way found to pay less, in one list (/savings/all). The
// other pages of Optimize have the details. Read-only.
export default function SavingsPage({ onOpenPath }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const load = useCallback(async () => {
    try {
      setData((await axios.get(`${API_URL}/api/v1/savings/all`)).data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, data?.pending.length > 0 ? 15000 : data?.missing.length > 0 ? 60000 : 5 * 60000);

  if (!data) {
    return error
      ? <EmptyState icon={PiggyBank} title="The savings could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={5} />;
  }
  const { savings, pending, missing } = data;
  const money = (v) => formatCurrency(v, data.currency);
  // The savings on GPUs are for those hours too: a part of an amount for other
  // days could be more than all of it.
  const pace = data.paceCostPerMonth;
  const real = realMonth(data);
  const cost = pace || (real ? real.costPerMonth : data.costPerMonth);
  const none = pending.length > 0 ? 'Looking for savings' : 'No saving found';
  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle>{savings.length === 0 ? none : `${savings.length} ${savings.length === 1 ? 'way' : 'ways'} to pay less`}</CardTitle>
        <p className="text-sm text-muted-foreground">
          {pace > 0 && `The cluster costs about ${money(pace)} a month with its GPU nodes at the hours they ran in the last 7 days. `}
          {!pace && real && `The cluster ran at ${money(real.costPerMonth)} a month ${ranText(real)}, with the nodes that came and went. `}
          {!pace && !real && data.costPerMonth > 0 && `The cluster costs ${money(data.costPerMonth)} a month at today's size. `}
          {savings.length > 0 ? 'What each one is worth a month, estimated from today\'s prices.' : `Looked at: ${CHECKED}.`}
        </p>
        {savings.length > 1 && <p className="text-sm font-medium">They overlap: two of them can empty the same node. Do not add them up.</p>}
        {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
        {pending.length > 0 && <p role="status" className="text-sm text-muted-foreground">Still being worked out: {pending.join(', ')}.</p>}
        {missing.length > 0 && <p className="text-sm text-amber-800 dark:text-amber-300">Could not be worked out: {missing.join(', ')}.</p>}
      </CardHeader>
      {savings.length > 0 && (
        <CardContent>
          <ul className="divide-y" aria-label="Savings">
            {savings.map((s) => <Row key={`${s.kind}/${s.title}`} saving={s} cost={cost} money={money} onOpenPath={onOpenPath} />)}
          </ul>
          <p className="mt-2 border-t pt-3 text-xs text-muted-foreground">
            &quot;Up to&quot; is the most there is to it: how much of it can go is yours to say. Looked at: {CHECKED}.
          </p>
        </CardContent>
      )}
    </Card>
  );
}
