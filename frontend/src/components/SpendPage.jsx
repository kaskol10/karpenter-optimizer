import React, { useCallback, useEffect, useRef, useState } from 'react';
import axios from 'axios';
import { Coins, Download } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { longDay, shortDay } from '../lib/costHistory';
import { PERIODS, beforeNote, byNamespace, bySort, byWorkload, changeText, filledNote, goneText, headline, highest, keptNote, lateNotes, monthsKept, notUsed, partsText, periodsKept, recordedNote, share, shareNote, sharedNote, spendParts, unitsText, usedNote, usedShare, volumesNote, withBefore } from '../lib/spend';
import { Bill, FILL, grow } from './CostBill';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';
import { PathLink } from './PathLink';

const LIST = 25;
const TYPING = 400; // ms without a key before it is looked up

function useSettled(value, ms) {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms);
    return () => clearTimeout(t);
  }, [value, ms]);
  return settled;
}

function Choice({ options, value, onChange, label }) {
  return (
    <div className="flex flex-wrap gap-1" role="group" aria-label={label}>
      {options.map((o) => (
        <button key={o.id} type="button" aria-pressed={o.id === value} onClick={() => onChange(o.id)}
          className={cn('rounded-md border px-3 py-1.5 text-sm', o.id === value ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
          {o.label}
        </button>
      ))}
    </div>
  );
}

// DayBars is what each day cost, from zero. A day without a bar was not
// recorded. A click on a day shows only that one, and again all of them.
function DayBars({ days, money, chosen, onChoose }) {
  const top = Math.max(...days.map((d) => d.cost));
  return (
    <div style={{ maxWidth: Math.max(days.length * 48, 160) }}>
      <ul className="flex h-32 items-end gap-0.5" aria-label="Cost per day">
        {days.map((d) => {
          const missing = d.hours <= 0;
          const label = `${longDay(d.day)}: ${missing ? 'not recorded' : `${money(d.cost)}${d.hours < 23 ? `, ${Math.round(d.hours)} hours recorded` : ''}${d.filled ? ', worked out from Prometheus' : ''}`}`;
          return (
            <li key={d.day} className="h-full min-w-0 flex-1">
              <button type="button" title={label} aria-label={label} aria-pressed={d.day === chosen} disabled={missing} onClick={() => onChoose(d.day === chosen ? '' : d.day)}
                className={cn('flex h-full w-full items-end', !missing && 'hover:bg-muted', chosen && d.day !== chosen && 'opacity-40')}>
                <span className={cn('w-full rounded-t-sm', missing ? 'border-b border-dashed border-muted-foreground/50' : d.filled ? 'border border-b-0 border-primary bg-primary/20' : d.hours < 23 ? 'bg-primary/50' : 'bg-primary')}
                  style={{ height: missing || !(top > 0) ? 1 : `${Math.max((d.cost / top) * 100, 1)}%` }} />
              </button>
            </li>
          );
        })}
      </ul>
      <div className="mt-1 flex justify-between text-xs text-muted-foreground" aria-hidden="true">
        <span>{shortDay(days[0].day)}</span>
        {days.length > 1 && <span>{shortDay(days[days.length - 1].day)}</span>}
      </div>
      <p className="mt-1 text-xs text-muted-foreground">
        {highest(days, money)} {days.some((d) => d.filled) && 'Outlined: worked out from Prometheus, not recorded.'} {days.some((d) => !d.filled && d.hours > 0 && d.hours < 23) && 'Lighter: recorded for part of the day.'} Select a day to see what it went to.
      </p>
    </div>
  );
}

// Onward goes from what something cost to why, with the same workloads on the
// other pages. They take one search, so with both it is the whole namespace.
function Onward({ namespace, find, onOpenPath }) {
  const query = `find=${encodeURIComponent(namespace ? `^${namespace}/` : find)}`;
  return (
    <p className="mt-3 flex flex-wrap gap-x-4 gap-y-1 text-sm">
      <span className="text-muted-foreground">{namespace ? `${find ? 'All of ' : ''}${namespace} now:` : 'These now:'}</span>
      <PathLink path={`/cluster/workloads?${query}`} onOpenPath={onOpenPath}>What they really use</PathLink>
      <PathLink path={`/optimize/requests?${query}`} onOpenPath={onOpenPath}>What they could request</PathLink>
      <PathLink path={`/cluster/nodes?${query}`} onOpenPath={onOpenPath}>The nodes they run on</PathLink>
      <PathLink path={`/cluster/storage?${query}`} onOpenPath={onOpenPath}>Their volumes</PathLink>
    </p>
  );
}

// SpendPage is what the last days really cost, for a namespace or the workloads
// whose name matches. Read-only.
export default function SpendPage({ onOpenPath }) {
  const [days, setDays] = useUrlParam('days', '7', PERIODS.map((p) => p.id));
  const [month, setMonth] = useUrlParam('month');
  const [day, setDay] = useUrlParam('day');
  const [namespace, setNamespace] = useUrlParam('namespace');
  const [find, setFind] = useUrlParam('find');
  const [by, setBy] = useUrlParam('by', '', ['namespace', 'workload']);
  const [sort, setSort] = useUrlParam('sort', '', ['idle']);
  const [sharing, setSharing] = useUrlParam('share', '', ['free']);
  const [data, setData] = useState(null);
  const [chart, setChart] = useState(null); // the days of the period, also while one of them is chosen
  const [error, setError] = useState(null);
  const [showAll, setShowAll] = useState(false);
  const last = useRef(0);
  const wanted = useSettled(find.trim(), TYPING);

  const load = useCallback(async (extra) => axios.get(`${API_URL}/api/v1/costs/spent`, {
    params: { ...(day ? { day } : month ? { month } : { days }), ...(namespace && { namespace }), ...(wanted && { find: wanted }), ...(sharing && { share: sharing }), ...extra?.params }, ...(extra?.blob && { responseType: 'blob' }),
  }), [days, month, day, namespace, wanted, sharing]);
  const period = [month || days, namespace, wanted, sharing].join('|');

  const show = useCallback(async () => {
    last.current += 1;
    const id = last.current;
    try {
      const res = await load();
      if (id !== last.current) return; // something else was asked since
      setData({ ...res.data, asked: { month, day } }); // the title is of what is shown, not of what is loading
      if (!day) setChart({ period, days: res.data.days });
      setError(null);
    } catch (err) {
      if (id === last.current) setError(err.response?.data?.error || err.message);
    }
  }, [load, month, day, period]);
  useEffect(() => {
    show();
  }, [show]);

  const download = async () => {
    try {
      const res = await load({ params: { format: 'csv' }, blob: true });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(res.data);
      a.download = `costs-${data.from}-${data.to}.csv`;
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    } catch (err) {
      setError(err.message);
    }
  };

  if (!data) {
    return error
      ? <EmptyState icon={Coins} title="The costs could not be read" hint={error} onRetry={() => { setFind(''); setMonth(''); setDay(''); show(); }} />
      : <SkeletonRows rows={5} />;
  }

  const money = (v) => formatCurrency(v, data.currency);
  const narrowed = Boolean(namespace || wanted);
  const group = by || (narrowed ? 'workload' : 'namespace');
  const { rows: groups, gone } = withBefore(group === 'namespace' ? byNamespace(data.rows) : byWorkload(data.rows), data, group === 'namespace');
  const parts = spendParts(data.rows);
  const used = usedNote(data, money);
  const idle = sort === 'idle' && Boolean(used);
  const rows = bySort(groups, idle ? 'idle' : '');
  const max = Math.max(...rows.map((r) => r.cost), 0.0001);
  const months = monthsKept(data, month);
  const notes = [volumesNote(data), ...lateNotes(data, parts)].filter(Boolean);
  const names = namespace && !data.namespaces.includes(namespace) ? [namespace, ...data.namespaces] : data.namespaces;

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader className="pb-3">
          <CardTitle>{headline(data, money, data.asked)}</CardTitle>
          {beforeNote(data, money) && <p className="text-sm">{beforeNote(data, money)}</p>}
          <p className="text-sm text-muted-foreground">
            {shareNote(data, money)} What it cost{data.running && ', today so far included'}, not a rate per month. Days are UTC.
          </p>
        </CardHeader>
        <CardContent className="space-y-4">
          <div className="flex flex-wrap items-end gap-3">
            <Choice label="Period" options={periodsKept(data.retentionDays, days)} value={month || day ? '' : days} onChange={(id) => { setDays(id); setMonth(''); setDay(''); }} />
            {months.length > 0 && (
              <select aria-label="Month" value={month} onChange={(e) => { setMonth(e.target.value); setDay(''); }}
                className={cn('h-9 rounded-md border bg-background px-3 text-sm', month && !day && 'border-primary bg-primary/10 font-medium')}>
                <option value="">Month</option>
                {months.map((m) => <option key={m.id} value={m.id}>{m.label}</option>)}
              </select>
            )}
            <select aria-label="Namespace" value={namespace} onChange={(e) => setNamespace(e.target.value)} className="h-9 min-w-0 max-w-full rounded-md border bg-background px-3 text-sm sm:max-w-xs">
              <option value="">All namespaces</option>
              {names.map((n) => <option key={n} value={n}>{n}</option>)}
            </select>
            <input type="search" value={find} onChange={(e) => setFind(e.target.value)} aria-label="Workload, as a regular expression" aria-invalid={Boolean(error)}
              placeholder="Workload, e.g. ^web|worker$" className="h-9 w-full min-w-0 rounded-md border bg-background px-3 font-mono text-sm sm:w-72" />
            <button type="button" onClick={download} disabled={data.rows.length === 0} className="flex h-9 items-center gap-1 rounded-md border px-3 text-sm hover:bg-muted disabled:opacity-50">
              <Download className="h-4 w-4" aria-hidden="true" />CSV
            </button>
          </div>
          <label className="flex items-start gap-2 text-sm">
            <input type="checkbox" className="mt-0.5 h-4 w-4 accent-primary" checked={sharing === 'free'} onChange={(e) => setSharing(e.target.checked ? 'free' : '')} aria-describedby="share-free" />
            <span>
              Share the free room on nodes
              <span id="share-free" className="block text-xs text-muted-foreground">Each workload pays for a part of it, by what it holds on nodes, so that namespaces add up to what the cluster cost.</span>
            </span>
          </label>
          {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">{error}. Shown is what was asked before.</p>}
          <p className="text-xs text-muted-foreground">
            A regular expression for the name of the workload, or namespace/name. The name of a pod finds its workload: costs are kept for all its pods together.
          </p>
          {data.podOf && <p className="text-sm">That is the name of a pod. Shown is its workload, {data.podOf}, with all its pods.</p>}
          {recordedNote(data) && <p className="text-sm text-amber-800 dark:text-amber-300">{recordedNote(data)}</p>}
          {filledNote(data) && <p className="text-sm text-muted-foreground">{filledNote(data)}</p>}
          {(chart?.period === period || !day) && <DayBars days={chart?.period === period ? chart.days : data.days} money={money} chosen={day} onChoose={setDay} />}
          {day && <button type="button" className="text-sm font-medium text-primary hover:underline" onClick={() => setDay('')}>Show all the days</button>}
          {keptNote(data) && <p className="text-xs text-muted-foreground">{keptNote(data)}</p>}
          {!data.durable && <p className="text-xs text-amber-800 dark:text-amber-300">Kept in memory: a restart loses it. Set GATEWAY_HISTORY_DSN or COST_HISTORY_DSN to keep it in Postgres.</p>}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-1">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-lg">What it went to</CardTitle>
            <div className="flex flex-wrap gap-x-4 gap-y-2">
              {used && <Choice label="Order" options={[{ id: '', label: 'Costs the most' }, { id: 'idle', label: 'Most not used' }]} value={idle ? 'idle' : ''} onChange={setSort} />}
              <Choice label="Add up by" options={[{ id: 'namespace', label: 'Namespace' }, { id: 'workload', label: 'Workload' }]} value={group} onChange={setBy} />
            </div>
          </div>
        </CardHeader>
        <CardContent>
          {parts.length > 1 && (
            <div className="mb-2 mt-3 space-y-2">
              <Bill list={parts} total={data.cost} money={money} label="What the money went to" />
              {data.freeShared && <p className="text-xs text-muted-foreground">{sharedNote(data)}</p>}
              {notes.map((n) => <p key={n} className="text-xs text-muted-foreground">{n}</p>)}
            </div>
          )}
          {used && (
            <div className="mb-2 mt-3">
              <p className="text-sm">{used}</p>
              <p className="text-xs text-muted-foreground">Used is measured: CPU and memory against what was requested, GPUs for the time they worked, volumes as far as they are full. Its price is estimated.</p>
            </div>
          )}
          {narrowed && rows.length > 0 && <Onward namespace={namespace} find={wanted} onOpenPath={onOpenPath} />}
          {rows.length === 0 && <p className="py-4 text-sm text-muted-foreground">Nothing with a cost matches in those days.</p>}
          <ul className="divide-y" aria-label="Costs">
            {(showAll ? rows : rows.slice(0, LIST)).map((r) => (
              <li key={r.key} className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm">
                <div className="min-w-0">
                  <p className="break-words font-medium">
                    {group === 'namespace' && r.namespace && !namespace
                      ? <button type="button" className="text-left text-primary hover:underline" onClick={() => { setNamespace(r.namespace); setBy(''); }}>{r.name}</button>
                      : r.name}
                  </p>
                  <p className="break-words text-xs text-muted-foreground">
                    {[...(group === 'namespace'
                      ? [r.workloads > 0 && `${r.workloads} ${r.workloads === 1 ? 'workload' : 'workloads'}`]
                      : [r.namespace, unitsText(r)]), usedShare(r, money), idle && `${money(notUsed(r))} not used`].filter(Boolean).join(', ')}
                  </p>
                  {partsText(r.parts, money) && <p className="break-words text-xs text-muted-foreground">{partsText(r.parts, money)}</p>}
                </div>
                <p className="text-right font-medium tabular-nums">
                  {r.cost < 0.005 ? `under ${money(0.01)}` : money(r.cost)}
                  <span className="block text-xs font-normal text-muted-foreground">{share(r.cost, data.cost)}{changeText(r, money) && `, ${changeText(r, money)}`}</span>
                </p>
                <div className="col-span-2 h-2" aria-hidden="true">
                  <span className="flex h-full min-w-[2px] gap-px" style={{ width: `${(r.cost / max) * 100}%` }}>
                    {r.parts.map((p) => <span key={p.id} title={`${p.label}: ${money(p.value)}`} className={cn('min-w-px rounded-sm', FILL[p.id])} style={{ flex: grow(p.value, r.cost) }} />)}
                  </span>
                </div>
              </li>
            ))}
          </ul>
          {goneText(gone, money) && <p className="mt-2 break-words text-xs text-muted-foreground">{goneText(gone, money)}</p>}
          {!showAll && rows.length > LIST && (
            <button type="button" className="mt-2 text-sm font-medium text-primary hover:underline" onClick={() => setShowAll(true)}>Show all {rows.length}</button>
          )}
          <p className="mt-4 text-xs text-muted-foreground">
            An estimate, not your bill: list and Spot prices of nodes, volumes and load balancers at the hours each one was there, and what routes answered to the internet where that is measured. Discounts, traffic between zones, snapshots and the control plane are not in it.
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
