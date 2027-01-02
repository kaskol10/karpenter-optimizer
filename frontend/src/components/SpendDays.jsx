import React, { useState } from 'react';
import { longDay, shortDay } from '../lib/costHistory';
import { highest } from '../lib/spend';
import { dayLegend, dayStack, largestOfDays } from '../lib/spendDays';
import { percent } from '../lib/costs';
import { cn } from '../lib/utils';
import { FILL } from './CostBill';

// Under this part of the highest day a bar is too low to be split.
const SPLIT = 0.05;

const swatch = (p) => ({ className: p.free ? FILL.free : '', style: p.free ? undefined : { backgroundColor: p.color } });

// Legend names the parts of the bars, with what they cost on the day that is
// pointed at, or on all of them.
function Legend({ stack, days, index, money, namespace, large }) {
  const day = days[index];
  const total = day ? day.cost : days.reduce((sum, d) => sum + d.cost, 0);
  return (
    <div className="w-full text-sm lg:w-80 lg:shrink-0">
      <p className="flex justify-between gap-3 border-b pb-1 font-medium">
        <span>{day ? longDay(day.day) : 'All the days'}</span>
        <span className="tabular-nums">{money(total)}</span>
      </p>
      <ul aria-label="Who the days went to" className="mt-1 space-y-1">
        {dayLegend(stack, index).map((p) => (
          <li key={p.key} className="flex items-baseline gap-2">
            <span aria-hidden="true" {...swatch(p)} className={cn('h-3 w-3 shrink-0 self-center rounded-sm', swatch(p).className)} />
            <span className="min-w-0 flex-1 truncate" title={p.namespace ? `${p.namespace}/${p.name}` : p.name}>
              {p.name}{p.namespace && p.namespace !== namespace && <span className="text-xs text-muted-foreground"> {p.namespace}</span>}
            </span>
            <span className="tabular-nums">{money(p.cost)}</span>
          </li>
        ))}
      </ul>
      {large && <p className="mt-2 text-xs text-muted-foreground">{large.namespace} is {percent(large.held, large.all)} of all the days, so they are split by workload.</p>}
    </div>
  );
}

// SpendDays is what each day cost, from zero, and who it went to. A day without
// a bar was not recorded. A click on a day shows only that one, and again all
// of them.
export function SpendDays({ days, series, group, namespace, money, chosen, onChoose }) {
  const [over, setOver] = useState('');
  const top = Math.max(...days.map((d) => d.cost));
  const large = group === 'namespace' ? largestOfDays({ days, series }) : null;
  const stack = dayStack({ days, series }, large ? 'workload' : group);
  const index = days.findIndex((d) => d.day === (over || chosen) && d.hours > 0);
  return (
    <div className="flex flex-col gap-x-10 gap-y-4 lg:flex-row lg:items-start">
      <div className="min-w-0 flex-1" style={{ maxWidth: Math.max(days.length * 48, 160) }}>
        <ul className={cn('flex items-end gap-0.5', stack.length > 0 ? 'h-44' : 'h-32')} aria-label="Cost per day" onMouseLeave={() => setOver('')}>
          {days.map((d, i) => {
            const missing = d.hours <= 0;
            const parts = missing || d.cost < top * SPLIT ? [] : stack.filter((p) => p.values[i] > 0);
            const label = `${longDay(d.day)}: ${missing ? 'not recorded' : `${money(d.cost)}${d.hours < 23 ? `, ${Math.round(d.hours)} hours recorded` : ''}${d.filled ? ', worked out from Prometheus' : ''}`}`;
            return (
              <li key={d.day} className="h-full min-w-0 flex-1" onMouseEnter={() => setOver(d.day)}>
                <button type="button" title={stack.length > 0 ? undefined : label} aria-label={label} aria-pressed={d.day === chosen} disabled={missing}
                  onClick={() => onChoose(d.day === chosen ? '' : d.day)} onFocus={() => setOver(d.day)} onBlur={() => setOver('')}
                  className={cn('flex h-full w-full items-end', !missing && 'hover:bg-muted', chosen && d.day !== chosen && 'opacity-40')}>
                  <span className={cn('flex w-full flex-col-reverse overflow-hidden rounded-t-sm',
                    missing && 'border-b border-dashed border-muted-foreground/50',
                    !missing && d.filled && 'border border-b-0 border-foreground/60',
                    !missing && parts.length === 0 && (stack.length > 0 ? 'bg-muted-foreground/50' : d.filled ? 'bg-primary/20' : d.hours < 23 ? 'bg-primary/50' : 'bg-primary'),
                    parts.length > 0 && !d.filled && d.hours < 23 && 'opacity-60')}
                    style={{ height: missing || !(top > 0) ? 1 : `${Math.max((d.cost / top) * 100, 1)}%` }}>
                    {parts.map((p) => (
                      <span key={p.key} {...swatch(p)} className={cn('w-full border-t border-card', swatch(p).className)} style={{ ...swatch(p).style, flex: `${(p.values[i] / d.cost) * 100} 0 0` }} />
                    ))}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
        <div className="mt-1 flex justify-between text-xs text-muted-foreground" aria-hidden="true">
          <span>{shortDay(days[0].day)}</span>
          {days.length > 1 && <span>{shortDay(days[days.length - 1].day)}</span>}
        </div>
        <p className="mt-1 text-xs text-muted-foreground">
          {highest(days, money)} {days.some((d) => d.filled) && 'Outlined: worked out from Prometheus, not recorded.'} {days.some((d) => !d.filled && d.hours > 0 && d.hours < 23) && 'Lighter: recorded for part of the day.'} Select a day to see what it went to.
        </p>
      </div>
      {stack.length > 0 && <Legend stack={stack} days={days} index={index} money={money} namespace={namespace} large={large} />}
    </div>
  );
}
