import React, { useMemo, useState } from 'react';
import { Bar, BarChart, Cell, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { SimpleSelect } from './ui/simple-select';
import { useFootprint } from '../hooks/useFootprint';
import { FOOTPRINT_PERIODS, categoryLabel, dailySeries, formatCarbon, formatShare, formatWater, gpuModelSegments, providerLabel } from '../lib/footprint';

const BAR = '#0f766e'; // teal-700: one hue, the day is on the axis
const BAR_GAP = '#99f6e4';

function DayTooltip({ active, payload }) {
  if (!active || !payload || payload.length === 0) return null;
  const d = payload[0].payload;
  return (
    <div className="rounded-lg border bg-card px-3 py-2 text-[11px] shadow-lg">
      <div className="font-mono font-semibold text-foreground">{d.day}</div>
      {d.reported ? (
        <div className="font-mono text-muted-foreground">
          {formatCarbon(d.kgCO2e)} CO₂e · {formatWater(d.m3Water)} water
        </div>
      ) : (
        <div className="text-muted-foreground">Nothing reported for this day</div>
      )}
    </div>
  );
}

// GpuModels splits the provider's figure for the GPU instance types between
// the models that held the GPUs: one stacked bar, then a row per model with
// the share of the GPU it held. The split is ours and the caption says so;
// idle capacity is its own row, never spread over the models.
function GpuModels({ gpuModels, provider }) {
  const segments = gpuModelSegments(gpuModels);
  if (segments.length === 0) {
    return (
      <div>
        <p className="mb-1 text-sm font-medium">GPU footprint per model</p>
        <p className="text-sm text-muted-foreground">
          GPU placement is recorded since {gpuModels.firstDay}. {provider} has not reported a GPU day since then yet.
        </p>
      </div>
    );
  }
  return (
    <div>
      <div className="mb-2 flex items-baseline justify-between gap-3">
        <p className="text-sm font-medium">GPU footprint per model</p>
        <p className="font-mono text-sm text-muted-foreground">{formatCarbon(gpuModels.total.kgCO2e)} CO₂e</p>
      </div>
      <div className="flex h-3 w-full overflow-hidden rounded" role="img" aria-label="GPU footprint split between models">
        {segments.map((s) => (
          <div key={s.key} title={`${s.label}: ${formatCarbon(s.kgCO2e)}`} style={{ width: `${s.share * 100}%`, backgroundColor: s.color }} />
        ))}
      </div>
      <table className="mt-3 w-full text-sm">
        <thead>
          <tr className="text-left text-xs text-muted-foreground">
            <th className="pb-1 font-normal">Model</th>
            <th className="pb-1 text-right font-normal" title="Share of the GPU memory the scheduler gave the model, over time">GPU held</th>
            <th className="pb-1 text-right font-normal">Carbon</th>
            <th className="pb-1 text-right font-normal">Water</th>
          </tr>
        </thead>
        <tbody>
          {segments.map((s) => (
            <tr key={s.key} className="border-t">
              <td className="py-1">
                <span className="mr-2 inline-block h-2.5 w-2.5 rounded-sm align-middle" style={{ backgroundColor: s.color }} />
                <span className={s.kind === 'model' ? 'font-mono text-xs' : 'text-muted-foreground'}>{s.label}</span>
              </td>
              <td className="py-1 text-right font-mono text-muted-foreground">{s.gpuShare == null ? '' : formatShare(s.gpuShare)}</td>
              <td className="py-1 text-right font-mono">
                {formatCarbon(s.kgCO2e)}
                <span className="text-muted-foreground"> · {formatShare(s.share)}</span>
              </td>
              <td className="py-1 text-right font-mono">{formatWater(s.m3Water)}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <p className="mt-2 text-xs text-muted-foreground">
        The total is what {provider} reported for {(gpuModels.skus || []).join(', ') || 'the GPU instance types'}. Karpenter Optimizer splits it by the GPU
        memory the scheduler (HAMi) gave each model over time; {provider} does not report per model. Placement is recorded since {gpuModels.firstDay}.
      </p>
    </div>
  );
}

// FootprintCard shows the carbon and water footprint the cloud provider
// reports for the account (/api/v1/footprint): the period's totals, one bar
// per UTC day and the split by product category, with the heaviest products.
// It renders nothing unless a provider is configured. Every figure is the
// provider's own; none is estimated here.
export default function FootprintCard() {
  const [period, setPeriod] = useState('month');
  const { status, data, error } = useFootprint(period);
  const series = useMemo(() => dailySeries(data?.byDay), [data]);

  if (status === 'unavailable' || (status === 'loading' && !data) || !data) {
    return status === 'error' ? (
      <Card>
        <CardContent className="pt-6 text-sm text-amber-600">Provider footprint unavailable: {error}</CardContent>
      </Card>
    ) : null;
  }

  const provider = providerLabel(data.provider);
  const total = data.totals?.kgCO2e || 0;
  const categories = data.byCategory || [];
  const topSkus = (data.bySku || []).slice(0, 5);
  const maxCategory = categories.reduce((m, c) => Math.max(m, c.kgCO2e), 0);

  return (
    <Card>
      <CardHeader className="flex flex-row items-start justify-between gap-4 space-y-0">
        <div>
          <CardTitle>Provider footprint</CardTitle>
          <p className="mt-1 text-xs text-muted-foreground">
            Carbon and water as reported by {provider} for this account. Not estimated by Karpenter Optimizer.
          </p>
        </div>
        <SimpleSelect
          className="h-8 w-[140px] text-xs"
          ariaLabel="Footprint period"
          title="Footprint period"
          value={period}
          onValueChange={setPeriod}
          options={FOOTPRINT_PERIODS}
        />
      </CardHeader>
      <CardContent className="space-y-5">
        {(error || data.error) && (
          <p className="text-xs text-amber-600">
            {error ? `Could not refresh: ${error}` : `Last read of ${provider} failed: ${data.error}`}
          </p>
        )}

        <div className="grid grid-cols-2 gap-4 md:grid-cols-4">
          <div>
            <p className="text-sm text-muted-foreground">Carbon</p>
            <p className="text-2xl font-bold">{formatCarbon(total)}</p>
            <p className="text-xs text-muted-foreground">CO₂ equivalent</p>
          </div>
          <div>
            <p className="text-sm text-muted-foreground">Water</p>
            <p className="text-2xl font-bold">{formatWater(data.totals?.m3Water || 0)}</p>
          </div>
          <div>
            <p className="text-sm text-muted-foreground">Period</p>
            <p className="font-mono text-sm">{data.from} → {data.to}</p>
            <p className="text-xs text-muted-foreground">UTC days</p>
          </div>
          <div>
            <p className="text-sm text-muted-foreground">Latest day reported</p>
            <p className="font-mono text-sm">{data.lastDay || 'none yet'}</p>
            <p className="text-xs text-muted-foreground">{provider} publishes a day late</p>
          </div>
        </div>

        {series.length === 0 ? (
          <p className="text-sm text-muted-foreground">{provider} has reported nothing for this period yet.</p>
        ) : (
          <>
            <div className="h-[160px] w-full" role="img" aria-label={`Carbon per day, ${data.from} to ${data.to}`}>
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={series} margin={{ top: 4, right: 8, bottom: 0, left: 0 }}>
                  <XAxis dataKey="day" tickFormatter={(d) => d.slice(5)} tick={{ fontSize: 10 }} minTickGap={24} />
                  <YAxis tickFormatter={formatCarbon} tick={{ fontSize: 10 }} width={56} />
                  <Tooltip content={<DayTooltip />} cursor={{ fill: 'rgba(15,118,110,0.08)' }} />
                  <Bar dataKey="kgCO2e" isAnimationActive={false} radius={[2, 2, 0, 0]}>
                    {series.map((d) => (
                      <Cell key={d.day} fill={d.reported ? BAR : BAR_GAP} />
                    ))}
                  </Bar>
                </BarChart>
              </ResponsiveContainer>
            </div>

            <div className="grid gap-6 md:grid-cols-2">
              <div>
                <p className="mb-2 text-sm font-medium">By product category</p>
                <ul className="space-y-2">
                  {categories.map((c) => (
                    <li key={c.name || 'other'}>
                      <div className="flex items-baseline justify-between gap-3 text-sm">
                        <span>{categoryLabel(c.name)}</span>
                        <span className="font-mono text-muted-foreground">
                          {formatCarbon(c.kgCO2e)}
                          {total > 0 && ` · ${((c.kgCO2e / total) * 100).toFixed(0)}%`}
                        </span>
                      </div>
                      <div className="mt-1 h-1 rounded bg-muted">
                        <div className="h-1 rounded" style={{ width: `${maxCategory > 0 ? (c.kgCO2e / maxCategory) * 100 : 0}%`, backgroundColor: BAR }} />
                      </div>
                    </li>
                  ))}
                </ul>
              </div>
              <div>
                <p className="mb-2 text-sm font-medium">Heaviest products</p>
                <table className="w-full text-sm">
                  <thead>
                    <tr className="text-left text-xs text-muted-foreground">
                      <th className="pb-1 font-normal">Product</th>
                      <th className="pb-1 text-right font-normal">Carbon</th>
                      <th className="pb-1 text-right font-normal">Water</th>
                    </tr>
                  </thead>
                  <tbody>
                    {topSkus.map((s) => (
                      <tr key={s.name} className="border-t">
                        <td className="max-w-[260px] truncate py-1 font-mono text-xs" title={s.name}>{s.name}</td>
                        <td className="py-1 text-right font-mono">{formatCarbon(s.kgCO2e)}</td>
                        <td className="py-1 text-right font-mono">{formatWater(s.m3Water)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
            {data.gpuModels && <GpuModels gpuModels={data.gpuModels} provider={provider} />}
          </>
        )}
      </CardContent>
    </Card>
  );
}
