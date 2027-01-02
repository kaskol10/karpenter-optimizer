import React from 'react';
import { MetaLine } from '../NodeBits';
import { formatMoney } from '../../lib/servingCost';
import { formatTokens } from '../../lib/tokens';

const plural = (n, one) => `${n.toLocaleString('en-US')} ${one}${n === 1 ? '' : 's'}`;
const dayText = (day) => new Date(`${day}T00:00:00Z`).toLocaleDateString('en-US', { month: 'short', day: 'numeric', timeZone: 'UTC' });

// Weights on a disk are named by their path.
const nameOf = (m) => (m.model.startsWith('/') ? m.model.split('/').filter(Boolean).pop() || m.model : m.model);

function didText(m) {
  const requests = Math.round(m.requests);
  if (requests < 1) return m.counted ? 'no requests' : 'requests not counted';
  const tokens = m.inputTokens + m.outputTokens >= 1 ? `, ${formatTokens(m.inputTokens)} tokens in, ${formatTokens(m.outputTokens)} out` : ', no tokens';
  return `${plural(requests, 'request')}${tokens}`;
}

// StoppedModels is what the models that no server serves now did in the last
// 7 days: with the GPU nodes off there is nothing else to see.
export function StoppedModels({ models, loading }) {
  if (models.length === 0) {
    return loading ? <p className="text-sm text-muted-foreground">Reading what the models did in the last 7 days…</p> : null;
  }
  const most = Math.max(...models.map((m) => m.cost || 0));
  return (
    <section aria-labelledby="stopped-models" className="border-t pt-4">
      <h3 id="stopped-models" className="font-semibold">Not running now: the last 7 days</h3>
      <p className="text-xs text-muted-foreground">
        Requests, tokens and hours are measured.{most > 0 && ' The cost is estimated: what was recorded for its workload, today included.'}
      </p>
      <ul className="mt-2 divide-y" aria-label="Models that do not run now">
        {models.map((m) => (
          <li key={`${m.namespace}/${m.model}`} className="py-3">
            <div className="flex items-start justify-between gap-4">
              <div className="min-w-0">
                <p className="break-words font-medium" title={m.model}>{nameOf(m)}</p>
                <MetaLine items={[m.workloads.length > 0 ? `${m.namespace}/${m.workloads.join(', ')}` : m.namespace, `ran ${plural(Math.round(m.replicaHours), 'hour')} on ${plural(m.days, 'day')}`]} />
                <p className="text-sm">{didText(m)}</p>
              </div>
              <div className="shrink-0 text-right">
                <p className="font-medium tabular-nums">{m.cost > 0 ? formatMoney(m.cost, m.currency) : 'cost not known'}</p>
                {m.cost > 0 && <p className="text-xs text-muted-foreground">since {dayText(m.costSince)}</p>}
              </div>
            </div>
            {m.cost > 0 && (
              <div className="mt-1.5 h-2 rounded-sm bg-muted" aria-hidden="true">
                <div className="h-2 min-w-[2px] rounded-sm bg-primary" style={{ width: `${(m.cost / most) * 100}%` }} />
              </div>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}
