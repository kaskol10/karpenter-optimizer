import React from 'react';
import { poolText, rightsizeText } from '../lib/rightsize';

// RightsizeNote is what right-sized requests would save, on the Costs and
// Workloads pages. link(path, label) is the page's own.
export function RightsizeNote({ fits, money, link, gpus = false }) {
  if (!fits || fits.room < 1) return null;
  const { title, detail } = rightsizeText(fits, money);
  return (
    <div className="rounded-md border border-emerald-600/40 bg-emerald-600/5 px-3 py-2 text-sm">
      <p className="font-medium">{title}</p>
      {fits.pools.map((p) => <p key={p.name} className="mt-0.5 text-xs">{poolText(p, money)}</p>)}
      <p className="mt-0.5 text-xs text-muted-foreground">
        {detail} Estimated from {fits.days === 1 ? 'one whole day' : `${fits.days} whole days`} of use plus a margin{fits.days < 7 ? '; busier days would need more' : ''}.{gpus && ' GPU nodes are not in it.'} {link('/optimize/requests', 'What each one could request')}
      </p>
    </div>
  );
}

// RoomNote is the same for some of the workloads. What nodes could go is only
// known for all of them, so it has the room and not a saving.
export function RoomNote({ fits, rows, money, link, find }) {
  const room = rows.reduce((sum, w) => sum + (w.roomPerMonth || 0), 0);
  if (!fits || room < 1) return null;
  return (
    <p className="text-sm">
      Right-sized, these would give back room worth about {money(room)} a month. The bill drops only when a node can go.{' '}
      {link(`/optimize/requests${find ? `?find=${encodeURIComponent(find)}` : ''}`, 'What each one could request')}
    </p>
  );
}

// Room is the same for one workload: its share of the cost gets smaller.
export const Room = ({ perMonth, money }) => (perMonth >= 0.5
  ? <p className="text-xs font-normal text-emerald-700 dark:text-emerald-400" title="The room it would give back with requests that fit. The bill drops only when a node can go.">{money(perMonth)} to free</p>
  : null);
