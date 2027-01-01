import React, { useCallback, useMemo, useState } from 'react';
import axios from 'axios';
import { ChevronDown, Server } from 'lucide-react';
import { CapacityWhatIf } from './CapacityWhatIf';
import { GpuSummaryBadge, LeavingBadge, MetaLine, NotReadyBadge, livePrice } from './NodeBits';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SimpleSelect } from './ui/simple-select';
import { SkeletonRows } from './ui/skeleton';
import { API_URL } from '../lib/api';
import { perMonth, whatIfOptions } from '../lib/capacityWhatIf';
import { formatCurrency } from '../lib/currency';
import { SORTS, ageText, costOf, matchingPods, monthly, podAmounts, podCost, podsByRequest, podsCost, poolsOf, roomText, rooms, shortName, verdict, whereText } from '../lib/nodes';
import { WHY_NOTE, spareNodes, whyNodes } from '../lib/nodeWhy';
import { FIND_HINT } from '../lib/find';
import { refreshEvery } from '../lib/loading';
import { usePolling } from '../hooks/usePolling';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';

const COLUMNS = 'lg:grid-cols-[minmax(0,1.5fr)_repeat(2,minmax(0,1fr))_5.5rem_6.5rem]';
const LIST = 15;
const NAMED = 3;
const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

// Room is a node (or a pool) as one bar: really used, requested on top of
// that, and free.
function Room({ room }) {
  const part = (v) => (room.total > 0 ? Math.min(Math.max(v, 0) / room.total, 1) * 100 : 0);
  const used = part(room.used || 0);
  const [first, ...rest] = roomText(room).filter(Boolean);
  return (
    <div className="min-w-0 text-xs">
      <p className="text-muted-foreground lg:sr-only">{room.label}</p>
      <p className="tabular-nums"><span className="font-medium">{first}</span>{rest.length > 1 ? ', ' : ' '}{rest.join(' ')}</p>
      <div className="mt-1 flex h-2 overflow-hidden rounded-sm bg-muted ring-1 ring-inset ring-border" aria-hidden="true">
        <div className="h-full bg-primary" style={{ width: `${used}%` }} />
        <div className="h-full bg-primary/30" style={{ width: `${Math.max(part(room.requested) - used, 0)}%` }} />
      </div>
    </div>
  );
}

function Legend() {
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground" aria-label="Bars">
      {[['bg-primary', 'Really used'], ['bg-primary/30', 'Requested, not used'], ['bg-muted ring-1 ring-inset ring-border', 'Free']].map(([fill, label]) => (
        <li key={label} className="flex items-center gap-1.5"><span className={cn('h-3 w-3 rounded-sm', fill)} aria-hidden="true" />{label}</li>
      ))}
    </ul>
  );
}

function Pods({ node, id, money, found }) {
  const [all, setAll] = useState(false);
  const sorted = podsByRequest(node);
  const pods = [...sorted.filter((p) => found.includes(p)), ...sorted.filter((p) => !found.includes(p))];
  return (
    <div id={id} className="col-span-2 rounded-md bg-muted/50 p-3 lg:col-span-5">
      <ul className="grid gap-x-8 gap-y-1.5 text-xs lg:grid-cols-2" aria-label={`Pods on ${shortName(node.name)}`}>
        {(all ? pods : pods.slice(0, LIST)).map((p) => (
          <li key={`${p.namespace}/${p.name}`} className="flex flex-wrap items-baseline justify-between gap-x-3 sm:flex-nowrap">
            <span className={cn('min-w-0 break-all', found.includes(p) && 'font-semibold')}>{p.namespace}/{p.name}</span>
            <span className="ml-auto shrink-0 text-right tabular-nums text-muted-foreground">
              {podAmounts(p)}
              {podCost(p, money) && <span className="ml-2 font-medium text-foreground sm:ml-0 sm:block">{podCost(p, money)}<span className="sr-only sm:not-sr-only"> a month</span></span>}
            </span>
          </li>
        ))}
      </ul>
      {!all && pods.length > LIST && <button type="button" className="mt-2 text-xs font-medium text-primary hover:underline" onClick={() => setAll(true)}>Show all {pods.length}</button>}
      {node.podCount > pods.length && <p className="mt-2 text-xs text-muted-foreground">{node.podCount - pods.length} more are not listed.</p>}
    </div>
  );
}

function NodeRow({ node, why, money, text, link }) {
  const [open, setOpen] = useState(false);
  const cost = monthly(node);
  const spare = verdict(node);
  const found = matchingPods(node, text);
  const held = podsCost(found);
  const id = `pods-${node.name}`;
  const price = (
    <>
      <span className="font-medium">{cost === null ? 'No price' : money(cost)}</span>
      {cost !== null && !livePrice(node.costSource) && <span className="block text-xs text-muted-foreground">estimated</span>}
    </>
  );
  return (
    <li className={cn('grid grid-cols-2 gap-x-4 gap-y-2 py-3 text-sm lg:items-start', COLUMNS)}>
      <div className="col-span-2 flex min-w-0 items-start justify-between gap-4 lg:col-span-1 lg:block">
        <div className="min-w-0">
          <p className="break-words font-medium" title={node.name}>{link(`/cluster/topology?node=${encodeURIComponent(node.name)}`, shortName(node.name))}</p>
          <MetaLine items={[node.instanceType, node.capacityType, node.zone, node.architecture, ageText(node.creationTime)]} />
          {(node.notReady || node.leavingSince || node.gpuCapacity > 0 || spare) && (
            <div className="mt-1 flex flex-wrap gap-1.5">
              <NotReadyBadge node={node} />
              <LeavingBadge node={node} />
              <GpuSummaryBadge node={node} />
              {spare && <span className="rounded-full border border-amber-500 bg-amber-500/10 px-2 py-0.5 text-xs font-semibold text-amber-800 dark:text-amber-300">{spare}</span>}
            </div>
          )}
          {why && <p className="mt-0.5 break-words text-xs">{why}</p>}
          {found.length > 0 && <p className="mt-0.5 text-xs text-muted-foreground">Runs <span className="break-all">{found[0].namespace}/{found[0].name}</span>{found.length > 1 && ` and ${found.length - 1} more`}{held !== null && `, for ${money(held)} a month`}</p>}
        </div>
        <p className="shrink-0 text-right tabular-nums lg:hidden">{price}</p>
      </div>
      {rooms([node]).map((r) => <Room key={r.id} room={r} />)}
      <button type="button" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen((v) => !v)}
        className="col-span-2 inline-flex items-center gap-1 justify-self-start text-xs font-medium text-primary hover:underline lg:col-span-1">
        {plural(node.podCount, 'pod')}<ChevronDown className={cn('h-3.5 w-3.5', open && 'rotate-180')} aria-hidden="true" />
      </button>
      <p className="hidden text-right tabular-nums lg:block">{price}</p>
      {open && <Pods node={node} id={id} money={money} found={found} />}
    </li>
  );
}

// Other says in one line what the pool would cost on Spot or on-demand.
function otherText(whatIf, money) {
  return whatIfOptions(whatIf)
    .filter((o) => o.id !== 'current' && o.diffPerHour != null)
    .map((o) => `${o.label}: ${money(Math.abs(perMonth(o.diffPerHour)))} ${o.diffPerHour < 0 ? 'less' : 'more'} a month${o.diffPercent == null ? '' : ` (${o.diffPercent < 0 ? '−' : '+'}${Math.abs(o.diffPercent)}%)`}`)
    .join('. ');
}

function Pool({ pool, why, info, whole, money, text, link }) {
  const pods = pool.nodes.reduce((sum, n) => sum + n.podCount, 0);
  const taints = (info?.taints || []).map((t) => `${t.key}${t.value ? `=${t.value}` : ''}:${t.effect}`);
  const other = whole ? otherText(info?.capacityWhatIf, money) : ''; // it is about all its nodes
  return (
    <Card>
      <CardHeader className="pb-4">
        <div className="flex items-baseline justify-between gap-4">
          <CardTitle className="min-w-0 break-words text-lg">{pool.label}</CardTitle>
          <p className="shrink-0 text-lg font-semibold tabular-nums">{pool.cost > 0 ? money(pool.cost) : 'No price'}</p>
        </div>
        <MetaLine items={[plural(pool.nodes.length, 'node'), plural(pods, 'pod'), pool.cost > 0 && 'a month at today’s prices', pool.unpriced > 0 && pool.cost > 0 && `${pool.unpriced} without a price`, taints.length > 0 && `Taints: ${taints.join(', ')}`]} />
        {pool.nodes.length > 1 && <div className="grid gap-4 pt-2 sm:grid-cols-2 lg:max-w-3xl">{rooms(pool.nodes).map((r) => <div key={r.id}><p className="hidden text-xs text-muted-foreground lg:block">{r.label}</p><Room room={r} /></div>)}</div>}
        {other && (
          <details className="pt-1 text-sm">
            <summary className="cursor-pointer">{other}</summary>
            <div className="mt-3"><CapacityWhatIf whatIf={info.capacityWhatIf} /></div>
          </details>
        )}
      </CardHeader>
      <CardContent>
        <div className={cn('hidden gap-x-4 border-b pb-2 text-xs text-muted-foreground lg:grid', COLUMNS)} aria-hidden="true">
          <span>Node</span><span>CPU</span><span>Memory</span><span>Pods</span><span className="text-right">Cost a month</span>
        </div>
        <ul className="divide-y" aria-label={pool.name ? `Nodes of ${pool.name}` : pool.label}>
          {pool.nodes.map((n) => <NodeRow key={n.name} node={n} why={why.get(n.name)} money={money} text={text} link={link} />)}
        </ul>
      </CardContent>
    </Card>
  );
}

function usageText({ usage, usageLoading }) {
  if (usage) return `Really used: ${usage.window} for each pod, added up.`;
  return usageLoading ? 'What pods really use is still being read.' : 'What pods really use is not known: it needs Prometheus or metrics-server.';
}

// Named is a sentence about some nodes: what they cost, and the first few.
function Named({ nodes, money, link, children }) {
  const { cost } = costOf(nodes);
  return (
    <p className="text-sm">
      {children}{cost > 0 && `, for ${money(cost)} a month`}:{' '}
      {nodes.slice(0, NAMED).map((n, i) => <React.Fragment key={n.name}>{i > 0 && ', '}{link(`/cluster/topology?node=${encodeURIComponent(n.name)}`, shortName(n.name))}</React.Fragment>)}
      {nodes.length > NAMED && ` and ${nodes.length - NAMED} more`}.
    </p>
  );
}

// NodesPage lists the nodes by NodePool or node group: what they cost, how much of them is
// requested, how much is really used, and which ones are hardly needed.
export default function NodesPage({ onOpenPath }) {
  const [data, setData] = useState(null);
  const [pools, setPools] = useState([]);
  const [costs, setCosts] = useState(null);
  const [holds, setHolds] = useState(null);
  const [error, setError] = useState(null);
  const [sort, setSort] = useUrlParam('sort', 'cost', SORTS.map((s) => s.value));
  const [text, setText] = useUrlParam('find');

  const load = useCallback(async () => {
    // Taints, the other price and why a node is there are extra: the page works
    // without them, as in a cluster without Karpenter.
    axios.get(`${API_URL}/api/v1/nodepools`).then((res) => setPools(res.data.nodepools || [])).catch(() => {});
    axios.get(`${API_URL}/api/v1/costs`).then((res) => setCosts(res.data)).catch(() => {});
    axios.get(`${API_URL}/api/v1/disruptions/holds`).then((res) => setHolds(res.data)).catch(() => {});
    try {
      const res = await axios.get(`${API_URL}/api/v1/topology`, { params: { maxPodsPerNode: 1000 } });
      setData(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, refreshEvery(data));

  const nodes = useMemo(() => (data?.nodes || []).map((n) => ({ ...n, pods: n.pods || [], podCount: n.podCount || 0 })), [data]);
  const groups = useMemo(() => poolsOf(nodes, { text, sort }), [nodes, text, sort]);
  const why = useMemo(() => whyNodes(costs, holds), [costs, holds]);

  if (!data) {
    return error
      ? <EmptyState icon={Server} title="The nodes could not be read" hint={error} onRetry={load} />
      : <SkeletonRows rows={6} />;
  }
  if (nodes.length === 0) {
    return <EmptyState icon={Server} title="No nodes found" hint="Nodes show here once Kubernetes reports them." onRetry={load} />;
  }

  const money = (v) => formatCurrency(v, data.currency);
  const { cost, unpriced } = costOf(nodes);
  const spare = nodes.filter((n) => verdict(n));
  const fits = nodes.filter((n) => !verdict(n) && spareNodes(costs).includes(n.name));
  const shown = groups.reduce((sum, g) => sum + g.nodes.length, 0);
  const where = whereText(nodes, text, money);
  const link = (path, label) => (
    <a href={path} className="text-primary hover:underline" onClick={(e) => { if (onOpenPath && !e.metaKey && !e.ctrlKey && !e.shiftKey) { e.preventDefault(); onOpenPath(path); } }}>{label}</a>
  );

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader className="gap-1">
          <CardTitle>{plural(nodes.length, 'node')}{cost > 0 && `, ${money(cost)} a month`}</CardTitle>
          <p className="text-sm text-muted-foreground">
            {unpriced > 0 && cost > 0 && `${plural(unpriced, 'node')} without a price ${unpriced === 1 ? 'is' : 'are'} not in the total. `}
            {usageText(data)}
          </p>
          {spare.length > 0 && <Named nodes={spare} money={money} link={link}>{spare.length === 1 ? '1 node is' : `${spare.length} nodes are`} mostly free</Named>}
          {fits.length > 0 && <Named nodes={fits} money={money} link={link}>The pods of {plural(fits.length, 'node')} fit on the others by what they request</Named>}
          {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
          <Legend />
          <div className="flex flex-wrap items-center gap-2 pt-2">
            <SimpleSelect value={sort} onValueChange={setSort} options={SORTS} ariaLabel="Order" className="h-9 w-[180px]" />
            <input type="search" value={text} onChange={(e) => setText(e.target.value)} aria-label="Find a node, workload or pod" title={FIND_HINT}
              placeholder="Node, type, zone, workload or pod" className="h-9 min-w-[12rem] flex-1 rounded-md border bg-background px-3 text-sm sm:max-w-xs" />
            {shown < nodes.length && <p className="text-sm text-muted-foreground">{shown} of {plural(nodes.length, 'node')}</p>}
          </div>
          {where && <p className="text-sm">{where}</p>}
        </CardHeader>
      </Card>
      {groups.length === 0 && <p className="text-sm text-muted-foreground">No node matches.</p>}
      {groups.map((g) => (
        <Pool key={g.name} pool={g} why={why} info={pools.find((p) => p.name === g.name)} whole={shown === nodes.length} money={money} text={text} link={link} />
      ))}
      {why.size > 0 && <p className="text-xs text-muted-foreground">{WHY_NOTE}</p>}
    </div>
  );
}
