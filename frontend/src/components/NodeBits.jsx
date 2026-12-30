import React from 'react';
import { AlertTriangle, Check, Gpu, LogOut } from 'lucide-react';
import { Badge } from './ui/badge';
import { cn } from '../lib/utils';
import { busyText } from '../lib/nodes';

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
  const busy = node.gpuBusyPercent == null ? '' : ` · worked ${busyText(node.gpuBusyPercent)} of the time (24 h)`;
  const cards = `${node.gpuCapacity || 0}x ${node.gpuModel || 'GPU'}`;
  const memKnown = (node.gpuMemTotalMiB || 0) > 0;
  if (node.hamiDetected && memKnown) {
    const pct = Math.min(Math.round((node.gpuMemAllocatedMiB / node.gpuMemTotalMiB) * 100), 100);
    return `${cards} · ${pct}% GPU mem · ${node.gpuPods || 0} GPU pods${busy}`;
  }
  let text = `${cards} (${node.gpuAllocated || 0}/${node.gpuCapacity || 0})`;
  if (memKnown) {
    text += ` · ${(node.gpuMemAllocatedMiB / 1024).toFixed(0)}/${(node.gpuMemTotalMiB / 1024).toFixed(0)} GiB`;
  }
  return text + busy;
}

// GpuSummaryBadge is the one badge a GPU node header carries: card count and
// model, plus memory or allocation. Renders nothing for CPU-only nodes.
export function GpuSummaryBadge({ node }) {
  if (!(node.gpuCapacity > 0 || node.gpuAllocated > 0)) return null;
  return (
    <Badge variant="outline" className="items-start gap-1 rounded-md border-purple-500 text-purple-700 dark:text-purple-300" title={node.gpuModel || 'GPU'}>
      <Gpu className="mt-px h-3.5 w-3.5 shrink-0" aria-hidden="true" />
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

// leavingText says how long a node has been on its way out ("Being removed
// for 30d").
export function leavingText(since, now = Date.now()) {
  const secs = (now - new Date(since).getTime()) / 1000;
  if (Number.isNaN(secs) || secs < 60) return 'Being removed';
  if (secs < 5400) return `Being removed for ${Math.round(secs / 60)}m`;
  if (secs < 172800) return `Being removed for ${Math.round(secs / 3600)}h`;
  return `Being removed for ${Math.round(secs / 86400)}d`;
}

// nodeStateText is what a tile adds to its label for a node that is down or
// on its way out; empty for the others.
export function nodeStateText(node) {
  return [node.notReady && notReadyText(node.notReady), node.leavingSince && leavingText(node.leavingSince)].filter(Boolean).join(', ');
}

// LeavingBadge marks a node that is being removed. Renders nothing for the
// others.
export function LeavingBadge({ node }) {
  if (!node.leavingSince) return null;
  return (
    <span
      className="inline-flex items-center gap-1 rounded-full border border-amber-500 bg-amber-500/10 px-2 py-0.5 text-xs font-semibold text-amber-800 dark:text-amber-300"
      title="It takes no new pods. Its pods run, and it costs money, until it is gone."
    >
      <LogOut className="h-3.5 w-3.5" aria-hidden="true" />
      {leavingText(node.leavingSince)}
    </span>
  );
}

const PRICING_SOURCE_LABELS = {
  'aws-pricing-api': 'AWS Pricing API',
  'scaleway-catalog': 'Scaleway list price',
  'spot-market': 'Spot market price',
  'spot-estimate': 'Spot estimated at 40% of on-demand',
  hardcoded: 'Estimated (hardcoded)',
  'family-estimate': 'Estimated (family-based)',
  'ollama-cache': 'Estimated (cached)',
  ollama: 'Estimated (LLM)',
};

export const pricingSourceText = (source) => PRICING_SOURCE_LABELS[source] || 'Estimated';

// livePrice is true for prices read from the provider or the Spot market, false for
// estimates. A total carries the least certain source among its parts.
export const livePrice = (source) => ['aws-pricing-api', 'scaleway-catalog', 'spot-market'].includes(source);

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
