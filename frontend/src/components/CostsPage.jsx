import React, { useCallback, useLayoutEffect, useRef, useState } from 'react';
import axios from 'axios';
import { ArrowLeft, Coins } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import CostChanges from './CostChanges';
import { MetaLine } from './NodeBits';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { SORTS, outOf100, percent, slices, tilesOf, totalOf, treemap, workloadRows } from '../lib/costs';
import { usePolling } from '../hooks/usePolling';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';

const LIST = 20;
const GAP = 2;

const HATCH = { backgroundImage: 'repeating-linear-gradient(45deg, hsl(var(--muted-foreground) / 0.45) 0 2px, transparent 2px 6px)' };
const FILL = {
  used: 'bg-primary',
  idle: 'bg-primary/30',
  unmeasured: 'bg-muted',
  free: 'border border-dashed border-muted-foreground bg-card',
  orphan: 'border-2 border-dashed border-amber-600 bg-card dark:border-amber-400',
  unsplit: 'border bg-muted',
};
const hatch = (id) => (id === 'unmeasured' ? HATCH : undefined);

function useWidth() {
  const ref = useRef(null);
  const [width, setWidth] = useState(900);
  useLayoutEffect(() => {
    const el = ref.current;
    const measure = () => el.clientWidth > 0 && setWidth(el.clientWidth);
    measure();
    if (!window.ResizeObserver) return undefined;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);
  return [ref, width];
}

// Bill is the whole month as one bar, and the same amounts as a list.
function Bill({ data, money }) {
  const list = slices(data);
  return (
    <div className="space-y-4">
      <div className="flex h-10 gap-0.5" aria-hidden="true">
        {list.map((s) => (
          <span key={s.id} title={`${s.label}: ${money(s.value)}`} className={cn('min-w-[3px] rounded-sm', FILL[s.id])} style={{ ...hatch(s.id), flex: `${s.value} 0 0` }} />
        ))}
      </div>
      <ul className="grid grid-cols-1 gap-x-8 gap-y-2 text-sm sm:grid-cols-2 lg:grid-cols-3" aria-label="What the month pays for">
        {list.map((s) => (
          <li key={s.id} className="flex items-center gap-2">
            <span className={cn('h-3.5 w-3.5 shrink-0 rounded-sm', FILL[s.id])} style={hatch(s.id)} aria-hidden="true" />
            <span className="min-w-0 flex-1">{s.label}</span>
            <span className="font-medium tabular-nums">{money(s.value)}</span>
            <span className="w-10 text-right tabular-nums text-muted-foreground">{percent(s.value, data.costPerMonth)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

// Tile is as large as what it costs, and filled as far as that is really used.
function Tile({ tile, money, onOpen }) {
  const w = Math.max(tile.w - GAP, 1);
  const h = Math.max(tile.h - GAP, 1);
  const named = w >= 64 && h >= 30;
  const label = [
    tile.label,
    `${money(tile.value)} a month`,
    tile.used > 0 && `${percent(tile.used, tile.value)} really used`,
    tile.unmeasured > 0 && `${percent(tile.unmeasured, tile.value)} not measured`,
  ].filter(Boolean).join(', ');
  const Box = onOpen ? 'button' : 'div';
  return (
    <Box
      {...(onOpen ? { type: 'button', onClick: onOpen } : { role: 'img' })}
      aria-label={label}
      title={label}
      style={{ left: tile.x, top: tile.y, width: w, height: h }}
      className={cn(
        'absolute overflow-hidden rounded-sm text-left',
        tile.kind ? FILL[tile.kind] : 'bg-card',
        onOpen && 'hover:ring-2 hover:ring-inset hover:ring-foreground/60 focus-visible:z-10 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-foreground',
      )}
    >
      {!tile.kind && (
        <span className="absolute inset-0 flex flex-col-reverse" aria-hidden="true">
          {['used', 'idle', 'unmeasured', 'orphan'].map((id) => tile[id] > 0 && (
            <span key={id} className={cn('w-full shrink-0', FILL[id])} style={{ ...hatch(id), height: `${(tile[id] / tile.value) * 100}%` }} />
          ))}
        </span>
      )}
      {named && (
        <span className="absolute left-1 top-1 max-w-[calc(100%-0.5rem)] rounded-sm bg-card/90 px-1.5 py-0.5 text-xs leading-tight text-foreground">
          <span className="block truncate font-medium">{tile.label}</span>
          {h >= 46 && <span className="block tabular-nums">{money(tile.value)}</span>}
        </span>
      )}
    </Box>
  );
}

function CostMap({ data, namespace, money, onOpen }) {
  const [ref, width] = useWidth();
  const height = width < 520 ? 460 : 420;
  return (
    <div ref={ref} className="relative w-full" style={{ height }}>
      {treemap(tilesOf(data, namespace), width, height).map((t) => (
        <Tile key={t.id} tile={t} money={money} onOpen={t.namespace ? () => onOpen(t.namespace) : undefined} />
      ))}
    </div>
  );
}

function WorkloadRow({ row, max, money, onOpenNamespace }) {
  const cut = [['used', row.usedPerMonth], ['idle', row.idlePerMonth], ['unmeasured', row.unmeasuredPerMonth]].filter(([, v]) => v > 0);
  return (
    <li className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm">
      <div className="min-w-0">
        <p className="break-words font-medium">{row.name}</p>
        <MetaLine
          className="break-words"
          items={[
            onOpenNamespace && <button type="button" className="text-primary hover:underline" title={`Only ${row.namespace}`} onClick={() => onOpenNamespace(row.namespace)}>{row.namespace}</button>,
            row.pods > 0 && `${row.pods} ${row.pods === 1 ? 'pod' : 'pods'}`,
            row.nodesPerMonth > 0 && `${money(row.nodesPerMonth)} of ${row.gpuNodesPerMonth > 0 ? 'GPU nodes' : 'nodes'}`,
            row.storagePerMonth > 0 && `${money(row.storagePerMonth)} of storage`,
          ]}
        />
      </div>
      <div className="text-right tabular-nums">
        <p className="font-medium">{money(row.costPerMonth)}</p>
        <p className="text-xs text-muted-foreground">
          {row.unmeasuredPerMonth >= row.costPerMonth / 2 ? 'use not measured' : `${money(row.idlePerMonth)} not used`}
        </p>
      </div>
      <div className="col-span-2 flex h-2 gap-px" aria-hidden="true">
        {cut.map(([id, value]) => (
          <span key={id} className={cn('min-w-[2px] rounded-sm', FILL[id])} style={{ ...hatch(id), width: `${(value / max) * 100}%` }} />
        ))}
      </div>
    </li>
  );
}

// CostsPage shows where a month of the cluster goes: who holds the nodes and
// the volumes, and how much of it is really used. Read-only.
export default function CostsPage({ onOpenPath }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const [namespace, setNamespace] = useUrlParam('namespace');
  const [sort, setSort] = useUrlParam('sort', 'cost', SORTS.map((s) => s.id));
  const [text, setText] = useUrlParam('find');
  const [showAll, setShowAll] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/costs`);
      setData(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  // The prices of volumes come a few minutes after the first start.
  usePolling(load, data?.pricesLoading ? 15000 : 60000);

  if (!data) {
    return error
      ? <EmptyState icon={Coins} title="The costs could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={5} />;
  }
  if (!(data.costPerMonth > 0)) {
    return <EmptyState icon={Coins} title="No costs to show" hint={data.notes.join(' ') || 'No node or volume of this cluster has a known price.'} onRetry={load} />;
  }

  const money = (v) => formatCurrency(v, data.currency);
  const picked = namespace && data.namespaces.find((n) => n.name === namespace);
  const rows = workloadRows(data, { namespace: picked?.name, text, sort });
  const max = Math.max(...rows.map((r) => r.costPerMonth), 0.01);
  const share = outOf100(data);
  const symbol = money(0).replace('0.00', '');
  const link = (path, label) => (
    <a href={path} className="font-medium text-primary hover:underline" onClick={(e) => { if (onOpenPath && !e.metaKey && !e.ctrlKey) { e.preventDefault(); onOpenPath(path); } }}>{label}</a>
  );

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle>{money(data.costPerMonth)} a month at today&apos;s size</CardTitle>
          <p className="text-sm text-muted-foreground">
            {share != null && `Of every ${symbol}100, ${symbol}${share} pays for what is really used. `}
            {money(data.nodesPerMonth)} is for {data.nodes - data.unpricedNodes} nodes and {money(data.storagePerMonth)} for volumes.
          </p>
        </CardHeader>
        <CardContent className="space-y-4">
          {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
          <Bill data={data} money={money} />
          {data.notes.map((n) => <p key={n} className="text-sm text-amber-800 dark:text-amber-300">{n}</p>)}
          <details className="text-xs text-muted-foreground">
            <summary className="cursor-pointer">How this is worked out</summary>
            <div className="mt-2 max-w-3xl space-y-2">
              <p>
                Today&apos;s hourly price of the nodes and list price of the volumes, for 730 hours. It is an estimate, not your bill: discounts, traffic,
                load balancers, snapshots and the control plane are not in it.
                {data.estimatedPriceNodes > 0 && ` For ${data.estimatedPriceNodes} ${data.estimatedPriceNodes === 1 ? 'node' : 'nodes'} the hourly price is an estimate too.`}
                {data.unpricedVolumes > 0 && ` ${data.unpricedVolumes} ${data.unpricedVolumes === 1 ? 'volume has' : 'volumes have'} no price and ${data.unpricedVolumes === 1 ? 'is' : 'are'} left out.`}
              </p>
              <p>
                Half the price of a node goes by CPU and half by memory. A pod holds what it requests, or what it uses if that is more; the rest of the node is free room.
                A GPU node goes to the pods that hold its GPUs. Volumes go to the workloads that mount them.
              </p>
              {data.usageWindow && <p>Really used: {data.usageWindow}, from {data.usageSource === 'prometheus' ? 'Prometheus' : 'metrics-server'}. For volumes, the data in them now.</p>}
            </div>
          </details>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-lg">{picked ? `${picked.name}: ${money(totalOf(picked))} a month` : 'Who holds it'}</CardTitle>
            {picked && (
              <button type="button" onClick={() => setNamespace('')} className="flex items-center gap-1 rounded-md border px-3 py-1.5 text-sm hover:bg-muted">
                <ArrowLeft className="h-4 w-4" aria-hidden="true" />All namespaces
              </button>
            )}
          </div>
          <p className="text-sm text-muted-foreground">
            Each box is as large as what it costs, and filled as far as that is really used.{!picked && ' Select a namespace to see its workloads.'}
          </p>
        </CardHeader>
        <CardContent>
          <CostMap data={data} namespace={picked?.name} money={money} onOpen={setNamespace} />
          {picked && picked.unusedVolumes > 0 && (
            <p className="mt-3 text-sm text-muted-foreground">
              {picked.unusedVolumes === 1 ? '1 volume is' : `${picked.unusedVolumes} volumes are`} not used by any pod. {link(`/cluster/storage?show=unused&find=${encodeURIComponent(picked.name)}`, 'See them')}
            </p>
          )}
        </CardContent>
      </Card>

      {!picked && <CostChanges onOpenNamespace={setNamespace} />}

      <Card>
        <CardHeader className="pb-1">
          <CardTitle className="text-lg">Workloads</CardTitle>
          <p className="text-sm text-muted-foreground">
            Requesting less makes room for other pods. The cost goes down when that leaves a node empty, or a smaller one is enough. {link('/optimize/requests', 'See what each one could request')}
          </p>
          <div className="flex flex-wrap items-center gap-2 pt-2">
            <div className="flex flex-wrap gap-1" role="group" aria-label="Order">
              {SORTS.map((s) => (
                <button key={s.id} type="button" aria-pressed={sort === s.id} onClick={() => setSort(s.id)}
                  className={cn('rounded-md border px-3 py-1.5 text-sm', sort === s.id ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
                  {s.label}
                </button>
              ))}
            </div>
            <input type="search" value={text} onChange={(e) => setText(e.target.value)} aria-label="Find a workload or namespace"
              placeholder="Workload or namespace" className="h-9 min-w-[12rem] flex-1 rounded-md border bg-background px-3 text-sm sm:max-w-xs" />
          </div>
        </CardHeader>
        <CardContent>
          {rows.length === 0 && <p className="py-4 text-sm text-muted-foreground">No workload matches.</p>}
          <ul className="divide-y" aria-label="Workloads by cost">
            {(showAll ? rows : rows.slice(0, LIST)).map((r) => <WorkloadRow key={`${r.namespace}/${r.name}`} row={r} max={max} money={money} onOpenNamespace={picked ? undefined : setNamespace} />)}
          </ul>
          {!showAll && rows.length > LIST && (
            <button type="button" className="mt-2 text-sm font-medium text-primary hover:underline" onClick={() => setShowAll(true)}>Show all {rows.length}</button>
          )}
        </CardContent>
      </Card>

      {!picked && data.freePerMonth > 0 && (
        <Card>
          <CardHeader className="pb-1">
            <CardTitle className="text-lg">Free room by NodePool</CardTitle>
            <p className="text-sm text-muted-foreground">
              Paid for and held by no pod. Some is needed to start pods at once and to replace a node. {link('/optimize/recommendations', 'See what fits better')}
            </p>
          </CardHeader>
          <CardContent>
            <ul className="divide-y" aria-label="Free room by NodePool">
              {data.freeRoom.map((p) => (
                <li key={p.nodePool} className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm">
                  <div className="min-w-0">
                    <p className="break-words font-medium">{p.nodePool || 'Nodes without a NodePool'}</p>
                    <p className="text-xs text-muted-foreground">{p.nodes} {p.nodes === 1 ? 'node' : 'nodes'}, {money(p.poolPerMonth)} a month</p>
                  </div>
                  <div className="text-right tabular-nums">
                    <p className="font-medium">{money(p.costPerMonth)}</p>
                    <p className="text-xs text-muted-foreground">{percent(p.costPerMonth, p.poolPerMonth)} free</p>
                  </div>
                </li>
              ))}
            </ul>
          </CardContent>
        </Card>
      )}
    </div>
  );
}
