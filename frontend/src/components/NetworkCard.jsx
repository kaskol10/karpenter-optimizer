import React, { useState } from 'react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { gbText, missedText, networkLimits, networkOf, outsideText } from '../lib/network';

const LIST = 8;

function Rows({ label, rows, value, max }) {
  const [all, setAll] = useState(false);
  return (
    <div className="min-w-0">
      <p className="text-sm font-medium">{label}</p>
      <ul className="mt-1 divide-y" aria-label={label}>
        {(all ? rows : rows.slice(0, LIST)).map((r) => (
          <li key={`${r.namespace}/${r.name}`} className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 py-2 text-sm">
            <span className="min-w-0 break-words">{r.name} <span className="text-muted-foreground">{r.namespace}</span></span>
            <span className="text-right tabular-nums">{value(r)}</span>
            <span className="col-span-2 h-1.5" aria-hidden="true">
              <span className="block h-full min-w-[2px] rounded-sm bg-primary" style={{ width: `${(r.gbPerDay / max) * 100}%` }} />
            </span>
          </li>
        ))}
      </ul>
      {!all && rows.length > LIST && (
        <button type="button" className="mt-1 text-sm font-medium text-primary hover:underline" onClick={() => setAll(true)}>Show all {rows.length}</button>
      )}
    </div>
  );
}

// NetworkCard is what pods send and what is known of its cost, of the cluster
// or a namespace.
export default function NetworkCard({ data, namespace, money }) {
  const n = networkOf(data, namespace);
  if (!n) return null;
  const outside = outsideText(n, money);
  const most = (rows) => Math.max(...rows.map((r) => r.gbPerDay), 0.0001);
  return (
    <Card>
      <CardHeader className="pb-3">
        <CardTitle className="text-lg">Network: {n.perMonth > 0 ? `${money(n.perMonth)} a month to the internet` : `${gbText(n.receivedGBPerDay)} received and ${gbText(n.gbPerDay)} sent in a day`}</CardTitle>
        <p className="text-sm text-muted-foreground">
          {n.perMonth > 0 ? `Pods received ${gbText(n.receivedGBPerDay)} and sent ${gbText(n.gbPerDay)} in the last 24 hours. That` : 'By its pods, in the last 24 hours. That'} is measured; where it came from and went is not{n.routes.length > 0 && ', except for the answers of routes'}.
        </p>
      </CardHeader>
      <CardContent className="space-y-4">
        {missedText(n) && <p className="text-sm text-amber-800 dark:text-amber-300">{missedText(n)}</p>}
        {outside && (
          <div className="rounded-md border px-3 py-2 text-sm">
            <p className="font-medium">{outside.title}</p>
            <p className="text-xs text-muted-foreground">{outside.detail}</p>
          </div>
        )}
        <div className={`grid gap-6 lg:grid-cols-2 ${n.routes.length > 0 ? 'xl:grid-cols-3' : ''}`}>
          {n.receivers.length > 0 && <Rows label="Received the most" rows={n.receivers} max={most(n.receivers)} value={(r) => `${gbText(r.gbPerDay)} a day`} />}
          <Rows label="Sent the most" rows={n.senders} max={most(n.senders)} value={(r) => `${gbText(r.gbPerDay)} a day`} />
          {n.routes.length > 0 && (
            <Rows label="Routes that answer the internet" rows={n.routes} max={most(n.routes)}
              value={(r) => (r.costPerMonth > 0 ? `${gbText(r.gbPerDay)} a day, ${r.costPerMonth < 0.005 ? `under ${money(0.01)}` : money(r.costPerMonth)} a month` : `${gbText(r.gbPerDay)} a day`)} />
          )}
        </div>
        {networkLimits(n, money).map((t) => <p key={t} className="text-xs text-muted-foreground">{t}</p>)}
      </CardContent>
    </Card>
  );
}
