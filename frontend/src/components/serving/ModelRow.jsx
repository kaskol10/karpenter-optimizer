import React from 'react';
import { ChevronRight, Waypoints } from 'lucide-react';
import { cn } from '../../lib/utils';
import { formatSeconds } from '../../lib/servingLatency';
import { comparison, costInputsText, formatMoney } from '../../lib/servingCost';
import { whenOf } from '../../lib/gatewayOperator';
import { headroomText } from '../../lib/servingHeadroom';
import { MetricTip, STATUS_TONE_CLASSES } from './shared';

// Replica dots use the badge tone colours, solid, so a row reads at a glance:
// three green dots and one orange one.
const DOT_CLASSES = {
  green: 'bg-green-500',
  amber: 'bg-amber-500',
  orange: 'bg-orange-500',
  red: 'bg-red-500',
};

const fmtRate = (v, unit) => (v == null ? '–' : `${v >= 100 ? v.toFixed(0) : v.toFixed(1)} ${unit}`);

// Stat is one figure in the row header. `tip` adds a help popover (used for
// estimates, which must show their inputs); `title` is a plain hover hint.
function Stat({ label, value, title, tip, sub, subClassName }) {
  return (
    <span className="flex flex-col leading-tight" title={title}>
      <span className="text-[11px] uppercase tracking-wide text-muted-foreground">
        {tip ? <MetricTip label={label} tip={tip} /> : label}
      </span>
      <span className="tabular-nums font-medium">{value}</span>
      {sub && <span className={cn('text-[11px] tabular-nums', subClassName || 'text-muted-foreground')}>{sub}</span>}
    </span>
  );
}

// costStat renders a model's cost per 1M tokens, over the last 7 days when
// Prometheus has them, and the hosted comparison.
function costStat(cost) {
  // Clusters with no prices at all (on-prem, no instance types) get no column.
  if (!cost || (cost.unknown === 'unpriced' && !cost.hosted)) return null;
  const vs = cost.loading ? null : comparison(cost);
  let value = '–';
  if (cost.loading) value = '…';
  else if (cost.perRequest != null) value = `≈${formatMoney(cost.perRequest, cost.currency)}`;
  else if (cost.perMTok != null) value = `≈${formatMoney(cost.perMTok, cost.currency)}`;
  else if (cost.unknown === 'no-traffic') value = !cost.week ? 'idle' : cost.week.requests >= 1 ? 'no tokens' : 'no requests';
  let sub = null;
  let subClassName = null;
  if (vs) {
    sub = `${vs.ratio < 0.1 ? vs.ratio.toFixed(2) : vs.ratio.toFixed(1)}× hosted ${formatMoney(cost.hosted.blendedPerMTok)}`;
    subClassName = vs.cheaper ? 'text-green-700 dark:text-green-400' : 'text-amber-700 dark:text-amber-400';
  } else if (cost.hosted) {
    sub = `hosted ${formatMoney(cost.hosted.inputPerMTok)}/${formatMoney(cost.hosted.outputPerMTok)}`;
  } else if (cost.week?.cost > 0) {
    sub = `${formatMoney(cost.week.cost, cost.currency)} ${cost.perRequest != null ? `for ${Math.round(cost.week.requests).toLocaleString('en-US')}` : 'in 7 days'}`;
  } else if (cost.costPerHour != null) {
    sub = `${formatMoney(cost.costPerHour, cost.currency)}/h`;
  }
  const label = `Per ${cost.perRequest != null && !cost.loading ? 'request' : '1M tok'}, ${cost.week || cost.loading ? '7d' : 'now'}`;
  return { label, value, sub, subClassName, tip: costInputsText(cost) };
}

// ModelRow is one model in the Serving tab: a header that answers "is this
// model healthy, and how loaded is it?" across all its replicas, expanding
// into the replica cards. Each replica dot is a button that opens the row
// and jumps to that replica's card.
const plural = (n, one) => `${n} ${one}${n === 1 ? '' : 's'}`;

// GatewayLine says how this model is reached through LiteLLM: who calls it,
// how much and how often it fails there, with a link to the Gateway page.
function GatewayLine({ gateway, onOpenGateway }) {
  const parts = [];
  if (gateway.teams > 0) parts.push(plural(gateway.teams, 'team'));
  if (gateway.apps > 0) parts.push(plural(gateway.apps, 'app'));
  const lately = gateway.minutes != null;
  if (lately) {
    parts.push(`${plural(gateway.requests, 'request')} in the ${whenOf(gateway)}`);
  } else if (gateway.requestsPerSec != null) {
    parts.push(`${gateway.requestsPerSec.toFixed(1)} req/s`);
  }
  if (gateway.errorRatePct != null) parts.push(`${gateway.errorRatePct.toFixed(1)}% failed${lately ? '' : ' since the gateway started'}`);
  return (
    <div className="flex flex-wrap items-center gap-x-2 border-t px-3 py-1.5 text-xs text-muted-foreground">
      <Waypoints className="h-3.5 w-3.5" aria-hidden="true" />
      <span>
        Via LiteLLM as <span className="font-mono">{gateway.models.join(', ')}</span>
        {parts.length > 0 && ` · ${parts.join(' · ')}`}
      </span>
      {onOpenGateway && (
        <button type="button" className="text-primary hover:underline" onClick={onOpenGateway}>
          Open gateway
        </button>
      )}
    </div>
  );
}

export function ModelRow({ group, cost, headroom, gateway, onOpenGateway, expanded, onToggle, onSelectReplica, children }) {
  const costInfo = costStat(cost);
  const headroomInfo = headroom ? headroomText(headroom) : null;
  const worst = [...group.statuses.values()].reduce((a, b) => (b.severity < a.severity ? b : a));
  const panelId = `model-row-${group.model.replace(/[^a-zA-Z0-9_-]/g, '-')}`;
  return (
    <section className={cn('rounded-lg border', worst.tone !== 'green' && 'border-l-4', worst.tone === 'red' && 'border-l-red-500', worst.tone === 'orange' && 'border-l-orange-500', worst.tone === 'amber' && 'border-l-amber-500')}>
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2 px-3 py-2.5">
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={expanded}
          aria-controls={panelId}
          className="flex min-w-0 flex-1 basis-56 items-center gap-2 text-left"
        >
          <ChevronRight
            className={cn('h-4 w-4 shrink-0 text-muted-foreground transition-transform', expanded && 'rotate-90')}
            aria-hidden="true"
          />
          <span className="truncate font-mono text-sm font-semibold" title={group.model}>
            {group.model}
          </span>
          {worst.tone !== 'green' && (
            <span className={cn('shrink-0 rounded border px-1.5 text-[11px] font-semibold', STATUS_TONE_CLASSES[worst.tone])}>
              {worst.label}
            </span>
          )}
        </button>
        <span className="flex items-center gap-1" aria-label="Replicas">
          {group.replicas.map((pod) => {
            const status = group.statuses.get(pod);
            return (
              <button
                key={`${pod.namespace}/${pod.name}`}
                type="button"
                onClick={() => onSelectReplica(pod)}
                aria-label={`${pod.namespace}/${pod.name}: ${status.label}`}
                title={`${pod.namespace}/${pod.name}: ${status.label}`}
                className={cn(
                  'h-3 w-3 rounded-full ring-offset-background hover:ring-2 hover:ring-ring hover:ring-offset-1 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
                  DOT_CLASSES[status.tone],
                  !pod.online && 'opacity-60',
                )}
              />
            );
          })}
        </span>
        <div className="flex flex-wrap items-center gap-x-5 gap-y-1 text-xs">
          <Stat label="Online" value={`${group.online}/${group.replicas.length}`} />
          <Stat label="Throughput" value={fmtRate(group.tokensPerSec, 'tok/s')} title="Generated tokens per second, all replicas" />
          <Stat label="Requests" value={fmtRate(group.requestsPerSec, 'req/s')} title="Completed requests per second, all replicas" />
          <Stat label="TTFT p95" value={group.ttftP95 == null ? '–' : formatSeconds(group.ttftP95)} title="Worst replica's p95 time to first token" />
          <Stat label="E2E p95" value={group.e2eP95 == null ? '–' : formatSeconds(group.e2eP95)} title="Worst replica's p95 end-to-end latency" />
          <Stat label="KV max" value={group.kvMax == null ? '–' : `${group.kvMax.toFixed(0)}%`} title="Fullest replica's KV cache" />
          <Stat label="Queue" value={`${group.running} / ${group.waiting}`} title="Running / waiting requests, all replicas" />
          {costInfo && (
            <Stat label={costInfo.label} value={costInfo.value} sub={costInfo.sub} subClassName={costInfo.subClassName} tip={costInfo.tip} />
          )}
          {headroomInfo && <Stat label="Headroom" value={headroomInfo.label} tip={headroomInfo.title} />}
        </div>
      </div>
      {gateway && <GatewayLine gateway={gateway} onOpenGateway={onOpenGateway} />}
      {expanded && (
        <div id={panelId} className="border-t bg-muted/20 p-3">
          {children}
        </div>
      )}
    </section>
  );
}
