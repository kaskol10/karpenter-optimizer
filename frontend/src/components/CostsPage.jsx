import React, { useCallback, useLayoutEffect, useMemo, useRef, useState } from 'react';
import axios from 'axios';
import { ArrowLeft, Coins } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { CostBill, FILL, hatch } from './CostBill';
import CostChanges from './CostChanges';
import NetworkCard from './NetworkCard';
import GpuHours from './GpuHours';
import { MetaLine } from './NodeBits';
import { RightsizeNote, Room } from './RightsizeNote';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { PARTS, SORTS, balancersOf, gpuNote, largestOpen, mapBoxes, notUsed, nowNote, outOf100, paceNotes, percent, ranNote, ranText, realMonth, recordedCosts, tilesOf, totalOf, workloadRows, spotGuessNote } from '../lib/costs';
import { range } from '../lib/costHistory';
import { poolLabel } from '../lib/nodes';
import { carbonCosts, formatCarbon } from '../lib/footprint';
import { KEEPS_NOTE, gpuText, keepsText } from '../lib/workloads';
import { withRooms } from '../lib/rightsize';
import { oldNote, refreshEvery } from '../lib/loading';
import { usePolling } from '../hooks/usePolling';
import { useWorkloadFootprint } from '../hooks/useWorkloadFootprint';
import { useRightsize } from '../hooks/useRightsize';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';

const LIST = 20;
const GAP = 2;
// named says whether a box has room for its name.
const named = (t) => t.w - GAP >= 64 && t.h - GAP >= 30;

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

// TileName gives up the start that other names have too before the rest.
function TileName({ tile, amount }) {
  if (!tile.start) return <span className="block truncate font-medium">{tile.short ? `${tile.short}${amount ? '' : ', free'}` : tile.label}</span>;
  return (
    <span className="flex font-medium">
      <span className="min-w-[1.6em] shrink-[9999] truncate">{tile.start}</span>
      <span className="min-w-0 truncate">{tile.label.slice(tile.start.length)}</span>
    </span>
  );
}

// Tile is as large as what it costs, and filled as far as that is really used.
function Tile({ tile, money, onOpen }) {
  const w = Math.max(tile.w - GAP, 1);
  const h = Math.max(tile.h - GAP, 1);
  const label = [
    tile.within ? `${tile.label} in ${tile.within}` : tile.label,
    `${money(tile.value)} a month`,
    tile.used > 0 && `${percent(tile.used, tile.value)} really used`,
    tile.gpuIdle > 0 && `${percent(tile.gpuIdle, tile.value)} for GPUs that did nothing`,
    tile.unmeasured > 0 && `${percent(tile.unmeasured, tile.value)} not measured`,
  ].filter(Boolean).join(', ');
  const amount = h >= 46;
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
          {PARTS.map((id) => tile[id] > 0 && (
            <span key={id} className={cn('w-full shrink-0', FILL[id])} style={{ ...hatch(id), height: `${(tile[id] / tile.value) * 100}%` }} />
          ))}
        </span>
      )}
      {named(tile) && (
        <span className="absolute left-1 top-1 max-w-[calc(100%-0.5rem)] rounded-sm bg-card/90 px-1.5 py-0.5 text-xs leading-tight text-foreground">
          <TileName tile={tile} amount={amount} />
          {amount && <span className="block truncate tabular-nums">{money(tile.value)}{tile.short && ' free'}</span>}
          {tile.within && h >= 62 && <span className="block truncate text-muted-foreground">{tile.within}</span>}
        </span>
      )}
    </Box>
  );
}

// CostMap starts over with another key: what is open of the small ones is only
// about what it shows now.
function CostMap({ data, namespace, money, onOpen }) {
  const [ref, width] = useWidth();
  const [skip, setSkip] = useState([]); // how many larger ones each step left out
  const height = width < 520 ? 560 : 420;
  const out = skip.at(-1) || 0;
  const tiles = tilesOf(data, namespace).slice(out);
  const boxes = mapBoxes(data, tiles, width, height, named);
  const large = largestOpen(data, tiles);
  const open = (t) => {
    if (t.small) return () => setSkip([...skip, out + tiles.length - t.small.length]);
    return t.namespace ? () => onOpen(t.namespace) : undefined;
  };
  return (
    <>
      {out > 0 && (
        <p className="mb-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
          <button type="button" onClick={() => setSkip(skip.slice(0, -1))} className="flex items-center gap-1 font-medium text-primary hover:underline">
            <ArrowLeft className="h-4 w-4" aria-hidden="true" />Larger ones
          </button>
          <span className="text-muted-foreground">Without the {out} largest</span>
        </p>
      )}
      {large && (
        <p className="mb-2 text-sm">
          <button type="button" className="font-medium text-primary hover:underline" onClick={() => onOpen(large.tile.namespace)}>{large.tile.label}</button>
          {` is ${percent(large.tile.value, large.tile.value / large.share)} of this map, ${money(large.tile.value)} a month, so it is split into its workloads.`}
        </p>
      )}
      <div ref={ref} className="relative w-full" style={{ height }}>
        {boxes.map((t) => (
          <Tile key={t.id} tile={t} money={money} onOpen={open(t)} />
        ))}
      </div>
    </>
  );
}

function WorkloadRow({ row, max, money, onOpenNamespace }) {
  const cut = [['used', row.usedPerMonth], ['idle', row.idlePerMonth], ['gpuIdle', row.gpuIdlePerMonth], ['unmeasured', row.unmeasuredPerMonth]].filter(([, v]) => v > 0);
  return (
    <li className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm">
      <div className="min-w-0">
        <p className="break-words font-medium">{row.name}</p>
        <MetaLine
          className="break-words"
          items={[
            onOpenNamespace && <button type="button" className="text-primary hover:underline" title={`Only ${row.namespace}`} onClick={() => onOpenNamespace(row.namespace)}>{row.namespace}</button>,
            row.pods > 0 && `${row.pods} ${row.pods === 1 ? 'pod' : 'pods'}`,
            gpuText(row),
            row.nodesPerMonth > 0 && `${money(row.nodesPerMonth)} of ${row.gpuNodesPerMonth > 0 ? 'GPU nodes' : 'nodes'}`,
            row.storagePerMonth > 0 && `${money(row.storagePerMonth)} of storage`,
            row.gpuIdlePerMonth > 0 && 'GPU use is that of its node',
          ]}
        />
        {row.keeps && <p className="mt-0.5 text-xs" title={KEEPS_NOTE}>{keepsText(row, money)}</p>}
      </div>
      <div className="text-right tabular-nums">
        <p className="font-medium">{money(row.costPerMonth)}</p>
        <p className="text-xs text-muted-foreground">
          {row.unmeasuredPerMonth >= row.costPerMonth / 2 ? 'use not measured' : `${money(notUsed(row))} not used`}
        </p>
        <Room perMonth={row.roomPerMonth} money={money} />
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
  const [by, setBy] = useUrlParam('by', '', ['cost', 'recorded', 'footprint']);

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
  const fits = useRightsize();
  const footprint = useWorkloadFootprint();
  const carbon = useMemo(() => footprint && carbonCosts(footprint), [footprint]);
  const order = sort === 'room' && !fits ? 'cost' : sort;

  if (!data) {
    return error
      ? <EmptyState icon={Coins} title="The costs could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={5} />;
  }
  if (!(data.costPerMonth > 0)) {
    return <EmptyState icon={Coins} title="No costs to show" hint={data.notes.join(' ') || 'No node or volume of this cluster has a known price.'} onRetry={load} />;
  }

  const money = (v) => formatCurrency(v, data.currency);
  const past = recordedCosts(data);
  const real = realMonth(data);
  const wanted = by || (past && real ? 'recorded' : 'cost');
  const find = (costs) => costs?.namespaces.find((n) => n.name === namespace);
  // One that is gone, or only there by day, is still in the recorded days.
  const picked = namespace && (find(data) || find(past));
  // A namespace can have a cost and no footprint: volumes are not in it.
  const heavy = carbon && (picked ? carbon.namespaces.find((n) => n.name === picked.name) : carbon);
  const inCarbon = wanted === 'footprint' && Boolean(heavy);
  const inPast = wanted === 'recorded' && Boolean(picked ? find(past) : past);
  const shown = (inCarbon && 'footprint') || (inPast && 'recorded') || 'cost';
  const views = [
    { id: 'cost', label: past ? 'Now' : 'Cost' },
    past && { id: 'recorded', label: past && range(data.recorded) },
    heavy && { id: 'footprint', label: 'Footprint' },
  ].filter(Boolean);
  const kg = (v) => `≈ ${formatCarbon(v)}`;
  const rows = workloadRows(withRooms(data, fits), { namespace: picked?.name, text, sort: order });
  const max = Math.max(...rows.map((r) => r.costPerMonth), 0.01);
  const share = outOf100(data);
  const symbol = money(0).replace('0.00', '');
  const split = `${money(data.nodesPerMonth)} is for ${data.nodes - data.unpricedNodes} nodes${data.storagePerMonth > 0 || !data.unpricedVolumes
    ? `${data.loadBalancersPerMonth > 0 ? ',' : ' and'} ${money(data.storagePerMonth)} for volumes${data.loadBalancersPerMonth > 0 ? ` and ${money(data.loadBalancersPerMonth)} for load balancers` : ''}.${data.internetPerMonth > 0 ? ` ${money(data.internetPerMonth)} is internet traffic.` : ''}`
    : `. ${data.unpricedVolumes === 1 ? '1 volume is' : `${data.unpricedVolumes} volumes are`} not in it, without a known price.`}`;
  const balancers = balancersOf(data, picked?.name);
  const link = (path, label) => (
    <a href={path} className="font-medium text-primary hover:underline" onClick={(e) => { if (onOpenPath && !e.metaKey && !e.ctrlKey) { e.preventDefault(); onOpenPath(path); } }}>{label}</a>
  );

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle>{real ? `${money(real.costPerMonth)} a month, as it ran ${ranText(real)}` : `${money(data.costPerMonth)} a month at today's size`}</CardTitle>
          {real && <p className="text-sm text-muted-foreground">{ranNote(data, money)}</p>}
          <p className="text-sm text-muted-foreground">
            {!real && share != null && `Of every ${symbol}100, ${symbol}${share} pays for what is really used. `}
            {!real && `${split} `}
            {link('/optimize/savings', 'Ways to pay less')}
          </p>
        </CardHeader>
        <CardContent className="space-y-4">
          {oldNote(data) && <p role="status" className="text-sm text-muted-foreground">{oldNote(data)}</p>}
          {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
          {real && <p className="text-sm font-medium">{nowNote(data, money)}</p>}
          {spotGuessNote(data, money) && <p className="text-sm font-medium">{spotGuessNote(data, money)}</p>}
          {paceNotes(data, money).map((n) => <p key={n} className="text-sm font-medium">{n}</p>)}
          {!real && gpuNote(data, money) && <p className="text-sm font-medium">{gpuNote(data, money)}</p>}
          <CostBill data={data} money={money} />
          <RightsizeNote fits={fits} money={money} link={link} gpus={data.gpu?.nodes > 0} />
          {data.notes.map((n) => <p key={n} className="text-sm text-amber-800 dark:text-amber-300">{n}</p>)}
          <details className="text-xs text-muted-foreground">
            <summary className="cursor-pointer">How this is worked out</summary>
            <div className="mt-2 max-w-3xl space-y-2">
              <p>
                Today&apos;s hourly price of the nodes and load balancers and list price of the volumes, for 730 hours. It is an estimate, not your bill: discounts, traffic between zones,
                snapshots and the control plane are not in it.
                {real && ` At the size of now, ${split}`}
                {data.estimatedPriceNodes > 0 && ` For ${data.estimatedPriceNodes} ${data.estimatedPriceNodes === 1 ? 'node' : 'nodes'} the hourly price is an estimate too.`}
                {data.unpricedVolumes > 0 && ` ${data.unpricedVolumes} ${data.unpricedVolumes === 1 ? 'volume has' : 'volumes have'} no price and ${data.unpricedVolumes === 1 ? 'is' : 'are'} left out.`}
              </p>
              <p>
                Half the price of a node goes by CPU and half by memory. A pod holds what it requests, or what it uses if that is more; the rest of the node is free room.
                A GPU node goes to the pods that hold its GPUs: by the GPU memory they claim when they share a card, by the number of GPUs otherwise. How much of them each pod uses is not measured, because pods can share a GPU:
                each counts as using its part for as long as the GPUs of its node worked in the last 24 hours. A GPU counts as working while it runs anything, however little.
                A loaded model needs its GPU between requests too, so the time it did nothing is shown apart. Volumes go to the workloads that mount them.
              </p>
              {data.usageWindow && <p>Really used: {data.usageWindow}, from {data.usageSource === 'prometheus' ? 'Prometheus' : 'metrics-server'}. For volumes, the data in them now.</p>}
            </div>
          </details>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <CardTitle className="text-lg">{picked ? `${picked.name}: ${inCarbon ? `${kg(heavy.costPerMonth)} CO₂e` : money(totalOf(inPast ? find(past) : picked))} a month` : inPast ? 'Who held it' : 'Who holds it'}</CardTitle>
            {picked && (
              <button type="button" onClick={() => setNamespace('')} className="flex items-center gap-1 rounded-md border px-3 py-1.5 text-sm hover:bg-muted">
                <ArrowLeft className="h-4 w-4" aria-hidden="true" />All namespaces
              </button>
            )}
          </div>
          <p className="text-sm text-muted-foreground">
            {inPast
              ? `What the cluster really ran at, ${money(data.recorded.costPerMonth)} a month: each box is as large as what it cost ${data.recorded.days === 1 ? 'that day' : 'those days'}, at the hours it was there${past.knowsUse ? ', and filled as far as that was really used. Striped is what has no known use.' : '. How much of it was used is not known.'}`
              : `Each box is as large as ${inCarbon ? 'its estimated footprint' : 'what it costs'}, and filled as far as that is really used.`}
            {!picked && data.freePerMonth > 0 && ' A dashed box is free room on nodes.'}{shown === 'cost' && balancers.length > 0 && ' Green is load balancers.'}{shown === 'cost' && (picked || data).internetPerMonth > 0 && ' Pink is internet traffic.'}{!picked && ' Select a namespace to see its workloads.'}
          </p>
          {views.length > 1 && (
            <div className="flex gap-1 pt-1" role="group" aria-label="What the boxes show">
              {views.map((m) => (
                <button key={m.id} type="button" aria-pressed={m.id === shown} onClick={() => setBy(m.id)}
                  className={cn('rounded-md border px-3 py-1.5 text-sm', m.id === shown ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
                  {m.label}
                </button>
              ))}
            </div>
          )}
        </CardHeader>
        <CardContent>
          <CostMap key={`${shown}/${picked?.name}`} data={(inCarbon && carbon) || (inPast && past) || data} namespace={picked?.name} money={inCarbon ? kg : money} onOpen={setNamespace} />
          {inCarbon && (
            <p className="mt-3 text-xs text-muted-foreground">
              CO₂e of the nodes that run now, for a month, with their manufacturing. An estimate, split like the cost. Volumes are not in it.
              {footprint.notEstimated > 0 && ` ${footprint.notEstimated} of the ${footprint.nodes} nodes left out: their type has no estimate yet.`}
            </p>
          )}
          {shown === 'cost' && balancers.length > 0 && (
            <div className="mt-4 text-sm">
              <p className="text-muted-foreground">Load balancers, at their price per hour. What they charge for traffic is not in it.</p>
              <ul className="mt-1 max-w-3xl divide-y" aria-label="Load balancers">
                {balancers.map((b) => (
                  <li key={`${b.namespace}/${b.name}`} className="flex items-baseline justify-between gap-4 py-1.5">
                    <span className="min-w-0 break-words">{picked ? b.name : `${b.namespace}/${b.name}`} <span className="text-muted-foreground">{b.what}</span></span>
                    <span className="shrink-0 font-medium tabular-nums">{money(b.costPerMonth)}</span>
                  </li>
                ))}
              </ul>
            </div>
          )}
          {shown === 'cost' && picked && picked.unusedVolumes > 0 && (
            <p className="mt-3 text-sm text-muted-foreground">
              {picked.unusedVolumes === 1 ? '1 volume is' : `${picked.unusedVolumes} volumes are`} not used by any pod. {link(`/cluster/storage?show=unused&find=${encodeURIComponent(picked.name)}`, 'See them')}
            </p>
          )}
        </CardContent>
      </Card>

      {shown === 'cost' && <NetworkCard key={picked?.name} data={data} namespace={picked?.name} money={money} />}

      {!picked && <GpuHours />}

      {!picked && <CostChanges onOpenNamespace={setNamespace} />}

      <Card>
        <CardHeader className="pb-1">
          <CardTitle className="text-lg">Workloads</CardTitle>
          <p className="text-sm text-muted-foreground">
            Requesting less makes room for other pods. The cost goes down when that leaves a node empty, or a smaller one is enough. {link('/optimize/requests', 'See what each one could request')}
          </p>
          <div className="flex flex-wrap items-center gap-2 pt-2">
            <div className="flex flex-wrap gap-1" role="group" aria-label="Order">
              {SORTS.filter((s) => s.id !== 'room' || fits).map((s) => (
                <button key={s.id} type="button" aria-pressed={order === s.id} onClick={() => setSort(s.id)}
                  className={cn('rounded-md border px-3 py-1.5 text-sm', order === s.id ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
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
            <CardTitle className="text-lg">Free room by {data.freeRoom.some((p) => p.nodeGroup) ? 'NodePool or node group' : 'NodePool'}</CardTitle>
            <p className="text-sm text-muted-foreground">
              Paid for and held by no pod. Some is needed to start pods at once and to replace a node. {link('/optimize/recommendations', 'See what fits better')}
            </p>
          </CardHeader>
          <CardContent>
            <ul className="divide-y" aria-label="Free room by NodePool">
              {data.freeRoom.map((p) => (
                <li key={poolLabel(p)} className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm">
                  <div className="min-w-0">
                    <p className="break-words font-medium">{poolLabel(p, 'Nodes without a NodePool')}</p>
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
