import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { TrendingDown, TrendingUp } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { API_URL } from '../lib/api';
import { currencySymbol, formatCurrency } from '../lib/currency';
import { changeHeadline, comparedText, lateText, leftOutText, longDay, moveName, moveReason, periodOf, priceLine, pricesNote, recordedText, shortDay } from '../lib/costHistory';
import { usePolling } from '../hooks/usePolling';
import { cn } from '../lib/utils';

const UP = 'bg-amber-600 dark:bg-amber-400';
const DOWN = 'bg-teal-600 dark:bg-teal-400';

// DayBars is the cost of each day, from zero, with the compared days marked.
function DayBars({ history, money }) {
  const { days } = history;
  const top = Math.max(...days.map((d) => d.costPerMonth));
  return (
    <div style={{ maxWidth: Math.max(days.length * 42, 120) }}>
      <ul className="flex h-28 items-end gap-0.5" aria-label="Cost per day">
        {days.map((d) => {
          const label = `${longDay(d.day)}: ${money(d.costPerMonth)} a month${d.hours < 23 ? `, ${Math.round(d.hours)} hours recorded` : ''}`;
          const period = periodOf(history, d.day);
          return (
            <li key={d.day} title={label} aria-label={label} className="flex h-full flex-1 items-end">
              <span className={cn('w-full rounded-t-sm', period === 'after' ? 'bg-primary' : period === 'before' ? 'bg-primary/40' : 'bg-muted-foreground/25')} style={{ height: `${top > 0 ? Math.max((d.costPerMonth / top) * 100, 2) : 2}%` }} />
            </li>
          );
        })}
      </ul>
      <div className="mt-1 flex justify-between text-xs text-muted-foreground" aria-hidden="true">
        <span>{shortDay(days[0].day)}</span>
        {days.length > 1 && <span>{shortDay(days[days.length - 1].day)}</span>}
      </div>
    </div>
  );
}

function Move({ move, max, money, onOpenNamespace }) {
  const up = move.change > 0;
  const Icon = up ? TrendingUp : TrendingDown;
  const width = `${(Math.abs(move.change) / max) * 50}%`;
  return (
    <li className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-3 text-sm">
      <div className="min-w-0">
        <p className="break-words font-medium">{moveName(move)}</p>
        <p className="break-words text-xs text-muted-foreground">
          {move.namespace && <><button type="button" className="text-primary hover:underline" onClick={() => onOpenNamespace(move.namespace)}>{move.namespace}</button>{': '}</>}
          {moveReason(move)}
        </p>
      </div>
      <div className="text-right tabular-nums">
        <p className="flex items-center justify-end gap-1 font-medium"><Icon className="h-4 w-4" aria-hidden="true" />{up ? '+' : '-'}{money(Math.abs(move.change))}</p>
        <p className="text-xs text-muted-foreground">{money(move.before)} to {money(move.after)}</p>
      </div>
      <div className="relative col-span-2 h-2" aria-hidden="true">
        <span className="absolute inset-y-0 left-1/2 w-px bg-border" />
        <span className={cn('absolute inset-y-0 rounded-sm', up ? UP : DOWN)} style={up ? { left: '50%', width } : { right: '50%', width }} />
      </div>
    </li>
  );
}

// CostChanges says why the cost changed: each day, and what moved between the
// last days and the ones before.
export default function CostChanges({ onOpenNamespace }) {
  const [history, setHistory] = useState(null);
  const [error, setError] = useState(null);
  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/costs/history`);
      setHistory(res.data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, 300000);

  if (!history) return error ? <p role="alert" className="text-sm text-red-700 dark:text-red-300">The cost per day could not be read: {error}</p> : null;
  const money = (v) => formatCurrency(v, history.currency);
  const perHour = (v) => `${currencySymbol(history.currency)}${v.toFixed(v < 1 ? 4 : 2)}`;
  const compared = Boolean(history.before && history.after);
  const leftOut = leftOutText(history);
  const max = Math.max(...history.moves.map((m) => Math.abs(m.change)), 0.01);

  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-lg">What changed{compared && `: ${changeHeadline(history, money).replace(/^\w/, (c) => c.toLowerCase())}`}</CardTitle>
        <p className="text-sm text-muted-foreground">
          {compared ? `${comparedText(history)} ${recordedText(history)}`.trim() : 'The cost is recorded every half hour from when this version first ran. What changed shows after two whole days.'}
        </p>
      </CardHeader>
      <CardContent className="space-y-4">
        {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not refresh: {error}</p>}
        {history.days.length > 0 && <DayBars history={history} money={money} />}
        {compared && (
          <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
            <li className="flex items-center gap-1.5"><span className="h-3 w-3 rounded-sm bg-primary" aria-hidden="true" />{history.after.days > 1 ? 'last days' : 'last day'}, {money(history.after.costPerMonth)} a month</li>
            <li className="flex items-center gap-1.5"><span className="h-3 w-3 rounded-sm bg-primary/40" aria-hidden="true" />{history.before.days > 1 ? 'days before' : 'day before'}, {money(history.before.costPerMonth)} a month</li>
            {leftOut && <li className="flex items-center gap-1.5"><span className="h-3 w-3 shrink-0 rounded-sm bg-muted-foreground/25" aria-hidden="true" />{leftOut}</li>}
          </ul>
        )}
        {pricesNote(history, money) && (
          <div className="rounded-md border p-3 text-sm">
            <p className="font-medium">{pricesNote(history, money)}</p>
            <ul className="mt-1 text-muted-foreground" aria-label="Prices that changed">
              {history.prices.map((p) => <li key={`${p.what}/${p.type}`} className="break-words">{priceLine(p, money, perHour)}</li>)}
            </ul>
          </div>
        )}
        {compared && history.moves.length === 0 && <p className="text-sm text-muted-foreground">Nothing moved by {money(1)} a month or more.</p>}
        {history.moves.length > 0 && (
          <div>
            <ul className="divide-y" aria-label="What moved the most">
              {history.moves.map((m) => <Move key={`${m.kind}/${m.namespace}/${m.name}`} move={m} max={max} money={money} onOpenNamespace={onOpenNamespace} />)}
            </ul>
            {Math.abs(history.otherChange) >= 0.01 && (
              <p className="mt-2 text-sm text-muted-foreground">Everything else together: {history.otherChange > 0 ? '+' : '-'}{money(Math.abs(history.otherChange))} a month.</p>
            )}
          </div>
        )}
        {lateText(history) && <p className="text-xs text-muted-foreground">{lateText(history)}</p>}
        {!history.durable && <p className="text-xs text-amber-800 dark:text-amber-300">Kept in memory: a restart loses it. Set GATEWAY_HISTORY_DSN or COST_HISTORY_DSN to keep it in Postgres.</p>}
      </CardContent>
    </Card>
  );
}
