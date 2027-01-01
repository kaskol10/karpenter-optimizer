import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { Check, Copy, Scaling } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { MetaLine } from './NodeBits';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { VIEWS, changed, cpuText, gauge, headline, limitNote, memoryText, requestsYaml, rowsOf, spareText, togetherOf, workloadKey } from '../lib/requests';
import { poolText } from '../lib/rightsize';
import { usePolling } from '../hooks/usePolling';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';
import { FIND_HINT } from '../lib/find';

const LIST = 15;

const sinceText = (at) => new Date(at).toLocaleDateString('en-US', { weekday: 'short', month: 'short', day: 'numeric' });
const days = (n) => `${n} ${n === 1 ? 'day' : 'days'}`;

function Legend() {
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
      <li className="flex items-center gap-1.5"><span className="h-3 w-3 rounded-sm bg-primary" aria-hidden="true" />used</li>
      <li className="flex items-center gap-1.5"><span className="h-3 w-3 rounded-sm bg-primary/30" aria-hidden="true" />requested</li>
      <li className="flex items-center gap-1.5"><span className="h-3.5 w-1 rounded-sm bg-foreground" aria-hidden="true" />what would fit</li>
    </ul>
  );
}

// Gauge draws one resource: the request as the track, the use inside it (or
// beyond it) and a mark where the request would fit.
function Gauge({ label, fit, text, atLimit }) {
  const g = gauge(fit);
  const over = fit.used > fit.request;
  return (
    <div className="min-w-0">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 text-xs">
        <span className="text-muted-foreground">{label}: {text(fit.used)} used of {fit.request > 0 ? text(fit.request) : 'none requested'}</span>
        <span className={cn('tabular-nums', changed(fit) ? 'font-medium' : 'text-muted-foreground')}>{changed(fit) ? `request ${text(fit.suggested)}` : atLimit ? 'see its limit' : 'fine as it is'}</span>
      </div>
      <div className="relative mt-1 h-4" aria-hidden="true">
        <span className="absolute inset-y-0.5 left-0 rounded-sm bg-primary/30" style={{ width: `${g.request}%` }} />
        <span className={cn('absolute inset-y-0.5 left-0 min-w-[2px] rounded-sm bg-primary', over && 'opacity-80')} style={{ width: `${g.used}%` }} />
        {over && fit.request > 0 && <span className="absolute inset-y-0.5 border-l border-dashed border-background" style={{ left: `${g.request}%` }} />}
        {changed(fit) && <span className="absolute inset-y-0 w-1 -translate-x-1/2 rounded-sm bg-foreground" style={{ left: `clamp(2px, ${g.suggested}%, calc(100% - 2px))` }} />}
      </div>
    </div>
  );
}

function CopyYaml({ workload }) {
  const [copied, setCopied] = useState(false);
  const yaml = requestsYaml(workload);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(yaml);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false); // the text is there to select
    }
  };
  return (
    <details className="text-sm">
      <summary className="cursor-pointer text-primary">The change</summary>
      <div className="relative mt-2">
        <pre className="overflow-x-auto rounded-md border bg-muted p-3 pr-24 text-xs">{yaml}</pre>
        <button type="button" onClick={copy} className="absolute right-2 top-2 flex items-center gap-1 rounded-md border bg-card px-2 py-1 text-xs hover:bg-muted">
          {copied ? <Check className="h-3.5 w-3.5" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}{copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      {workload.type === 'pod' && <p className="mt-2 text-xs text-muted-foreground">An operator runs these pods: change its resource, not the pods.</p>}
    </details>
  );
}

// Each is the namespaces behind a row that stands for several.
function Each({ workloads, money, view }) {
  const use = (w, resource, text) => w.containers.map((c) => `${text(c[resource].used)}${changed(c[resource]) ? `, request ${text(c[resource].suggested)}` : ''}`).join(' and ');
  return (
    <details className="text-sm">
      <summary className="cursor-pointer text-primary">In each namespace</summary>
      <ul className="mt-2 divide-y border-y" aria-label={`Namespaces of ${workloads[0].name}`}>
        {workloads.map((w) => (
          <li key={workloadKey(w)} className="grid grid-cols-[1fr_auto] gap-x-4 py-2 text-xs">
            <span className="min-w-0 break-words font-medium">{w.namespace}</span>
            <span className="tabular-nums">{view === 'lower' && w.roomPerMonth > 0 && money(w.roomPerMonth)}</span>
            <span className="col-span-2 text-muted-foreground">CPU used {use(w, 'cpu', cpuText)} · Memory used {use(w, 'memory', memoryText)}</span>
          </li>
        ))}
      </ul>
    </details>
  );
}

function WorkloadFitRow({ workload, money, view, known }) {
  const several = workload.containers.length > 1;
  return (
    <li className="space-y-3 py-4">
      <div className="grid grid-cols-[1fr_auto] gap-x-4">
        <div className="min-w-0">
          <p className="break-words font-medium">{workload.name}</p>
          <MetaLine className="break-words" items={[workload.each ? `the same in ${workload.each.length} namespaces` : workload.namespace, `${workload.pods} ${workload.pods === 1 ? 'pod' : 'pods'}`, workload.days < known && `only ${days(workload.days)} of readings`]} />
        </div>
        {view === 'lower' && workload.roomPerMonth > 0 && (
          <div className="text-right tabular-nums">
            <p className="font-medium">{workload.each && 'up to '}{money(workload.roomPerMonth)}</p>
            <p className="text-xs text-muted-foreground">of room a month</p>
          </div>
        )}
      </div>
      {workload.containers.map((c) => (
        <div key={c.name}>
          {several && <p className="mb-1 break-words text-xs font-medium">{c.name}</p>}
          <div className="grid grid-cols-1 gap-x-8 gap-y-2 md:grid-cols-2">
            <Gauge label="CPU" fit={c.cpu} text={cpuText} />
            <Gauge label="Memory" fit={c.memory} text={memoryText} atLimit={Boolean(limitNote(c))} />
          </div>
          {limitNote(c) && <p className={cn('mt-1 text-xs', c.oomKilled ? 'text-red-700 dark:text-red-300' : 'text-amber-800 dark:text-amber-300')}>{limitNote(c)}</p>}
        </div>
      ))}
      {workload.each && (
        <p className="text-xs text-muted-foreground">
          Used is the one that uses the most, and the request fits all {workload.each.length}. If they come from one chart, it is one change: look first if it also runs in a namespace where it needs what it requests.
        </p>
      )}
      {requestsYaml(workload) && <CopyYaml workload={workload} />}
      {workload.each && <Each workloads={workload.each} money={money} view={view} />}
    </li>
  );
}

// RequestsPage compares what the workloads request with what they used over
// the last days, and says what would fit. Read-only: it changes nothing.
export default function RequestsPage() {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const [view, setView] = useUrlParam('show', 'lower', VIEWS.map((v) => v.id));
  const [text, setText] = useUrlParam('find');
  const [showAll, setShowAll] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/requests`);
      setData(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  // The days of use come one by one after the first visit.
  usePolling(load, data?.loading ? 15000 : 300000);

  if (!data) {
    return error
      ? <EmptyState icon={Scaling} title="The requests could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={5} />;
  }
  if (data.loading) {
    // One quiet day would suggest too little: wait for all of them.
    return (
      <EmptyState icon={Scaling} title="Reading what the workloads used" hint={`Prometheus is asked for one day at a time, and the last 7 come first, which takes a few minutes. ${data.days > 0 ? `${days(data.days)} read so far.` : ''}`} />
    );
  }
  if (!(data.days > 0) && data.workloads.length === 0) {
    return <EmptyState icon={Scaling} title="What the workloads use is not known" hint={data.notes.join(' ') || 'Prometheus has no container metrics (container_memory_working_set_bytes).'} onRetry={load} />;
  }

  const money = (v) => formatCurrency(v, data.currency);
  const rows = togetherOf(rowsOf(data.workloads, view, text), view);
  const cpu = Math.abs(data.cpuChange);
  const memory = Math.abs(data.memoryChange);

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle>{headline(data, money)}</CardTitle>
          <p className="text-sm text-muted-foreground">
            Nodes fill up by what pods request, not by what they use. With every change below, pods would request {cpuText(cpu)} {data.cpuChange <= 0 ? 'less' : 'more'} CPU
            and {memoryText(memory)} {data.memoryChange <= 0 ? 'less' : 'more'} memory.
          </p>
        </CardHeader>
        <CardContent className="space-y-3 text-sm">
          {error && <p role="alert" className="text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
          <p>
            Based on {data.days > 0 ? days(data.days) : 'less than a day'} of use{data.since ? `, since ${sinceText(data.since)}` : ''}. A peak that did not happen in that time is not seen: check what runs once a month or only on demand
            before you lower it{data.days < 7 && ', and wait if these were quiet days, such as a holiday'}.
          </p>
          {spareText(data) && <p className="font-medium">{spareText(data)}</p>}
          {data.pools?.map((p) => <p key={p.name} className="font-medium">With requests that fit, the nodes can be others. {poolText(p, money)}</p>)}
          {data.notes.map((n) => <p key={n} className="text-amber-800 dark:text-amber-300">{n}</p>)}
          <details className="text-xs text-muted-foreground">
            <summary className="cursor-pointer">How this is worked out</summary>
            <div className="mt-2 max-w-3xl space-y-2">
              <p>
                Used is measured by Prometheus: for memory the highest reading, for CPU the 95th percentile of the busiest day, of the pod that uses the most. What would fit is that plus 20%, never above the limit.
                Differences under 20% are left alone. A container that was stopped for lack of memory is not lowered.
              </p>
              <p>
                The nodes are an estimate. It moves pods to other nodes of the same NodePool or node group, zone and architecture, by CPU and memory, on {data.nodes} {data.nodes === 1 ? 'node' : 'nodes'}.{data.newNodes > 0 && ` Nodes that started in the last 24 hours are left out, as they may leave by themselves: ${data.newNodes}.`} It does not look at affinity,
                disruption budgets or the limit of pods per node, and keeps the node types there are. Other node types for a NodePool are worked out from the sum of its pods plus 10%, with the limit of pods per node.
              </p>
              <p>An autoscaler that follows CPU use as a share of the request adds pods sooner when the request goes down: change its target too.</p>
            </div>
          </details>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-1">
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex flex-wrap gap-1" role="group" aria-label="Which workloads">
              {VIEWS.map((v) => (
                <button key={v.id} type="button" aria-pressed={view === v.id} onClick={() => setView(v.id)}
                  className={cn('rounded-md border px-3 py-1.5 text-sm', view === v.id ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
                  {v.label} {data.workloads.filter(v.test).length}
                </button>
              ))}
            </div>
            <input type="search" value={text} onChange={(e) => setText(e.target.value)} aria-label="Find a workload or namespace" title={FIND_HINT}
              placeholder="Workload or namespace" className="h-9 min-w-[12rem] flex-1 rounded-md border bg-background px-3 text-sm sm:max-w-xs" />
          </div>
          <p className="pt-2 text-sm text-muted-foreground">
            {view === 'raise'
              ? 'They use more than they request, or ran out of memory at their limit. When a node runs short, they are the first to be slowed down or evicted.'
              : 'The room they hold and do not use, at the price of their nodes. It is only saved when a node goes.'}
          </p>
          <div className="pt-1"><Legend /></div>
        </CardHeader>
        <CardContent>
          {rows.length === 0 && <p className="py-4 text-sm text-muted-foreground">No workload matches.</p>}
          <ul className="divide-y" aria-label="Workloads">
            {(showAll ? rows : rows.slice(0, LIST)).map((w) => <WorkloadFitRow key={workloadKey(w)} workload={w} money={money} view={view} known={data.days} />)}
          </ul>
          {!showAll && rows.length > LIST && (
            <button type="button" className="mt-2 text-sm font-medium text-primary hover:underline" onClick={() => setShowAll(true)}>Show {rows.length - LIST} more</button>
          )}
          <p className="mt-4 text-xs text-muted-foreground">
            {data.fitting} other {data.fitting === 1 ? 'workload is' : 'workloads are'} fine as {data.fitting === 1 ? 'it is' : 'they are'}.
            {data.tooNew > 0 && ` ${data.tooNew} ${data.tooNew === 1 ? 'has' : 'have'} less than a day of readings, or none.`} Jobs are not looked at.
          </p>
        </CardContent>
      </Card>
    </div>
  );
}
