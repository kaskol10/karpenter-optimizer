import React, { useCallback, useLayoutEffect, useRef, useState } from 'react';
import axios from 'axios';
import { AlertTriangle, ArrowRight, CheckCircle2, Info, OctagonAlert, PiggyBank } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { MetaLine } from './NodeBits';
import { API_URL } from '../lib/api';
import { SHOWN, agoText, checksText, headline } from '../lib/attention';
import { oldNote, refreshEvery } from '../lib/loading';
import { usePolling } from '../hooks/usePolling';
import { cn } from '../lib/utils';

// Red: down. Amber: stuck or at risk. Green: money. Grey: nothing
// is wrong. Each with its own icon
// and word, so the colour is never the only sign.
const SEVERITIES = {
  critical: { Icon: OctagonAlert, label: 'Down', color: 'text-red-600 dark:text-red-400' },
  warning: { Icon: AlertTriangle, label: 'At risk', color: 'text-amber-600 dark:text-amber-400' },
  saving: { Icon: PiggyBank, label: 'Saving', color: 'text-emerald-600 dark:text-emerald-400' },
  info: { Icon: Info, label: 'To know', color: 'text-muted-foreground' },
};

// Evidence is three lines on a phone, until it is opened: in full, a few items
// push the rest of the Overview many screens down. What is down is never cut.
function Evidence({ lines, whole }) {
  const ref = useRef(null);
  const [open, setOpen] = useState(false);
  const [cut, setCut] = useState(false);
  const text = lines.join('\n');
  useLayoutEffect(() => {
    if (open || whole) return undefined;
    const measure = () => setCut(ref.current.scrollHeight > ref.current.clientHeight + 1);
    measure();
    window.addEventListener('resize', measure);
    return () => window.removeEventListener('resize', measure);
  }, [text, open, whole]);
  return (
    <>
      <div ref={ref} className={cn('text-sm text-muted-foreground', !open && !whole && 'max-sm:line-clamp-3')}>
        {lines.map((line) => <p key={line} className="break-words">{line}</p>)}
      </div>
      {(cut || open) && !whole && (
        <button type="button" aria-expanded={open} onClick={() => setOpen((v) => !v)} className="py-1 text-sm font-medium underline underline-offset-2 sm:hidden">
          {open ? 'Less' : 'More'}
        </button>
      )}
    </>
  );
}

function Item({ item, onOpenPath }) {
  const { Icon, label, color } = SEVERITIES[item.severity] || SEVERITIES.warning;
  return (
    <li className="flex flex-col gap-2 py-3 sm:flex-row sm:items-start sm:gap-4">
      <div className="flex min-w-0 flex-1 gap-3">
        <Icon className={cn('mt-0.5 h-5 w-5 shrink-0', color)} aria-label={label} role="img" />
        <div className="min-w-0">
          <p className="break-words font-medium">{item.title}</p>
          {item.evidence?.length > 0 && <Evidence lines={item.evidence} whole={item.severity === 'critical'} />}
          <MetaLine className="mt-0.5" items={[agoText(item.since), item.basis === 'estimated' && 'Estimated']} />
        </div>
      </div>
      <a
        href={item.path}
        onClick={(e) => {
          if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
          e.preventDefault();
          onOpenPath(item.path);
        }}
        className="ml-8 inline-flex shrink-0 items-center gap-1 self-start rounded-md border px-3 py-1.5 text-sm font-medium hover:bg-muted sm:ml-0"
      >
        {item.action}
        <ArrowRight className="h-4 w-4" aria-hidden="true" />
      </a>
    </li>
  );
}

// NeedsAttention opens the Overview: a ranked list of what is down, stuck, at
// risk or costs more than it has to, each with its evidence and the page to
// act on it.
export function NeedsAttention({ onOpenPath }) {
  const [report, setReport] = useState(null);
  const [error, setError] = useState(null);
  const [all, setAll] = useState(false);

  const load = useCallback(async () => {
    try {
      const { data } = await axios.get(`${API_URL}/api/v1/attention`);
      setReport(data);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message || 'Failed to load');
    }
  }, []);
  usePolling(load, refreshEvery(report));

  const items = report?.items || [];
  const checks = checksText(report?.checks);
  const shown = all ? items : items.slice(0, SHOWN);

  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle>What needs attention</CardTitle>
        {items.length > 0 && <p className="text-sm text-muted-foreground">{headline(items)}</p>}
        {oldNote(report) && <p role="status" className="text-sm text-muted-foreground">{oldNote(report)}</p>}
      </CardHeader>
      <CardContent>
        {error && (
          <p role="alert" className="mb-2 text-sm text-red-700 dark:text-red-300">
            {report ? `Could not refresh the list: ${error}. This is the last one.` : `Could not check the cluster: ${error}`}
          </p>
        )}
        {!report && !error && <SkeletonRows rows={3} />}
        {report && items.length === 0 && (
          <EmptyState icon={CheckCircle2} className="border-0 py-6" title="Nothing needs attention" hint="Everything that could be checked looks fine." />
        )}
        {shown.length > 0 && (
          <ul className="divide-y">
            {shown.map((item) => <Item key={item.id} item={item} onOpenPath={onOpenPath} />)}
          </ul>
        )}
        {items.length > SHOWN && (
          <button type="button" onClick={() => setAll((v) => !v)} className="mt-2 text-sm font-medium underline underline-offset-2">
            {all ? 'Show fewer' : `Show all ${items.length}`}
          </button>
        )}
        {report && (
          <div className="mt-3 border-t pt-3 text-xs text-muted-foreground">
            <p>{checks.ok}</p>
            {checks.failed.map((line) => <p key={line}>{line}</p>)}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
