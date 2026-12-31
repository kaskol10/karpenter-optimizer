import React from 'react';
import { percent, slices } from '../lib/costs';
import { cn } from '../lib/utils';

const HATCH = { backgroundImage: 'repeating-linear-gradient(45deg, hsl(var(--muted-foreground) / 0.45) 0 2px, transparent 2px 6px)' };
// What a month pays for, drawn the same wherever it shows.
export const FILL = {
  used: 'bg-primary',
  idle: 'bg-primary/30',
  held: 'bg-violet-300 dark:bg-violet-800', // recorded: how much was used is not
  gpuIdle: 'border border-primary/60 bg-primary/10',
  unmeasured: 'bg-muted',
  free: 'border border-dashed border-muted-foreground bg-card',
  orphan: 'border-2 border-dashed border-amber-600 bg-card dark:border-amber-400',
  balancer: 'bg-teal-500 dark:bg-teal-600',
  internet: 'bg-fuchsia-500 dark:bg-fuchsia-600',
  unsplit: 'border bg-muted',
  volumes: 'bg-amber-500 dark:bg-amber-600',
};
export const hatch = (id) => (id === 'unmeasured' ? HATCH : undefined);

// grow is the flex of a part. Parts whose flex adds up to less than 1 would not
// fill the bar, so it is a percentage and not the amount.
export const grow = (value, total) => `${(value / total) * 100} 0 0`;

// CostBill is the whole month as one bar, and the same amounts as a list.
export function CostBill({ data, money, label = 'What the month pays for' }) {
  return <Bill list={slices(data)} total={data.costPerMonth} money={money} label={label} />;
}

// Bill is amounts as one bar and as a list; list has {id, label, value}.
export function Bill({ list, total, money, label }) {
  return (
    <div className="space-y-4">
      <div className="flex h-10 gap-0.5" aria-hidden="true">
        {list.map((s) => (
          <span key={s.id} title={`${s.label}: ${money(s.value)}`} className={cn('min-w-[3px] rounded-sm', FILL[s.id])} style={{ ...hatch(s.id), flex: grow(s.value, total) }} />
        ))}
      </div>
      <ul className="grid grid-cols-1 gap-x-8 gap-y-2 text-sm sm:grid-cols-2 lg:grid-cols-3" aria-label={label}>
        {list.map((s) => (
          <li key={s.id} className="flex items-center gap-2">
            <span className={cn('h-3.5 w-3.5 shrink-0 rounded-sm', FILL[s.id])} style={hatch(s.id)} aria-hidden="true" />
            <span className="min-w-0 flex-1">{s.label}</span>
            <span className="font-medium tabular-nums">{money(s.value)}</span>
            <span className="w-10 text-right tabular-nums text-muted-foreground">{percent(s.value, total)}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
