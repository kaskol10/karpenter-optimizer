import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { HardDrive } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { MetaLine } from './NodeBits';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { FILTERS, SOON, byRoom, byWaste, formatGiB, groupByNamespace, growthText, isFilling, isFull, isLarge, isUnused, lastText, matches, stateText, usedText, volumeKey } from '../lib/storage';
import { usePolling } from '../hooks/usePolling';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';
import { FIND_HINT } from '../lib/find';

const LIST = 25;
const NAMESPACES = 12;
const TANK_HEIGHT = 56;

// Tank draws a volume as a tank: as wide as it is large, filled as far as it
// holds data. A dashed tank is used by no pod.
function Tank({ volume, scale, money, selected, dimmed, onSelect }) {
  const full = isFull(volume);
  const label = [
    `${volume.namespace}/${volume.name}`,
    formatGiB(volume.sizeGiB),
    volume.usedPercent == null ? usedText(volume) : `${usedText(volume)} used`,
    volume.costPerMonth != null && `${money(volume.costPerMonth)} a month`,
  ].filter(Boolean).join(', ');
  return (
    <button
      type="button"
      aria-label={label}
      aria-pressed={selected}
      title={label}
      onClick={onSelect}
      style={{ width: Math.max(12, volume.sizeGiB * scale), height: TANK_HEIGHT }}
      className={cn(
        'relative max-w-full overflow-hidden rounded-sm border bg-muted transition-opacity focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
        isUnused(volume) && 'border-2 border-dashed border-amber-600 bg-transparent dark:border-amber-400',
        volume.state === 'in-use' && volume.usedPercent == null && 'border-dashed border-muted-foreground',
        selected && 'ring-2 ring-primary ring-offset-1 ring-offset-background',
        dimmed && 'opacity-20',
      )}
    >
      {volume.usedPercent != null && (
        <span
          className={cn('absolute inset-x-0 bottom-0', full ? 'bg-red-600 dark:bg-red-500' : 'bg-primary')}
          style={{ height: `${Math.max(volume.usedPercent, 3)}%` }}
        />
      )}
    </button>
  );
}

function Legend() {
  const items = [
    ['bg-primary', 'holds data'],
    ['border bg-muted', 'free, but paid for'],
    ['bg-red-600 dark:bg-red-500', 'almost full'],
    ['border-2 border-dashed border-amber-600 dark:border-amber-400', 'no pod uses it'],
    ['border border-dashed border-muted-foreground bg-muted', 'not measured'],
  ];
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
      {items.map(([className, text]) => (
        <li key={text} className="flex items-center gap-1.5">
          <span className={cn('inline-block h-3 w-3 rounded-sm', className)} aria-hidden="true" />
          {text}
        </li>
      ))}
    </ul>
  );
}

function Fact({ value, label, detail, children }) {
  return (
    <div className="min-w-0">
      <p className="text-sm text-muted-foreground">{label}</p>
      <p className="text-2xl font-semibold tabular-nums">{value}</p>
      <p className="text-xs text-muted-foreground">{detail}</p>
      {children}
    </div>
  );
}

// FillingUp names the volume that is full first at the pace of a normal day.
function FillingUp({ volumes, onShow }) {
  const filling = volumes.filter(isFilling).sort(byRoom);
  if (filling.length === 0) return null;
  const [first] = filling;
  const days = `${first.fullInDays} ${first.fullInDays === 1 ? 'day' : 'days'}`;
  return (
    <p className={cn('text-xs', first.fullInDays <= SOON ? 'font-medium text-red-700 dark:text-red-300' : 'text-amber-800 dark:text-amber-300')}>
      {filling.length === 1 ? '1 is filling up' : `${filling.length} are filling up`}: <span className="break-words">{first.name}</span> is full in about {days} at the pace of a normal day (estimated).{' '}
      <button type="button" className="font-medium text-primary hover:underline" onClick={onShow}>{filling.length === 1 ? 'Show it' : 'Show them'}</button>
    </p>
  );
}

function VolumeRow({ volume, money, selected }) {
  return (
    <li className={cn('grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm', selected && 'bg-primary/5 px-2')}>
      <div className="min-w-0">
        <p className="break-words font-medium">{volume.name}</p>
        <p className="break-words text-muted-foreground">{volume.namespace ? `${volume.namespace}. ` : ''}{stateText(volume)}.</p>
        <MetaLine items={[volume.ebsType || volume.driver, volume.class && `class ${volume.class}`, volume.reclaimPolicy === 'Retain' && 'kept when its claim is deleted', volume.state === 'released' && volume.pv]} className="break-words" />
        {lastText(volume) && <p className="text-xs text-muted-foreground">{lastText(volume)}.</p>}
        {growthText(volume) && <p className={cn('text-xs text-muted-foreground', isFilling(volume) && volume.fullInDays <= SOON && 'font-medium text-red-700 dark:text-red-300')}>It {growthText(volume)}.</p>}
        {isLarge(volume) && <p className="text-xs text-emerald-700 dark:text-emerald-400">{formatGiB(volume.fitsGiB)} would do, for {money(volume.savePerMonth)} less a month.</p>}
      </div>
      <div className="text-right tabular-nums">
        <p className="font-medium">{volume.costPerMonth == null ? 'no price' : `${money(volume.costPerMonth)} a month`}</p>
        <p className="text-muted-foreground">{formatGiB(volume.sizeGiB)}</p>
        <p className={cn('text-muted-foreground', isFull(volume) && 'font-medium text-red-700 dark:text-red-300')}>
          {usedText(volume)}{volume.usedPercent != null && ' used'}
        </p>
      </div>
    </li>
  );
}

// StoragePage shows what the cluster's volumes cost, how much of them holds
// data and which ones no pod uses. Read-only.
export default function StoragePage() {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const [filter, setFilter] = useUrlParam('show', 'all', FILTERS.map((f) => f.id));
  const [text, setText] = useUrlParam('find');
  const [selected, setSelected] = useUrlParam('volume');
  const [showAll, setShowAll] = useState(false);
  const [allNamespaces, setAllNamespaces] = useState(false);

  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/storage`);
      setData(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  // Prices come a few minutes after the first start.
  usePolling(load, data?.pricesLoading ? 15000 : 60000);

  if (!data) {
    return error
      ? <EmptyState icon={HardDrive} title="The volumes could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={5} />;
  }

  const { volumes, summary: sum } = data;
  if (volumes.length === 0) {
    return <EmptyState icon={HardDrive} title="No volumes" hint="Nothing in this cluster keeps data on a PersistentVolume." />;
  }
  const money = (v) => formatCurrency(v, data.currency);
  const priced = sum.volumes > sum.unpriced;
  const shown = volumes.filter((v) => matches(v, filter, text));
  const picked = volumes.find((v) => volumeKey(v) === selected);
  // The picked volume leads the list, wherever it would sort.
  const room = filter === 'filling' || filter === 'full';
  const list = [...shown].sort((a, b) => (volumeKey(b) === selected) - (volumeKey(a) === selected) || (room ? byRoom : byWaste)(a, b));
  const visible = new Set(shown.map(volumeKey));
  const groups = groupByNamespace(volumes).filter((g) => g.volumes.some((v) => visible.has(volumeKey(v)) || v === picked));
  const scale = Math.min(12, 260 / Math.max(...volumes.map((v) => v.sizeGiB), 1));
  const usedShare = sum.measuredGiB > 0 ? Math.round((sum.usedGiB / sum.measuredGiB) * 100) : null;

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader>
          <CardTitle>
            {priced ? `${money(sum.costPerMonth)} a month for ${formatGiB(sum.sizeGiB)} of volumes` : `${formatGiB(sum.sizeGiB)} of volumes`}
          </CardTitle>
          {usedShare != null && (
            <p className="text-sm text-muted-foreground">
              A volume is paid for by its size, not by what is in it. The ones in use are {usedShare}% full.
            </p>
          )}
        </CardHeader>
        <CardContent className="space-y-4">
          {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
            {sum.measured > 0 && (
              <Fact label="Free space you pay for" value={priced ? `${money(sum.emptyCostPerMonth)} a month` : formatGiB(sum.measuredGiB - sum.usedGiB)}
                detail={`${formatGiB(sum.usedGiB)} used of ${formatGiB(sum.measuredGiB)}, measured on ${sum.measured} of ${sum.volumes} volumes`} />
            )}
            <Fact label="No pod uses them" value={sum.unused === 0 ? 'None' : `${sum.unused} ${sum.unused === 1 ? 'volume' : 'volumes'}`}
              detail={sum.unused === 0 ? 'Each has a pod that uses it' : [formatGiB(sum.unusedGiB), priced && `${money(sum.unusedCostPerMonth)} a month`].filter(Boolean).join(', ')} />
            <Fact label="Almost full" value={volumes.filter(isFull).length || 'None'} detail={sum.measured > 0 ? '85% or more in use' : 'Not measured'}>
              <FillingUp volumes={volumes} onShow={() => setFilter('filling')} />
            </Fact>
          </div>
          {sum.oversized > 0 && (
            <div className="rounded-md border border-emerald-600/40 bg-emerald-600/5 px-3 py-2 text-sm">
              <p className="font-medium">
                {sum.oversized === 1 ? '1 volume is' : `${sum.oversized} volumes are`} far too large: smaller ones would cost {money(sum.oversizedSavePerMonth)} less a month.
              </p>
              <p className="mt-0.5 text-xs text-muted-foreground">
                Estimated, with room for twice the data of now and 90 days of growth, read from {sum.growthDays} {sum.growthDays === 1 ? 'day' : 'days'} only.
                Savings under {money(1)} a month are left out.{' '}
                <button type="button" className="font-medium text-primary hover:underline" onClick={() => setFilter('large')}>Show them</button>
              </p>
            </div>
          )}
          {data.notes.map((n) => <p key={n} className="text-sm text-amber-800 dark:text-amber-300">{n}</p>)}
          {priced && (
            <p className="text-xs text-muted-foreground">
              List price of the size, for a full month. Extra IOPS and throughput on AWS, snapshots and discounts are not included.
              {sum.unpriced > 0 && ` ${sum.unpriced} ${sum.unpriced === 1 ? 'volume has' : 'volumes have'} no price and ${sum.unpriced === 1 ? 'is' : 'are'} left out.`}
            </p>
          )}
        </CardContent>
      </Card>

      <div className="flex flex-wrap items-center gap-2">
        <div className="flex flex-wrap gap-1" role="group" aria-label="Which volumes">
          {FILTERS.map((f) => (
            <button key={f.id} type="button" aria-pressed={filter === f.id} onClick={() => setFilter(f.id)}
              className={cn('rounded-md border px-3 py-1.5 text-sm', filter === f.id ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
              {f.label} {volumes.filter(f.test).length}
            </button>
          ))}
        </div>
        <input type="search" value={text} onChange={(e) => setText(e.target.value)} aria-label="Find a volume, namespace or workload" title={FIND_HINT}
          placeholder="Volume, namespace or workload" className="h-9 min-w-0 flex-1 rounded-md border bg-background px-3 text-sm sm:max-w-xs" />
      </div>

      <Card>
        <CardHeader className="pb-3">
          <CardTitle className="text-lg">By namespace</CardTitle>
          <p className="text-sm text-muted-foreground">Each volume is a tank: as wide as it is large, filled as far as it holds data.</p>
          <Legend />
        </CardHeader>
        <CardContent>
          <ul className="grid grid-cols-1 gap-x-8 gap-y-5 lg:grid-cols-2">
            {(allNamespaces ? groups : groups.slice(0, NAMESPACES)).map((g) => (
              <li key={g.name} className="min-w-0">
                <div className="mb-1 flex justify-between gap-3 text-sm">
                  <span className="truncate font-medium" title={g.name}>{g.name}</span>
                  <span className="shrink-0 tabular-nums text-muted-foreground">
                    {[formatGiB(g.sizeGiB), g.cost != null && `${money(g.cost)} a month`].filter(Boolean).join(', ')}
                  </span>
                </div>
                <div className="flex flex-wrap gap-1">
                  {g.volumes.map((v) => (
                    <Tank key={volumeKey(v)} volume={v} scale={scale} money={money} selected={volumeKey(v) === selected}
                      dimmed={!visible.has(volumeKey(v))} onSelect={() => setSelected(volumeKey(v) === selected ? '' : volumeKey(v))} />
                  ))}
                </div>
                {picked && g.volumes.includes(picked) && (
                  <ul className="mt-2 rounded-md border px-3" aria-label="Selected volume"><VolumeRow volume={picked} money={money} /></ul>
                )}
              </li>
            ))}
          </ul>
          {groups.length === 0 && <p className="text-sm text-muted-foreground">No namespace has one.</p>}
          {!allNamespaces && groups.length > NAMESPACES && (
            <button type="button" className="mt-4 text-sm font-medium text-primary hover:underline" onClick={() => setAllNamespaces(true)}>Show all {groups.length} namespaces</button>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="pb-1">
          <CardTitle className="text-lg">{room ? 'What runs out of room first' : 'Where free space costs the most'}</CardTitle>
          <p className="text-sm text-muted-foreground">
            {room
              ? 'Make it larger or delete old data before it is full. Its storage class says if it can grow while it is in use.'
              : 'A volume can grow but not shrink: to pay for less, copy the data to a smaller one. Before you delete one that no pod uses, check that no job and no workload scaled to zero needs it.'}
          </p>
        </CardHeader>
        <CardContent>
          {list.length === 0 && <p className="py-4 text-sm text-muted-foreground">No volume matches.</p>}
          <ul className="divide-y">
            {(showAll ? list : list.slice(0, LIST)).map((v) => <VolumeRow key={volumeKey(v)} volume={v} money={money} selected={volumeKey(v) === selected} />)}
          </ul>
          {!showAll && list.length > LIST && (
            <button type="button" className="mt-2 text-sm font-medium text-primary hover:underline" onClick={() => setShowAll(true)}>Show all {list.length}</button>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
