import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { API_URL } from '../lib/api';
import { formatCurrency } from '../lib/currency';
import { headline, hourLabel, level, quietText, week } from '../lib/gpuHours';
import { usePolling } from '../hooks/usePolling';
import { cn } from '../lib/utils';

// How much of the hour the GPUs worked: one hue, from held for nothing to busy.
const FILLS = ['border border-primary/60 bg-primary/10', 'bg-primary/40', 'bg-primary/60', 'bg-primary/80', 'bg-primary'];
const NONE = 'border border-dashed border-muted-foreground/30';
const LEGEND = [
  ['no GPU node', NONE], ['did nothing', FILLS[0]], ['under 10%', FILLS[1]], ['under 30%', FILLS[2]], ['under 60%', FILLS[3]], ['60% or more', FILLS[4]],
];

// GpuHours shows in which hours of the last days the GPUs worked. Shows nothing
// in a cluster without GPUs, or without their readings.
export default function GpuHours() {
  const [data, setData] = useState(null);
  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/costs/gpu-hours`);
      setData(res.data);
    } catch {
      // It is an extra: an older backend, or Prometheus is down. Keep what there is.
    }
  }, []);
  usePolling(load, data && !data.loading ? 5 * 60000 : 10000);
  if (!data?.hours?.length) return null;

  const rows = week(data.hours);
  const quiet = data.quiet || [];
  const cost = quiet.reduce((sum, q) => sum + q.costPerMonth, 0);
  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-lg">{headline(data)}</CardTitle>
        <p className="text-sm text-muted-foreground">
          Each hour of the last {data.days} days, in your time. A GPU works while it runs anything, however little.
        </p>
      </CardHeader>
      <CardContent className="space-y-3">
        {quiet.length > 0 && (
          <p className="text-sm">
            <span className="font-medium">
              None ever worked {quiet.map((q) => quietText(q)).join(' and ')}{cost > 0 && `, for up to ${formatCurrency(cost, data.currency)} a month`}.
            </span>{' '}
            <span className="text-muted-foreground">
              A week of holidays looks the same, and some of those hours can be on purpose: models take time to load, and a scarce GPU type may not be there later.
            </span>
          </p>
        )}
        <table className="w-full table-fixed border-separate" style={{ borderSpacing: 2 }}>
          <caption className="sr-only">How much the GPUs worked, by day and hour</caption>
          <thead>
            <tr className="text-left text-xs text-muted-foreground">
              <th className="w-12 font-normal sm:w-16"><span className="sr-only">Day</span></th>
              {rows[0].cells.map((_, h) => (
                <th key={h} scope="col" className="overflow-visible whitespace-nowrap font-normal tabular-nums">{h % 6 === 0 ? h : <span className="sr-only">{h}</span>}</th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.key}>
                <th scope="row" className="whitespace-nowrap pr-1 text-left text-xs font-normal text-muted-foreground">{r.label}</th>
                {r.cells.map((hour, h) => {
                  const label = hourLabel(r.label, h, hour);
                  const at = level(hour);
                  return (
                    <td key={h} title={label} className={cn('h-6 rounded-sm p-0', at === null ? NONE : FILLS[at])}>
                      <span className="sr-only">{label}</span>
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
        <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground" aria-label="Colors">
          {LEGEND.map(([label, fill]) => (
            <li key={label} className="flex items-center gap-1.5"><span className={cn('h-3 w-3 rounded-sm', fill)} aria-hidden="true" />{label}</li>
          ))}
        </ul>
        <p className="text-xs text-muted-foreground">Measured by the DCGM exporter, on average over the GPUs. &quot;Did nothing&quot; is under 1% of the hour on every GPU. Costs are estimated from the price of the GPU nodes now.</p>
      </CardContent>
    </Card>
  );
}
