import React from 'react';
import { AlertTriangle } from 'lucide-react';
import { useCurrencyFormatter } from '../lib/currency';
import { perMonth, riskiestType, whatIfOptions } from '../lib/capacityWhatIf';
import { bandText } from '../lib/topologyLenses';
import { PricingSourceLabel } from './NodeBits';
import { cn } from '../lib/utils';

function Difference({ option, currency }) {
  if (option.id === 'current') return null;
  if (option.diffPerHour == null) return <p className="text-xs text-muted-foreground">Cannot be compared: a price is missing.</p>;
  const saves = option.diffPerHour < 0;
  return (
    <p className={cn('text-sm font-medium', saves ? 'text-green-700 dark:text-green-400' : 'text-foreground')}>
      {currency(Math.abs(perMonth(option.diffPerHour)))} {saves ? 'less' : 'more'} a month
      {option.diffPercent != null && ` (${saves ? '−' : '+'}${Math.abs(option.diffPercent)}%)`}
    </p>
  );
}

// CapacityWhatIf answers "what if this NodePool ran on Spot, or on-demand?"
// for the nodes it has now. Renders nothing when they cannot be priced.
export function CapacityWhatIf({ whatIf }) {
  const currency = useCurrencyFormatter();
  const options = whatIfOptions(whatIf);
  if (options.length === 0) return null;
  const risky = riskiestType(whatIf);
  const goesSpot = whatIf.onDemandNodes > 0;
  const price = (v) => (v == null ? 'no price' : currency(v));

  return (
    <section aria-label="Spot or on-demand" className="mb-4 rounded-lg border p-4">
      <h4 className="text-sm font-semibold">Spot or on-demand?</h4>
      <dl className="mt-3 grid gap-4 sm:grid-cols-[repeat(auto-fit,minmax(12rem,1fr))]">
        {options.map((o) => (
          <div key={o.id}>
            <dt className="text-xs text-muted-foreground">{o.label}</dt>
            <dd>
              <p className="text-xl font-semibold tabular-nums">{o.perHour == null ? 'n/a' : `${currency(o.perHour)}/h`}</p>
              <Difference option={o} currency={currency} />
              {o.perHour != null && <PricingSourceLabel source={o.source} className="text-xs" />}
            </dd>
          </div>
        ))}
      </dl>
      {goesSpot && risky?.interruption.band >= 2 && (
        <p className="mt-3 flex items-start gap-1.5 text-sm">
          <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-amber-600 dark:text-amber-400" aria-hidden="true" />
          On Spot, AWS took back {bandText(risky.interruption)} of {risky.instanceType} last month. Allow more instance types, or keep
          what cannot restart on-demand.
        </p>
      )}
      <details className="mt-3 text-sm">
        <summary className="cursor-pointer text-muted-foreground">Prices per instance type</summary>
        <div className="mt-2 overflow-x-auto">
          <table className="w-full text-left tabular-nums">
            <thead className="text-xs text-muted-foreground">
              <tr>
                <th className="py-1 pr-4 font-medium">Instance type</th>
                <th className="py-1 pr-4 font-medium">Nodes</th>
                <th className="py-1 pr-4 font-medium">Spot, per hour</th>
                <th className="py-1 pr-4 font-medium">On-demand, per hour</th>
                <th className="py-1 font-medium">Interrupted last month</th>
              </tr>
            </thead>
            <tbody>
              {whatIf.byType.map((t) => (
                <tr key={t.instanceType} className="border-t">
                  <td className="py-1 pr-4 font-mono">{t.instanceType}</td>
                  <td className="py-1 pr-4">{t.spotNodes + t.onDemandNodes}</td>
                  <td className="py-1 pr-4">{price(t.spotPerHour)}</td>
                  <td className="py-1 pr-4">{price(t.onDemandPerHour)}</td>
                  <td className="py-1">{bandText(t.interruption) || 'unknown'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <p className="mt-2 text-xs text-muted-foreground">
          The nodes this pool has now, at the other price (a month is 730 hours). After a change Karpenter may pick other types.
        </p>
      </details>
    </section>
  );
}
