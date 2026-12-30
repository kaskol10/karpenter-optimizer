import React, { useState, useCallback, useMemo } from 'react';
import axios from 'axios';
import { Bar, BarChart, XAxis, YAxis, Tooltip, ResponsiveContainer } from 'recharts';
import { cn } from '../../lib/utils';
import { API_URL } from '../../lib/api';
import { SimpleSelect } from '../ui/simple-select';
import { usePolling } from '../../hooks/usePolling';
import { shareText, usageByDay } from '../../lib/gatewayHistory';
import { formatTokens } from './shared';

const TODAY = 'rounded bg-purple-500/15 px-1 text-[11px] text-purple-700 dark:text-purple-300';

const formatIn = (metric) => (v) => (metric === 'spend' ? `$${(v || 0).toFixed(2)}` : formatTokens(v || 0));

// DayTooltip names every series of the day, largest first, and the total.
export function DayTooltip({ active, payload, series, fmt }) {
  const row = active && payload?.[0]?.payload;
  if (!row) return null;
  const items = series.filter((s) => row.values[s.key] > 0).sort((a, b) => row.values[b.key] - row.values[a.key]);
  return (
    <div className="rounded-lg border bg-card px-3 py-2 text-xs shadow-lg">
      <p className="mb-1 font-semibold">
        <span className="font-mono">{row.day}</span> {row.today && <span className={TODAY}>today, so far</span>}
      </p>
      {items.map((s) => (
        <p key={s.key} className="flex items-center gap-1.5">
          <span className="h-2.5 w-2.5 shrink-0 rounded-sm" style={{ backgroundColor: s.color }} />
          <span className="max-w-[200px] truncate">{s.name}</span>
          <span className="ml-auto pl-3 font-mono">{fmt(row.values[s.key])}</span>
          <span className="w-9 text-right font-mono text-muted-foreground">{shareText(row.values[s.key], row.total)}</span>
        </p>
      ))}
      <p className="mt-1 flex justify-between border-t pt-1 text-muted-foreground">
        <span>All of the day</span>
        <span className="font-mono font-medium text-foreground">{fmt(row.total)}</span>
      </p>
    </div>
  );
}

// GatewayCostHistory is the gateway's spend and tokens per UTC day, stacked by
// the active Split-by dimension: the largest five and the others, with a table
// under it. The backend samples the gateway's counters every minute and adds
// the differences to per-day totals in its store, so days that are over are
// read from the store and today grows. A name in the legend can be followed:
// it moves to the bottom of the bars, where its days can be compared.
export function GatewayCostHistory({ split = 'app', splitLabel = 'App' }) {
  const [windowDays, setWindowDays] = useState('14');
  const [metric, setMetric] = useState('spend'); // 'spend' | 'tokens'
  const [data, setData] = useState(null);
  const [error, setError] = useState(null);
  const [hovered, setHovered] = useState(null); // key of a series
  const [picked, setPicked] = useState(null); // {split, name}
  const [showOthers, setShowOthers] = useState(false);

  const fetchHistory = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/serving/gateway/history`, {
        params: { split, window: `${windowDays}d` },
      });
      setData(res.data);
      setError(null);
    } catch (err) {
      // Not fatal: the card above works without the history.
      setData(null);
      setError(err.response?.data?.error || err.message || 'Failed to load cost history');
    }
  }, [split, windowDays]);

  usePolling(fetchHistory, 60000);

  const follow = picked?.split === split ? picked.name : null;
  const usage = useMemo(() => usageByDay(data?.days, { metric, follow }), [data, metric, follow]);
  const { rows, series, folded, total } = usage;
  const fmt = formatIn(metric);
  const noun = splitLabel === 'API key' ? splitLabel : splitLabel.toLowerCase();
  const manyNames = usage.names.length > 1;
  const followed = follow && series.find((s) => s.name === follow);
  const bright = hovered || followed?.key;
  const toggleFollow = (name) => setPicked(follow === name ? null : { split, name });

  return (
    <div className="mt-3 rounded-md border border-purple-500/20 bg-card p-2">
      <div className="mb-1 flex flex-wrap items-center gap-2">
        <span className="text-xs font-semibold text-purple-700 dark:text-purple-300">
          Usage by day <span className="font-normal text-muted-foreground">(UTC, 00:00–23:59)</span>
        </span>
        <div className="ml-auto flex items-center gap-1">
          {['spend', 'tokens'].map((m) => (
            <button
              key={m}
              type="button"
              aria-pressed={metric === m}
              onClick={() => setMetric(m)}
              className={cn(
                'rounded px-2 py-0.5 text-xs font-medium capitalize transition-colors',
                metric === m ? 'bg-purple-600 text-white' : 'bg-muted/40 text-muted-foreground hover:bg-accent'
              )}
            >
              {m}
            </button>
          ))}
          <SimpleSelect
            className="h-6 w-[68px] border-purple-500/30 bg-muted/40 px-1.5 py-0 text-xs text-muted-foreground"
            ariaLabel="History window"
            title="History window"
            value={windowDays}
            onValueChange={setWindowDays}
            options={['7', '14', '30'].map((w) => ({ value: w, label: `${w}d` }))}
          />
        </div>
      </div>

      {error && <p className="text-xs text-amber-600">history unavailable: {error}</p>}

      {rows.length > 0 ? (
        <>
          <p className="mb-2 text-xs">
            <span className="font-semibold">
              {fmt(total)}{metric === 'tokens' && ' tokens'} on {rows.length} day{rows.length === 1 ? '' : 's'}
            </span>
            {metric === 'spend' && <span className="text-muted-foreground">, at the prices LiteLLM has for its models</span>}
          </p>
          <div className="h-[180px] w-full">
            <ResponsiveContainer width="100%" height="100%">
              <BarChart data={rows} margin={{ top: 4, right: 8, bottom: 0, left: 0 }}>
                <XAxis dataKey="day" tick={{ fontSize: 10 }} tickFormatter={(d) => d.slice(5)} stroke="#94a3b8" />
                <YAxis tick={{ fontSize: 10 }} tickFormatter={(v) => (metric === 'spend' ? `$${v < 1 && v > 0 ? v.toFixed(2) : Math.round(v)}` : formatTokens(v))} width={56} stroke="#94a3b8" />
                <Tooltip content={<DayTooltip series={series} fmt={fmt} />} cursor={{ fill: 'rgba(148,163,184,0.12)' }} />
                {series.map((s) => (
                  <Bar
                    key={s.key}
                    dataKey={(r) => r.values[s.key] || 0}
                    name={s.name}
                    stackId="day"
                    fill={s.color}
                    fillOpacity={bright && bright !== s.key ? 0.25 : 1}
                    isAnimationActive={false}
                  />
                ))}
              </BarChart>
            </ResponsiveContainer>
          </div>

          {manyNames && (
            <ul className="mt-2 flex flex-wrap gap-1" aria-label={`Usage per ${noun}`}>
              {series.map((s) => (
                <li key={s.key}>
                  <button
                    type="button"
                    onMouseEnter={() => setHovered(s.key)}
                    onMouseLeave={() => setHovered(null)}
                    onClick={() => (s.others ? setShowOthers((v) => !v) : toggleFollow(s.name))}
                    {...(s.others ? { 'aria-expanded': showOthers } : { 'aria-pressed': follow === s.name })}
                    className={cn(
                      'flex items-center gap-1.5 rounded-full border px-2 py-0.5 text-left text-[11px] font-medium hover:bg-accent',
                      follow === s.name && 'ring-2 ring-purple-400'
                    )}
                  >
                    <span className="h-2 w-2 shrink-0 rounded-sm" style={{ backgroundColor: s.color }} />
                    <span className="break-all">{s.name}</span>
                    <span className="whitespace-nowrap font-mono text-muted-foreground">{fmt(s.sum)} · {shareText(s.sum, total)}</span>
                  </button>
                </li>
              ))}
            </ul>
          )}
          {showOthers && folded.length > 0 && (
            <ul className="mt-1.5 flex flex-wrap gap-x-3 gap-y-1 text-[11px]" aria-label="The others, largest first">
              {folded.map((name) => (
                <li key={name}>
                  <button type="button" className="break-all text-left text-primary hover:underline" onClick={() => toggleFollow(name)}>{name}</button>
                </li>
              ))}
            </ul>
          )}
          {manyNames && (
            <p className="mt-1.5 text-[11px] text-muted-foreground">
              {followed
                ? `${followed.name}: ${fmt(followed.sum)}, used on ${followed.days} of ${rows.length} days, ${fmt(followed.sum / Math.max(1, followed.days))} on each of them on average. Select it again to stop following it.`
                : `Select one to follow that ${noun} from day to day.`}
            </p>
          )}

          <div className="mt-1.5 max-h-[160px] overflow-auto">
            <table className="w-full text-xs">
              <thead>
                <tr className="border-b border-purple-500/30 text-left text-muted-foreground">
                  <th className="py-1 pr-2">Day (UTC)</th>
                  <th className="py-1 pr-2 text-right">Spend</th>
                  <th className="py-1 pr-2 text-right">Tokens</th>
                  {manyNames && <th className="py-1 text-right">Largest {noun}</th>}
                </tr>
              </thead>
              <tbody className="font-mono">
                {rows.slice().reverse().map((r) => (
                  <tr key={r.day} className="border-b border-purple-500/20 last:border-0">
                    <td className="py-1 pr-2">
                      {r.day} {r.today && <span className={TODAY}>today</span>}
                    </td>
                    <td className="py-1 pr-2 text-right">${r.spend.toFixed(2)}</td>
                    <td className="py-1 pr-2 text-right" title={String(r.tokens)}>{formatTokens(r.tokens)}</td>
                    {manyNames && (
                      <td className="break-words py-1 text-right font-sans">
                        {r.top ? <>{r.top} <span className="font-mono text-muted-foreground">{Math.round(r.topShare)}%</span></> : '—'}
                      </td>
                    )}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      ) : (
        <p className="py-6 text-center text-xs text-muted-foreground">
          {data && data.store === 'memory'
            ? 'no history yet — sampled every 60s; the in-memory store starts empty and resets on restart'
            : 'no history yet'}
        </p>
      )}
    </div>
  );
}
