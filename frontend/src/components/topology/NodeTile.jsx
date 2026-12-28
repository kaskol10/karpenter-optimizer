import React from 'react';
import { cn } from '../../lib/utils';
import { formatCurrency } from '../../lib/currency';
import { largest, nodeStrips } from '../../lib/nodeStrips';
import { busyText, monthly, shortName } from '../../lib/nodes';
import { lensColor } from '../../lib/topologyLenses';
import { LeavingBadge, NotReadyBadge, nodeStateText } from '../NodeBits';

const CHANGE_LABEL = { added: ' (launched since then)' };

export const tileLabel = (node, value, drained) =>
  `${node.name}: ${node.change === 'removed' ? 'removed since then' : value}${nodeStateText(node) ? `, ${nodeStateText(node)}` : ''}${CHANGE_LABEL[node.change] || ''}${drained ? ' (simulated drain)' : ''}`;

function Strip({ strip }) {
  return (
    <span className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
      <span className="w-7 shrink-0">{strip.label}</span>
      <span className="flex h-4 min-w-0 flex-1 gap-px overflow-hidden rounded-sm bg-muted ring-1 ring-inset ring-border">
        {strip.cells.map((c) => (
          <span key={c.key} title={c.title} className={cn('block h-full overflow-hidden bg-primary/30', c.dim && 'opacity-20')}
            style={{ width: `${Math.min(c.share, 1) * 100}%` }}>
            <span className={cn('block h-full', c.over ? 'bg-amber-600' : 'bg-primary')} style={{ width: `${(c.used || 0) * 100}%` }} />
          </span>
        ))}
      </span>
      <span className="w-8 shrink-0 text-right tabular-nums">{Math.round(strip.requested * 100)}%</span>
    </span>
  );
}

export function StripLegend() {
  const items = [['bg-primary', 'Really used'], ['bg-amber-600', 'Uses more than it requests'], ['bg-primary/30', 'Requested, not used or not measured'], ['bg-muted ring-1 ring-inset ring-border', 'Free']];
  return (
    <div className="space-y-1 text-xs text-muted-foreground">
      <ul className="flex flex-wrap gap-x-4 gap-y-1" aria-label="What the strips show">
        {items.map(([fill, label]) => (
          <li key={label} className="flex items-center gap-1.5">
            <span className={cn('h-2.5 w-2.5 rounded-sm', fill)} aria-hidden="true" />{label}
          </li>
        ))}
      </ul>
      <p>Each cell is a workload, as wide as what it requests. Pods that request nothing have no cell. The % is requested.</p>
    </div>
  );
}

// NodeTile is one node on the Cluster and NodePool levels: what it is, what it
// costs a month, and its workloads. The edge has the colour of the lens.
export function NodeTile({ node, lens, ctx, onSelect, drained = false, matches }) {
  const c = lensColor(lens, node, ctx);
  const cost = monthly(node);
  const ghost = node.change === 'removed';
  const strips = ghost ? [] : nodeStrips(node, matches);
  const most = largest(strips);
  const facts = [node.instanceType, node.capacityType, node.zone].filter(Boolean).join(' · ');
  return (
    <button
      type="button"
      onClick={() => onSelect(node.name)}
      aria-label={tileLabel(node, c.value, drained)}
      className={cn(
        'flex h-full w-full flex-col items-stretch justify-start rounded-md border border-l-[6px] bg-card p-2.5 text-left hover:bg-muted/40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
        drained && 'opacity-40',
        node.change === 'added' && 'ring-2 ring-emerald-500',
        ghost && 'border-dashed border-red-500',
      )}
      style={ghost ? undefined : { borderLeftColor: c.fill }}
    >
      <span className="flex items-baseline justify-between gap-2 text-sm">
        <span className="min-w-0 break-all font-medium" title={node.name}>{shortName(node.name)}</span>
        <span className="shrink-0 tabular-nums">{cost === null ? 'No price' : formatCurrency(cost, ctx.currency)}</span>
      </span>
      <span className="flex justify-between gap-2 text-[11px] text-muted-foreground">
        <span className="min-w-0 break-words">{facts}</span>
        {lens !== 'cost' && <span className="shrink-0 font-medium text-foreground" title={c.title}>{ghost ? 'removed' : c.value}</span>}
      </span>
      {node.notReady && <span className="mt-1 block"><NotReadyBadge node={node} /></span>}
      {node.leavingSince && <span className="mt-1 block"><LeavingBadge node={node} /></span>}
      {!ghost && (
        <span className="mt-2 block space-y-1">
          {strips.map((s) => <Strip key={s.id} strip={s} />)}
          {most && <span className="block break-words text-[11px] text-muted-foreground">{most}</span>}
          {node.gpuBusyPercent != null && <span className="block text-[11px] text-muted-foreground">GPUs worked {busyText(node.gpuBusyPercent)} of the time (24 h)</span>}
        </span>
      )}
    </button>
  );
}
