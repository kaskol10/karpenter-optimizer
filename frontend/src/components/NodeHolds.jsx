import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { SkeletonRows } from './ui/skeleton';
import { MetaLine } from './NodeBits';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { groupByReason, holdLines, makerNotes, totals } from '../lib/nodeHolds';
import { shortName } from '../lib/nodes';
import { usePolling } from '../hooks/usePolling';

const LIST = 10;
const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

function HeldNode({ node, money, onOpenPath }) {
  const path = `/cluster/topology?node=${encodeURIComponent(node.name)}`;
  const open = (e) => {
    if (onOpenPath && !e.metaKey && !e.ctrlKey && !e.shiftKey) { e.preventDefault(); onOpenPath(path); }
  };
  const holds = holdLines(node.holds);
  return (
    <li className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-4 gap-y-1 py-3 text-sm lg:grid-cols-[minmax(0,1fr)_minmax(0,1.6fr)_9rem]">
      <div className="min-w-0">
        <p className="break-words font-medium" title={node.name}><a href={path} onClick={open} className="text-primary hover:underline">{shortName(node.name)}</a></p>
        <MetaLine items={[node.nodePool, node.instanceType, node.capacityType]} />
      </div>
      <ul className="order-last col-span-2 min-w-0 space-y-0.5 lg:order-none lg:col-span-1" aria-label={`What holds ${shortName(node.name)}`}>
        {holds.map((h) => <li key={h} className="break-words">{h}</li>)}
      </ul>
      <div className="text-right tabular-nums">
        <p className="font-medium">{node.costPerMonth == null ? 'No price' : money(node.costPerMonth)}</p>
        {node.freePerMonth != null && <p className="text-xs text-muted-foreground">{money(node.freePerMonth)} free</p>}
      </div>
    </li>
  );
}

function Reason({ reason, money, onOpenPath }) {
  const [all, setAll] = useState(false);
  const nodes = all ? reason.nodes : reason.nodes.slice(0, LIST);
  return (
    <section className="border-t pt-4">
      <div className="flex items-baseline justify-between gap-4">
        <h3 className="min-w-0 font-semibold">{reason.title}</h3>
        <p className="shrink-0 text-sm tabular-nums">{plural(reason.nodes.length, 'node')}{reason.cost > 0 && `, ${money(reason.cost)}`}</p>
      </div>
      <p className="mt-1 max-w-3xl text-sm text-muted-foreground">{reason.text}</p>
      {reason.id === 'budget' && makerNotes(reason.nodes).map((n) => <p key={n} className="mt-2 max-w-3xl text-sm">{n}</p>)}
      <ul className="mt-2 divide-y" aria-label={reason.title}>
        {nodes.map((n) => <HeldNode key={n.name} node={n} money={money} onOpenPath={onOpenPath} />)}
      </ul>
      {nodes.length < reason.nodes.length && (
        <button type="button" className="text-sm font-medium text-primary hover:underline" onClick={() => setAll(true)}>Show all {reason.nodes.length}</button>
      )}
    </section>
  );
}

// NodeHolds says, for every Karpenter node, why Karpenter leaves it as it is.
// Shows nothing in a cluster without Karpenter nodes.
export default function NodeHolds({ onOpenPath }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/disruptions/holds`);
      setData(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, 60000);

  if (!data) return error ? <p className="text-sm text-muted-foreground">Why nodes stay could not be read: {error}</p> : <SkeletonRows rows={4} />;
  if (data.nodes.length === 0) return null;

  const money = (v) => formatCurrency(v, data.currency);
  const t = totals(data.nodes);
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t.stuck > 0 ? `Karpenter cannot move ${t.stuck} of its ${plural(t.nodes, 'node')}` : 'Why each node stays'}</CardTitle>
        {t.stuck > 0 && t.stuckCost > 0 && (
          <p className="text-sm">
            They cost {money(t.stuckCost)} of {money(t.cost)} a month{t.stuckFree > 0 && `, and ${money(t.stuckFree)} of that is free room`}. Karpenter cannot save there until what holds them is gone.
          </p>
        )}
        <p className="text-sm text-muted-foreground">{data.complete ? 'Every budget and pod that holds a node now is listed: all of them have to change before Karpenter can move it. The other reasons are what Karpenter wrote in the last two hours.' : 'From what Karpenter wrote in the last two hours. It names one thing at a time, so there can be more.'} Costs are at today’s prices.</p>
      </CardHeader>
      <CardContent className="space-y-6">
        {groupByReason(data.nodes).map((r) => <Reason key={r.id} reason={r} money={money} onOpenPath={onOpenPath} />)}
      </CardContent>
    </Card>
  );
}
