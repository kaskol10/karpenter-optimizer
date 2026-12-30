import React, { useMemo, useState } from 'react';
import { Bar, BarChart, Cell, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { SimpleSelect } from './ui/simple-select';
import CarbonRoad from './CarbonRoad';
import { FootprintWorkloads } from './FootprintWorkloads';
import { useFootprintEstimate } from '../hooks/useFootprint';
import { FOOTPRINT_PERIODS, averagePower, estimateParts, estimateProblem, formatCarbon, formatShare, formatWater, notEstimatedReason } from '../lib/footprint';

// Amber, not the provider card's teal: the two must not read as one chart.
const ELECTRICITY = '#d97706'; // amber-600
const MANUFACTURING = '#fcd34d'; // amber-300

const hours = (h) => `${h >= 10 ? h.toFixed(0) : h.toFixed(1)} h`;

function DayTooltip({ active, payload }) {
  if (!active || !payload || payload.length === 0) return null;
  const d = payload[0].payload;
  return (
    <div className="rounded-lg border bg-card px-3 py-2 text-xs shadow-lg">
      <div className="font-mono font-semibold text-foreground">{d.day}</div>
      <div className="font-mono text-muted-foreground">≈ {formatCarbon(d.kgCO2e)} CO₂e estimated</div>
      <div className="font-mono text-muted-foreground">
        {formatCarbon(d.kgElectricity)} electricity · {formatCarbon(d.kgManufacturing)} manufacturing
      </div>
      <div className="font-mono text-muted-foreground">{formatWater(d.m3Water)} of cooling water · {averagePower(d.kWh, 1)} on average</div>
      <div className="font-mono text-muted-foreground">{hours(d.nodeHours)} of nodes</div>
      {d.provisional && <div className="text-muted-foreground">Provisional: at the average electricity mix of the days before</div>}
    </div>
  );
}

const Swatch = ({ color }) => <span className="mr-2 inline-block h-2.5 w-2.5 rounded-sm align-middle" style={{ backgroundColor: color }} />;

// FootprintEstimateCard shows this project's own carbon estimate for the AWS
// nodes (/api/v1/footprint/estimate). It is a separate card from what a
// provider reports, says "estimated" wherever a total appears, and lists the
// node hours it leaves out. It renders nothing unless it is configured.
export default function FootprintEstimateCard() {
  const [period, setPeriod] = useState('month');
  const { status, data, error } = useFootprintEstimate(period);
  const parts = useMemo(() => estimateParts(data?.byInstanceType), [data]);

  if (!data) {
    return status === 'error' ? (
      <Card>
        <CardContent className="pt-6 text-sm text-amber-600">Estimated footprint unavailable: {error}</CardContent>
      </Card>
    ) : null;
  }

  const t = data.totals;
  const share = (kg) => (t.kgCO2e > 0 ? ` · ${formatShare(kg / t.kgCO2e)}` : '');
  const gaps = data.notEstimated || [];
  const provisional = data.byDay.filter((d) => d.provisional).length;
  // Faded while the day's own electricity mix is not known.
  const cells = data.byDay.map((d) => <Cell key={d.day} fillOpacity={d.provisional ? 0.4 : 1} />);
  const gapHours = gaps.reduce((sum, g) => sum + g.nodeHours, 0);

  return (
    <Card>
      <CardHeader className="flex flex-row items-start justify-between gap-4 space-y-0">
        <div>
          <CardTitle>Estimated footprint: AWS nodes</CardTitle>
          <p className="mt-1 text-xs text-muted-foreground">
            Estimated by Karpenter Optimizer, not reported by AWS. Carbon and cooling water of the cluster&apos;s nodes only: no storage, network or managed services.
          </p>
        </div>
        <SimpleSelect
          className="h-8 w-[140px] text-xs"
          ariaLabel="Estimated footprint period"
          title="Estimated footprint period"
          value={period}
          onValueChange={setPeriod}
          options={FOOTPRINT_PERIODS}
        />
      </CardHeader>
      <CardContent className="space-y-5">
        {(error || data.error) && (
          <div className="text-sm text-amber-800 dark:text-amber-300">
            <p>{error ? `Could not refresh: ${error}` : estimateProblem(data)}</p>
            {!error && (
              <details className="text-xs text-muted-foreground">
                <summary className="cursor-pointer">The error</summary>
                <p className="mt-1 break-words">{data.error}</p>
              </details>
            )}
          </div>
        )}

        {data.byDay.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            No day estimated in this period yet. A day is estimated once it is over, its grid data is published and Prometheus still holds it from the start.
          </p>
        ) : (
          <>
            <div className="grid grid-cols-2 gap-4 md:grid-cols-5">
              <div>
                <p className="text-sm text-muted-foreground">Carbon, estimated</p>
                <p className="text-2xl font-bold">≈ {formatCarbon(t.kgCO2e)}</p>
                <p className="text-xs text-muted-foreground">CO₂ equivalent</p>
              </div>
              <div>
                <p className="text-sm text-muted-foreground"><Swatch color={ELECTRICITY} />Electricity</p>
                <p className="font-mono text-sm">{formatCarbon(t.kgElectricity)}{share(t.kgElectricity)}</p>
                <p className="text-xs text-muted-foreground">
                  {t.kWh.toFixed(1)} kWh by the servers, {averagePower(t.kWh, data.byDay.length)} on average
                </p>
              </div>
              <div>
                <p className="text-sm text-muted-foreground"><Swatch color={MANUFACTURING} />Manufacturing</p>
                <p className="font-mono text-sm">{formatCarbon(t.kgManufacturing)}{share(t.kgManufacturing)}</p>
                <p className="text-xs text-muted-foreground">spread over {data.lifetimeYears} years</p>
              </div>
              <div>
                <p className="text-sm text-muted-foreground">Water, estimated</p>
                <p className="font-mono text-sm">≈ {formatWater(t.m3Water)}</p>
                <p className="text-xs text-muted-foreground">to cool the servers</p>
              </div>
              <div>
                <p className="text-sm text-muted-foreground">Days estimated</p>
                <p className="font-mono text-sm">{data.byDay[0].day} → {data.byDay[data.byDay.length - 1].day}</p>
                <p className="text-xs text-muted-foreground">{data.byDay.length} UTC days, {hours(t.nodeHours)} of nodes</p>
                {provisional > 0 && <p className="text-xs text-muted-foreground">{provisional} of them provisional</p>}
              </div>
            </div>

            <FootprintWorkloads />

            <CarbonRoad parts={parts} approx />

            <div className="h-[160px] w-full" role="img" aria-label={`Estimated carbon per day, ${data.from} to ${data.to}`}>
              <ResponsiveContainer width="100%" height="100%">
                <BarChart data={data.byDay} margin={{ top: 4, right: 8, bottom: 0, left: 0 }}>
                  <XAxis dataKey="day" tickFormatter={(d) => d.slice(5)} tick={{ fontSize: 10 }} minTickGap={24} />
                  <YAxis tickFormatter={formatCarbon} tick={{ fontSize: 10 }} width={56} />
                  <Tooltip content={<DayTooltip />} cursor={{ fill: 'rgba(217,119,6,0.08)' }} />
                  <Bar dataKey="kgManufacturing" stackId="a" fill={MANUFACTURING} isAnimationActive={false}>{cells}</Bar>
                  <Bar dataKey="kgElectricity" stackId="a" fill={ELECTRICITY} isAnimationActive={false} radius={[2, 2, 0, 0]}>{cells}</Bar>
                </BarChart>
              </ResponsiveContainer>
            </div>
            {provisional > 0 && (
              <p className="text-xs text-muted-foreground">
                Faded days are provisional: how their electricity was made is not published yet, so they use the average of the last week that is known. The nodes and their hours are the real ones.
              </p>
            )}

            <table className="w-full text-sm">
              <thead>
                <tr className="text-left text-xs text-muted-foreground">
                  <th className="pb-1 font-normal">Instance type</th>
                  <th className="pb-1 font-normal">Region</th>
                  <th className="pb-1 text-right font-normal">Node time</th>
                  <th className="pb-1 text-right font-normal">Carbon, estimated</th>
                </tr>
              </thead>
              <tbody>
                {data.byInstanceType.slice(0, 8).map((i) => (
                  <tr key={`${i.instanceType}/${i.region}`} className="border-t">
                    <td className="py-1 font-mono text-xs">{i.instanceType}</td>
                    <td className="py-1 font-mono text-xs text-muted-foreground">{i.region}</td>
                    <td className="py-1 text-right font-mono text-muted-foreground">{hours(i.nodeHours)}</td>
                    <td className="py-1 text-right font-mono">≈ {formatCarbon(i.kgCO2e)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
            {data.byInstanceType.length > 8 && (
              <p className="text-xs text-muted-foreground">And {data.byInstanceType.length - 8} more instance types, included in the total.</p>
            )}
          </>
        )}

        {gapHours > 0 && (
          <div className="text-xs text-amber-600">
            <p>{hours(gapHours)} of node time is not in this estimate:</p>
            <ul className="ml-4 list-disc">
              {gaps.slice(0, 5).map((g) => (
                <li key={`${g.instanceType}/${g.region}/${g.reason}`}>
                  {[g.instanceType || 'Unknown nodes', g.region].filter(Boolean).join(' in ')}, {hours(g.nodeHours)}: {notEstimatedReason(g.reason)}
                </li>
              ))}
              {gaps.length > 5 && <li>and {gaps.length - 5} more</li>}
            </ul>
          </div>
        )}

        <p className="text-xs text-muted-foreground">
          An order of magnitude, not an audited figure. Hardware and power model:{' '}
          <a className="underline" href="https://boavizta.org" target="_blank" rel="noreferrer">Boavizta</a>, at the CPU load Prometheus measured
          {data.assumedLoadHours > 0 && ` (50% assumed for ${hours(data.assumedLoadHours)})`}
          {data.measuredGpuHours > 0 && `, with GPU power measured for ${hours(data.measuredGpuHours)}`}. Grid carbon intensity per day: calculated from the electricity each source generated, data from{' '}
          <a className="underline" href="https://www.energy-charts.info" target="_blank" rel="noreferrer">energy-charts.info</a>, CC BY 4.0
          {data.regions.length > 0 && ` (${data.regions.map((r) => `${r.region} ${r.gramsPerKWh.toFixed(0)} g/kWh, PUE ${r.pue.toFixed(2)}, ${r.wue} L/kWh`).join('; ')})`}.
          Data centre overhead (PUE) and cooling water per kWh: as published by AWS for the region, or its average for Europe. The water used
          to generate the electricity and to make the hardware is not included.
        </p>
      </CardContent>
    </Card>
  );
}
