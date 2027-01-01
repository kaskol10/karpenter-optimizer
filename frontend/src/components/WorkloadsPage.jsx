import React, { useCallback, useMemo, useState } from 'react';
import axios from 'axios';
import { Boxes } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SimpleSelect } from './ui/simple-select';
import { SkeletonRows } from './ui/skeleton';
import { MetaLine } from './NodeBits';
import { RightsizeNote, Room, RoomNote } from './RightsizeNote';
import { API_URL } from '../lib/api';
import { holderCosts, ranText, realMonth, restText } from '../lib/costs';
import { formatCurrency } from '../lib/currency';
import { formatCarbon } from '../lib/footprint';
import { withRooms } from '../lib/rightsize';
import { KEEPS_NOTE, SORTS, allWorkloads, amount, gpuText, idleText, isIdle, keepsText, meters, over, quietText, rowsOf, totals, typeName, typesOf, unitOf, withFootprint, withRecorded } from '../lib/workloads';
import { oldNote, refreshEvery } from '../lib/loading';
import { usePolling } from '../hooks/usePolling';
import { useWorkloadFootprint } from '../hooks/useWorkloadFootprint';
import { useRightsize } from '../hooks/useRightsize';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';
import { FIND_HINT } from '../lib/find';

const LIST = 25;
const COLUMNS = 'lg:grid-cols-[minmax(0,1.7fr)_repeat(3,minmax(0,1fr))_6.5rem]';

// Meter is what is really used, as a bar inside what is requested.
function Meter({ m }) {
  const more = over(m);
  const share = m.used === null ? 0 : Math.min(m.of > 0 ? m.used / m.of : 1, 1) * 100;
  return (
    <div className="min-w-0 text-xs" title={m.note || undefined}>
      <p className="text-muted-foreground lg:sr-only">{m.label}</p>
      <p className="tabular-nums">
        {m.used === null
          ? <>{amount(m.of)} {unitOf(m, m.of)}<span className="text-muted-foreground">, use not measured</span></>
          : <><span className="font-medium">{amount(m.used)}</span>{m.of > 0 && ` of ${amount(m.of)}`} {unitOf(m, m.of || m.used)}</>}
      </p>
      <div className="mt-1 h-1.5 overflow-hidden rounded-sm bg-primary/20" aria-hidden="true">
        {share > 0 && <div className={cn('h-full min-w-[2px]', more ? 'bg-amber-600 dark:bg-amber-400' : 'bg-primary')} style={{ width: `${share}%` }} />}
      </div>
      {more && <p className="mt-0.5 text-amber-800 dark:text-amber-300">{m.of > 0 ? 'More than requested' : 'Requests nothing'}</p>}
      {m.note && <p className="mt-0.5 text-muted-foreground">{m.note}</p>}
    </div>
  );
}

const PodMeters = ({ w, cpu, memory }) => (isIdle(w)
  ? <p className="text-xs text-muted-foreground sm:col-span-2">No pod on a node</p>
  : <><Meter m={cpu} /><Meter m={memory} /></>);

function Row({ w, money, link }) {
  const all = meters(w);
  const [cpu, memory, volumes] = all;
  const find = encodeURIComponent(`${w.namespace}/${w.name}`);
  const low = over(cpu) || over(memory);
  const high = w.measuredPods > 0 && (cpu.used < cpu.of / 2 || memory.used < memory.of / 2);
  return (
    <li className={cn('grid grid-cols-2 gap-x-4 gap-y-2 py-3 text-sm sm:grid-cols-3 lg:items-start', COLUMNS)}>
      <div className="col-span-2 flex min-w-0 items-start justify-between gap-4 sm:col-span-3 lg:col-span-1 lg:block">
        <div className="min-w-0">
          <p className="break-words font-medium">{w.name}</p>
          <MetaLine className="break-words" items={[w.namespace, typeName(w.type), `${w.pods} ${w.pods === 1 ? 'pod' : 'pods'}`, gpuText(w), w.nowPerMonth === undefined && w.gpuNodesPerMonth > 0 && `${money(w.gpuNodesPerMonth)} of GPU nodes`]} />
          <MetaLine
            className="mt-0.5"
            items={[
              (low || high) && link(`/optimize/requests?${low ? 'show=raise&' : ''}find=${find}`, 'What it could request'),
              w.volumes > 0 && link(`/cluster/storage?find=${encodeURIComponent(w.name)}`, w.volumes === 1 ? 'Its volume' : `Its ${w.volumes} volumes`),
            ]}
          />
          {w.keeps && <p className="mt-0.5 text-xs">{keepsText(w, money)}</p>}
          {w.quiet && <p className="mt-0.5 text-xs text-amber-800 dark:text-amber-300">{quietText(w)}</p>}
        </div>
        <Cost w={w} money={money} className="lg:hidden" />
      </div>
      <PodMeters w={w} cpu={cpu} memory={memory} />
      {volumes ? <Meter m={volumes} /> : <span className="hidden text-xs text-muted-foreground lg:block">No volumes</span>}
      <Cost w={w} money={money} className="hidden lg:block" />
    </li>
  );
}

// Now is what a workload costs at this moment, when the amount above is of the
// recorded days and far from it: one that waits for a node at night costs its
// volume only.
function Now({ w, money }) {
  if (w.nowPerMonth === undefined || Math.max(w.costPerMonth, w.nowPerMonth) < 1 || Math.abs(w.nowPerMonth - w.costPerMonth) < w.costPerMonth / 4) return null;
  return <p className="text-xs font-normal text-muted-foreground">{money(w.nowPerMonth)} now</p>;
}

const Carbon = ({ kg }) => (kg > 0 ? <p className="text-xs font-normal text-muted-foreground">≈ {formatCarbon(kg)} CO₂e</p> : null);

function Cost({ w, money, className }) {
  return (
    <div className={cn('shrink-0 text-right tabular-nums', className)}>
      <p className="font-medium">{w.costPerMonth > 0 ? money(w.costPerMonth) : (w.nowPerMonth > 0 ? 'Not there then' : 'No price')}</p>
      {w.unpriced > 0 && w.costPerMonth > 0 && <p className="text-xs text-muted-foreground">part has no price</p>}
      <Now w={w} money={money} />
      <Carbon kg={w.kgPerMonth} />
      <Room perMonth={w.roomPerMonth} money={money} />
    </div>
  );
}

// WorkloadsPage lists every workload that runs: its pods and volumes, what it
// requests, what it really uses and what that costs. Same figures as Costs.
export default function WorkloadsPage({ onOpenPath }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const [type, setType] = useUrlParam('type', 'all');
  const [sort, setSort] = useUrlParam('sort', 'cost', SORTS.map((s) => s.value));
  const [text, setText] = useUrlParam('find');
  const [show, setShow] = useUrlParam('show', 'all', ['all', 'quiet', 'idle']);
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
  usePolling(load, refreshEvery(data));

  const footprint = useWorkloadFootprint();
  const fits = useRightsize();
  const missing = [!footprint && 'footprint', !fits && 'room'];
  const order = missing.includes(sort) ? 'cost' : sort;
  const workloads = useMemo(() => (data ? withFootprint(allWorkloads(withRooms(data, fits)), footprint) : []), [data, footprint, fits]);
  const real = useMemo(() => (data ? realMonth(data) : null), [data]);
  const past = real?.holders?.length > 0; // the costs are of the recorded days
  const rows = useMemo(
    () => rowsOf(past ? withRecorded(workloads, holderCosts(real)) : workloads, { type, text, sort: order, show }),
    [workloads, past, real, type, text, order, show],
  );

  if (!data) {
    return error
      ? <EmptyState icon={Boxes} title="The workloads could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={6} />;
  }
  if (workloads.length === 0) {
    return <EmptyState icon={Boxes} title="Nothing runs in this cluster" hint="Workloads show here once they have a pod on a node." onRetry={load} />;
  }

  const filters = [
    { id: 'quiet', label: 'Hardly any traffic', count: workloads.filter((w) => w.quiet).length },
    { id: 'idle', label: 'No pod on a node', count: workloads.filter(isIdle).length },
  ].filter((f) => f.count > 0 || show === f.id);
  const money = (v) => formatCurrency(v, data.currency);
  const sum = totals(rows);
  const together = meters(sum);
  const idle = idleText(workloads, money);
  const sorts = SORTS.filter((s) => !missing.includes(s.value));
  const narrowed = rows.length < workloads.length;
  const link = (path, label) => (
    <a href={path} className="text-primary hover:underline" onClick={(e) => { if (onOpenPath && !e.metaKey && !e.ctrlKey && !e.shiftKey) { e.preventDefault(); onOpenPath(path); } }}>{label}</a>
  );

  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle>{rows.length}{narrowed && ` of ${workloads.length}`} {workloads.length === 1 ? 'workload' : 'workloads'}, {sum.pods} {sum.pods === 1 ? 'pod' : 'pods'}{sum.costPerMonth > 0 && `, ${money(sum.costPerMonth)} a month${past ? `, as they ran ${ranText(real)}` : ''}`}{sum.kgPerMonth > 0 && `, ≈ ${formatCarbon(sum.kgPerMonth)} CO₂e`}</CardTitle>
        <p className="text-sm text-muted-foreground">What each one really uses, of what it requests. The bar is full when it uses all of it.</p>
        {past && <p className="text-sm">Costs are what each one really held {ranText(real)}, at the hours its pods were there; pods, use and requests are of now.{!narrowed && ` The cluster ran at ${money(real.costPerMonth)} a month in all: the rest is free room, unused volumes and what is gone since.`} {link('/cluster/costs', 'See the costs')}</p>}
        {!real && !narrowed && sum.costPerMonth > 0 && data.costPerMonth > sum.costPerMonth && (
          <p className="text-sm">The cluster costs {money(data.costPerMonth)} in all: the rest is {restText(data)}. {link('/cluster/costs', 'See the costs')}</p>
        )}
        {oldNote(data) && <p role="status" className="text-sm text-muted-foreground">{oldNote(data)}</p>}
        {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
        {show === 'quiet' && (
          <p className="text-sm">Each pod received at most 10 MB a day, about what health checks alone make, and hardly used the CPU. A tool opened now and then, a standby or a webhook looks the same: ask who needs it before you stop it.</p>
        )}
        {show === 'idle' && (
          <p className="text-sm">Their pods wait for a node, for example one that only runs in working hours. The volumes may hold data that nothing else has, or only a copy that saves time at the next start: ask before you delete one.</p>
        )}
        {show !== 'idle' && idle && (
          <p className="text-sm">{idle} <button type="button" className="text-primary hover:underline" onClick={() => setShow('idle')}>Show them</button></p>
        )}
        {show !== 'idle' && (narrowed
          ? <RoomNote fits={fits} rows={rows} money={money} link={link} find={text.trim()} />
          : <RightsizeNote fits={fits} money={money} link={link} gpus={data.gpu?.nodes > 0} />)}
        {data.notes.map((n) => <p key={n} className="text-sm text-amber-800 dark:text-amber-300">{n}</p>)}
        <div className="flex flex-wrap items-center gap-2 pt-2">
          <div className="flex flex-wrap gap-1" role="group" aria-label="Type">
            {typesOf(workloads).map((t) => (
              <button key={t.id} type="button" aria-pressed={type === t.id} onClick={() => setType(t.id)}
                className={cn('rounded-md border px-3 py-1.5 text-sm', type === t.id ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
                {t.label}
              </button>
            ))}
          </div>
          {filters.map((f) => (
            <button key={f.id} type="button" aria-pressed={show === f.id} onClick={() => setShow(show === f.id ? 'all' : f.id)}
              className={cn('rounded-md border px-3 py-1.5 text-sm', show === f.id ? 'border-primary bg-primary/10 font-medium' : 'text-muted-foreground hover:bg-muted')}>
              {f.label} {f.count}
            </button>
          ))}
          <SimpleSelect value={order} onValueChange={setSort} options={sorts} ariaLabel="Order" className="h-9 w-[200px]" />
          <input type="search" value={text} onChange={(e) => setText(e.target.value)} aria-label="Find a workload or namespace" title={FIND_HINT}
            placeholder="Workload or namespace" className="h-9 min-w-[12rem] flex-1 rounded-md border bg-background px-3 text-sm sm:max-w-xs" />
        </div>
      </CardHeader>
      <CardContent>
        {rows.length === 0 && <p className="py-4 text-sm text-muted-foreground">No workload matches.</p>}
        {rows.length > 0 && (
          <>
            <div className={cn('hidden gap-x-4 border-b pb-2 text-xs text-muted-foreground lg:grid', COLUMNS)} aria-hidden="true">
              <span>Workload</span><span>CPU</span><span>Memory</span><span>Volumes</span><span className="text-right">Cost a month</span>
            </div>
            <div className={cn('grid grid-cols-2 gap-x-4 gap-y-2 border-b py-3 text-sm sm:grid-cols-3', COLUMNS)} role="group" aria-label="Together">
              <p className="col-span-2 font-medium sm:col-span-3 lg:col-span-1">Together</p>
              <PodMeters w={sum} cpu={together[0]} memory={together[1]} />
              {together[2] && <Meter m={together[2]} />}
              {(sum.costPerMonth > 0 || sum.kgPerMonth > 0) && (
                <div className="hidden text-right font-medium tabular-nums lg:col-start-5 lg:block">
                  {sum.costPerMonth > 0 && <p>{money(sum.costPerMonth)}</p>}
                  <Carbon kg={sum.kgPerMonth} />
                </div>
              )}
            </div>
            <ul className="divide-y" aria-label="Workloads">
              {(showAll ? rows : rows.slice(0, LIST)).map((w) => <Row key={`${w.namespace}/${w.name}`} w={w} money={money} link={link} />)}
            </ul>
          </>
        )}
        {!showAll && rows.length > LIST && (
          <button type="button" className="mt-2 text-sm font-medium text-primary hover:underline" onClick={() => setShowAll(true)}>Show all {rows.length}</button>
        )}
        <p className="mt-4 border-t pt-3 text-xs text-muted-foreground">
          {data.usageWindow && `Really used: ${data.usageWindow} for each pod, from ${data.usageSource === 'prometheus' ? 'Prometheus' : 'metrics-server'}, added up. For volumes, the data in them now. `}
          {past ? 'Costs are estimated from the prices of those days.' : 'Costs are estimated from today\'s prices.'}
          {rows.some((w) => w.keeps) && ` ${KEEPS_NOTE}`}
          {footprint && ` The footprint is an estimate for the nodes at today's size, not for volumes, split like their cost${footprint.notEstimated > 0 ? `; ${footprint.notEstimated} of ${footprint.nodes} nodes have none yet` : ''}.`}
          {' '}Workloads without a pod on a node are only listed when one of their pods has a volume.
        </p>
      </CardContent>
    </Card>
  );
}
