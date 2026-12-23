import React from 'react';
import { AlertTriangle, Check, Gpu } from 'lucide-react';
import { Badge } from './ui/badge';
import { cn } from '../lib/utils';

// Small pieces shared by the node views (Nodes tab, Topology) and the cost
// summaries, so each fact is shown the same way everywhere.

// MetaLine renders secondary facts as one quiet line ("g6e.12xlarge · spot ·
// eu-west-1b") instead of a row of badges. Falsy items are skipped, so
// callers can pass optional facts directly.
export function MetaLine({ items, className }) {
  const parts = items.filter(Boolean);
  if (parts.length === 0) return null;
  return (
    <p className={cn('text-xs text-muted-foreground', className)}>
      {parts.map((part, i) => (
        <React.Fragment key={i}>
          {i > 0 && <span aria-hidden="true"> · </span>}
          {part}
        </React.Fragment>
      ))}
    </p>
  );
}

// gpuSummaryText describes a node's GPUs. On HAMi nodes (fractional GPUs) the
// memory share is the meaningful number, since whole-GPU counts mislead.
export function gpuSummaryText(node) {
  const cards = `${node.gpuCapacity || 0}x ${node.gpuModel || 'GPU'}`;
  const memKnown = (node.gpuMemTotalMiB || 0) > 0;
  if (node.hamiDetected && memKnown) {
    const pct = Math.min(Math.round((node.gpuMemAllocatedMiB / node.gpuMemTotalMiB) * 100), 100);
    return `${cards} · ${pct}% GPU mem · ${node.gpuPods || 0} GPU pods`;
  }
  let text = `${cards} (${node.gpuAllocated || 0}/${node.gpuCapacity || 0})`;
  if (memKnown) {
    text += ` · ${(node.gpuMemAllocatedMiB / 1024).toFixed(0)}/${(node.gpuMemTotalMiB / 1024).toFixed(0)} GiB`;
  }
  return text;
}

// GpuSummaryBadge is the one badge a GPU node header carries: card count and
// model, plus memory or allocation. Renders nothing for CPU-only nodes.
export function GpuSummaryBadge({ node }) {
  if (!(node.gpuCapacity > 0 || node.gpuAllocated > 0)) return null;
  return (
    <Badge variant="outline" className="gap-1 border-purple-500 text-purple-700 dark:text-purple-300" title={node.gpuModel || 'GPU'}>
      <Gpu className="h-3.5 w-3.5" aria-hidden="true" />
      {gpuSummaryText(node)}
    </Badge>
  );
}

// notReadyText says how long a node has been down ("Not ready for 4h").
export function notReadyText(notReady, now = Date.now()) {
  const secs = (now - new Date(notReady?.since).getTime()) / 1000;
  if (!notReady?.since || Number.isNaN(secs)) return 'Not ready';
  if (secs < 60) return 'Not ready for under 1m';
  if (secs < 5400) return `Not ready for ${Math.round(secs / 60)}m`;
  if (secs < 172800) return `Not ready for ${Math.round(secs / 3600)}h`;
  return `Not ready for ${Math.round(secs / 86400)}d`;
}

const NOT_READY_REASONS = {
  NodeStatusUnknown: 'The node stopped reporting to Kubernetes.',
  KubeletNotReady: 'The node reports that it cannot run pods.',
};

export function notReadyReason(notReady) {
  return NOT_READY_REASONS[notReady?.reason] || notReady?.reason || '';
}

// NotReadyBadge marks a node whose Ready condition is not True. Renders
// nothing for a healthy node.
export function NotReadyBadge({ node }) {
  if (!node.notReady) return null;
  return (
    <span
      className="inline-flex items-center gap-1 rounded-full border border-red-500 bg-red-500/10 px-2 py-0.5 text-xs font-semibold text-red-700 dark:text-red-300"
      title={notReadyReason(node.notReady)}
    >
      <AlertTriangle className="h-3.5 w-3.5" aria-hidden="true" />
      {notReadyText(node.notReady)}
    </span>
  );
}

// NotReadyNodes is the Overview's warning: which nodes are down, since when,
// and a way to each one. Renders nothing when every node is ready.
export function NotReadyNodes({ nodes, onOpenNode }) {
  if (!nodes?.length) return null;
  return (
    <div role="alert" className="rounded-lg border border-red-500/60 bg-red-500/10 p-4">
      <p className="flex items-center gap-2 font-semibold">
        <AlertTriangle className="h-5 w-5 shrink-0 text-red-600 dark:text-red-400" aria-hidden="true" />
        {nodes.length === 1 ? '1 node is not ready' : `${nodes.length} nodes are not ready`}
      </p>
      <p className="mt-1 text-sm text-muted-foreground">
        Pods with disks attached to a node that is down cannot start elsewhere until the node is removed or comes back.
      </p>
      <ul className="mt-2 space-y-1 text-sm">
        {nodes.map((n) => (
          <li key={n.name} className="flex flex-wrap items-baseline gap-x-2">
            <button type="button" onClick={() => onOpenNode?.(n.name)} className="break-all text-left font-mono font-semibold underline underline-offset-2">
              {n.name}
            </button>
            <MetaLine items={[notReadyText(n), n.nodePool && `NodePool ${n.nodePool}`, notReadyReason(n)]} />
          </li>
        ))}
      </ul>
    </div>
  );
}

const PRICING_SOURCE_LABELS = {
  'aws-pricing-api': 'AWS Pricing API',
  'spot-market': 'Spot market price',
  'spot-estimate': 'Spot estimated at 25% of on-demand',
  hardcoded: 'Estimated (hardcoded)',
  'family-estimate': 'Estimated (family-based)',
  'ollama-cache': 'Estimated (cached)',
  ollama: 'Estimated (LLM)',
};

export const pricingSourceText = (source) => PRICING_SOURCE_LABELS[source] || 'Estimated';

// livePrice is true for prices read from AWS or the Spot market, false for
// estimates. A total carries the least certain source among its parts.
export const livePrice = (source) => source === 'aws-pricing-api' || source === 'spot-market';

// PricingSourceLabel says where a cost figure came from: a live price
// (check) or an estimate (warning), with the kind of estimate.
export function PricingSourceLabel({ source, className }) {
  if (!source) return null;
  const live = livePrice(source);
  const Icon = live ? Check : AlertTriangle;
  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 font-semibold',
        live ? 'text-green-700 dark:text-green-400' : 'text-yellow-700 dark:text-yellow-400',
        className,
      )}
    >
      <Icon className="h-3.5 w-3.5" aria-hidden="true" />
      {pricingSourceText(source)}
    </span>
  );
}
