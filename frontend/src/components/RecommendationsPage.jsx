import React, { useCallback, useEffect, useRef, useState } from 'react';
import axios from 'axios';
import { Check, Copy, Loader2, RefreshCw, Sparkles } from 'lucide-react';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { EmptyState } from './ui/empty-state';
import { SkeletonRows } from './ui/skeleton';
import { MetaLine, PricingSourceLabel } from './NodeBits';
import { API_URL } from '../lib/api';
import { ranText } from '../lib/costs';
import { useCurrencyFormatter } from '../lib/currency';
import { lineDiff } from '../lib/lineDiff';
import { useUrlParam } from '../hooks/useUrlParam';
import { cn } from '../lib/utils';
import { PathLink } from './PathLink';

const HOURS_PER_MONTH = 730;
const AGAIN = 30000;
const CAPACITY = { spot: 'Spot', 'on-demand': 'On-demand', mixed: 'Spot and on-demand' };
const RISKS = {
  low: { label: 'Low risk', className: 'border-emerald-500 text-emerald-700 dark:text-emerald-300' },
  medium: { label: 'Medium risk', className: 'border-amber-500 text-amber-700 dark:text-amber-300' },
  high: { label: 'High risk', className: 'border-red-500 text-red-700 dark:text-red-300' },
};

const share = (part, whole) => (whole > 0 ? ` (${Math.round((part / whole) * 100)}% requested)` : '');

// savesPerMonth is for the nodes a NodePool had on average when they come and
// go, such as those for CI jobs, and else for the nodes of now.
const savesPerMonth = (rec) => rec.average?.savePerMonth ?? rec.costSavings * HOURS_PER_MONTH;

// averageCost is what the nodes a NodePool had on average cost a month, null
// when its saving is for the nodes of now.
const averageCost = (rec) => (rec.average?.savePercent > 0 ? (rec.average.savePerMonth / rec.average.savePercent) * 100 : null);

function BeforeAfter({ rec, currency }) {
  const average = averageCost(rec);
  const rows = [
    ['Nodes', rec.currentNodes, rec.recommendedNodes],
    ['Type', (rec.currentInstanceTypes || []).join(', '), (rec.recommendedInstanceTypes || []).join(', ')],
    ['CPU for pods', `${rec.currentCPUCapacity.toFixed(1)} cores${share(rec.currentCPUUsed, rec.currentCPUCapacity)}`, `${rec.recommendedTotalCPU.toFixed(1)} cores${share(rec.currentCPUUsed, rec.recommendedTotalCPU)}`],
    ['Memory for pods', `${rec.currentMemoryCapacity.toFixed(1)} GiB${share(rec.currentMemoryUsed, rec.currentMemoryCapacity)}`, `${rec.recommendedTotalMemory.toFixed(1)} GiB${share(rec.currentMemoryUsed, rec.recommendedTotalMemory)}`],
    ['Cost a month', currency(rec.currentCost * HOURS_PER_MONTH), currency(rec.recommendedCost * HOURS_PER_MONTH)],
    ...(average === null ? [] : [['Cost a month, on average', currency(average), currency(average - savesPerMonth(rec))]]),
  ];
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead>
          <tr className="text-left text-muted-foreground">
            <th scope="col" className="py-1 pr-4 font-normal"><span className="sr-only">Figure</span></th>
            <th scope="col" className="py-1 pr-4 font-medium">Now</th>
            <th scope="col" className="py-1 font-medium">Recommended</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(([label, now, next]) => (
            <tr key={label} className="border-t align-top">
              <th scope="row" className="py-1.5 pr-2 text-left sm:whitespace-nowrap sm:pr-4 font-normal text-muted-foreground">{label}</th>
              <td className="py-1.5 pr-2 sm:pr-4">{now}</td>
              <td className="py-1.5 font-medium">{next}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const DIFF = {
  add: { sign: '+', className: 'bg-emerald-500/15' },
  remove: { sign: '-', className: 'bg-red-500/15' },
  same: { sign: ' ', className: '' },
};

function PatchDiff({ patch }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(patch.after);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false); // clipboard blocked: the text can still be selected
    }
  };
  return (
    <details className="rounded-md border">
      <summary className="cursor-pointer px-3 py-2 text-sm font-medium">The change to the NodePool</summary>
      <div className="space-y-2 border-t p-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <MetaLine items={[<code key="path">{patch.path}</code>]} />
          <Button variant="outline" size="sm" onClick={copy}>
            {copied ? <Check className="mr-2 h-4 w-4" /> : <Copy className="mr-2 h-4 w-4" />}
            {copied ? 'Copied' : 'Copy the new block'}
          </Button>
        </div>
        <pre className="overflow-x-auto rounded bg-muted/50 p-2 text-xs leading-5" aria-label="NodePool change">
          {lineDiff(patch.before, patch.after).map((line, i) => (
            <div key={i} className={DIFF[line.type].className}>{`${DIFF[line.type].sign} ${line.text}`}</div>
          ))}
        </pre>
        <p className="text-xs text-muted-foreground">
          Nothing is changed from here. Once applied, Karpenter replaces the pool&apos;s nodes of other types a few at a time, within its disruption budgets, and starts as many as the pods need.
        </p>
      </div>
    </details>
  );
}

function RecommendationCard({ rec, explanation, focused }) {
  const currency = useCurrencyFormatter();
  const ref = useRef(null);
  useEffect(() => {
    if (focused) ref.current?.scrollIntoView?.({ block: 'start' });
  }, [focused]);
  const risk = RISKS[rec.risk];
  return (
    <Card ref={ref} className={cn(focused && 'ring-2 ring-primary')}>
      <CardHeader className="pb-3">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle className="text-lg">{rec.nodePoolName}</CardTitle>
          {risk && <Badge variant="outline" className={risk.className}>{risk.label}</Badge>}
          <Badge variant="outline">{CAPACITY[rec.capacityType] || rec.capacityType}</Badge>
        </div>
        <p className="text-emerald-700 dark:text-emerald-300">
          <span className="text-xl font-semibold">{currency(savesPerMonth(rec))} less a month</span>
          <span className="text-sm"> ({(rec.average?.savePercent ?? rec.costSavingsPercent).toFixed(0)}%)</span>
        </p>
        {rec.average && (
          <p className="text-sm">
            {rec.average.some ? 'Some of its nodes came in the last day' : 'Its nodes come and go'}: {Number(rec.average.nodes.toPrecision(2))} on average {ranText(rec.average)}, {rec.currentNodes} now.{' '}
            The amount is for that average, the last line of the table{rec.average.some && ', less nodes that hold all its pods of now'}. The rest of the table is for now.
          </p>
        )}
      </CardHeader>
      <CardContent className="space-y-4">
        <BeforeAfter rec={rec} currency={currency} />
        {rec.riskReasons?.length > 0 && (
          <div className="text-sm">
            <p className="font-medium">What to keep in mind</p>
            <ul className="list-disc pl-5 text-muted-foreground">
              {rec.riskReasons.map((r) => <li key={r}>{r}</li>)}
            </ul>
          </div>
        )}
        <div className="space-y-1 text-sm text-muted-foreground">
          {rec.alternativeInstanceTypes?.length > 0 && <p>Can stand in one for one: {rec.alternativeInstanceTypes.join(', ')}.</p>}
          {rec.interruption && !rec.riskReasons?.some((r) => r.includes(rec.interruption)) && <p>AWS took back {rec.interruption} of this Spot type last month, region-wide.</p>}
          <p>
            {rec.usageWindow
              ? `Sized on what the pods request, or use if that is more (${rec.usageWindow}), plus 10%.`
              : 'Sized on what the pods request, plus 10%. What they really use is not known.'}
          </p>
          <p className="text-xs"><PricingSourceLabel source={rec.pricingSource} /></p>
        </div>
        {explanation && <p className="whitespace-pre-wrap rounded-md bg-muted/50 p-3 text-sm">{explanation}</p>}
        {rec.patch && <PatchDiff patch={rec.patch} />}
      </CardContent>
    </Card>
  );
}

// failure is what the backend said. A proxy in between can put a page of its
// own there, which gives no reason: then the status has to do.
const failure = (err) => (err.response?.data?.error ? err.response.data : { error: err.message });

function PoolLink({ pool, onOpenPath }) {
  return <PathLink path={`/cluster/topology?pool=${encodeURIComponent(pool)}`} onOpenPath={onOpenPath}>See what runs there</PathLink>;
}

// RecommendationsPage lists what each NodePool could run on for less: before
// and after, what could go wrong, and the NodePool change to make. Read-only.
// canExplain is true when a language model is configured.
export default function RecommendationsPage({ canExplain = false, onOpenPath }) {
  const currency = useCurrencyFormatter();
  const [data, setData] = useState(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(null);
  const [explanations, setExplanations] = useState({});
  const [explaining, setExplaining] = useState(false);
  const [pool] = useUrlParam('pool');

  const load = useCallback(async (refresh) => {
    setLoading(true);
    try {
      const res = await axios.get(`${API_URL}/api/v1/savings`, { params: refresh ? { refresh: true } : {} });
      setData(res.data);
      setError(null);
      setExplanations({});
    } catch (err) {
      setError(failure(err));
    } finally {
      setLoading(false);
    }
  }, []);
  useEffect(() => {
    load(false);
  }, [load]);
  // The list of instance types is still being downloaded: only a few were compared.
  const early = Boolean(data?.nodePools?.some((r) => r.fewTypes === 'loading'));
  useEffect(() => {
    if (!early) return undefined;
    const again = setTimeout(() => load(false), AGAIN);
    return () => clearTimeout(again);
  }, [early, data, error, load]);

  const explain = async () => {
    setExplaining(true);
    try {
      const res = await axios.get(`${API_URL}/api/v1/recommendations`);
      setExplanations(Object.fromEntries((res.data.recommendations || []).map((r) => [r.nodePoolName, r.aiReasoning || ''])));
    } catch (err) {
      setError(failure(err));
    } finally {
      setExplaining(false);
    }
  };

  if (error?.code === 'karpenter_not_found') {
    return (
      <EmptyState title="Recommendations need Karpenter" hint="They compare NodePools, and Karpenter is not installed in this cluster. Two pages work without it:">
        <p className="mt-3 flex flex-wrap justify-center gap-x-4 gap-y-1 text-sm">
          <PathLink path="/optimize/savings" onOpenPath={onOpenPath}>Other ways to pay less</PathLink>
          <PathLink path="/optimize/requests" onOpenPath={onOpenPath}>What each workload could request</PathLink>
        </p>
      </EmptyState>
    );
  }

  const pools = data?.nodePools || [];
  const found = pools.filter((r) => r.hasRecommendation).sort((a, b) => savesPerMonth(b) - savesPerMonth(a));
  const empty = pools.filter((r) => !r.hasRecommendation && r.nearlyEmpty);
  const rest = pools.filter((r) => !r.hasRecommendation && !r.nearlyEmpty);
  const cost = data?.cost;
  const saves = found.reduce((sum, r) => sum + savesPerMonth(r), 0);
  const averaged = found.filter((r) => averageCost(r) !== null);
  const total = averaged.reduce((sum, r) => sum + averageCost(r) - r.currentCost * HOURS_PER_MONTH, (cost?.current || 0) * HOURS_PER_MONTH);

  return (
    <div className="space-y-6">
      <Card>
        <CardHeader className="flex-row flex-wrap items-start justify-between gap-3 space-y-0">
          <div>
            <CardTitle>Recommendations</CardTitle>
            <p className="mt-1 text-sm text-muted-foreground">
              The cheapest nodes that hold each NodePool&apos;s pods, within the limits the NodePool sets.
            </p>
          </div>
          <div className="flex flex-wrap gap-2">
            {canExplain && found.length > 0 && (
              <Button variant="outline" size="sm" onClick={explain} disabled={explaining}>
                {explaining ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : <Sparkles className="mr-2 h-4 w-4" />}
                Explain with the language model
              </Button>
            )}
            <Button variant="outline" size="sm" onClick={() => load(true)} disabled={loading}>
              <RefreshCw className={cn('mr-2 h-4 w-4', loading && 'animate-spin')} />
              Work out again
            </Button>
          </div>
        </CardHeader>
        <CardContent>
          {error && <p role="alert" className="mb-3 text-sm text-red-700 dark:text-red-300">Could not work out the recommendations: {error.error}</p>}
          {!data && loading && (
            <>
              <p className="mb-3 text-sm text-muted-foreground">Comparing instance types. The first time takes about half a minute.</p>
              <SkeletonRows rows={3} />
            </>
          )}
          {data && (
            <>
              <p className="text-2xl font-semibold">
                {cost.savings > 0 ? `${currency(saves)} less a month` : early ? 'No cheaper setup found yet' : 'No cheaper setup found'}
              </p>
              {early && <p className="text-sm">The list of instance types is still being downloaded, and only a few common ones were compared. This page looks again by itself.</p>}
              <MetaLine
                items={[
                  `NodePools cost ${currency(total)} a month${averaged.length > 0 ? ', with the nodes they had on average' : ' now'}`,
                  cost.savings > 0 && `${currency(total - saves)} with these nodes`,
                  cost.costUnknown && 'some nodes have no price',
                  `worked out at ${new Date(data.asOf).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}`,
                  data.spotMarket && `Spot data: ${data.spotMarket.source}`,
                ]}
              />
            </>
          )}
        </CardContent>
      </Card>

      {found.length > 0 && (
        <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
          {found.map((rec) => (
            <RecommendationCard key={rec.nodePoolName} rec={rec} explanation={explanations[rec.nodePoolName]} focused={rec.nodePoolName === pool} />
          ))}
        </div>
      )}

      {empty.length > 0 && (
        <Card>
          <CardHeader className="pb-2">
            <CardTitle className="text-lg">Nearly empty</CardTitle>
            <p className="text-sm text-muted-foreground">No cheaper type is proposed, but these nodes cost money and hold little.</p>
          </CardHeader>
          <CardContent>
            <ul className="divide-y">
              {empty.map((r) => (
                <li key={r.nodePoolName} className="space-y-1 py-2 text-sm">
                  <p>
                    <span className="font-medium">{r.nodePoolName}</span>
                    {!r.currentCostUnknown && `: ${currency(r.currentCost * HOURS_PER_MONTH)} a month`}
                  </p>
                  <p className="text-muted-foreground">{r.reasoning}</p>
                  <PoolLink pool={r.nodePoolName} onOpenPath={onOpenPath} />
                </li>
              ))}
            </ul>
          </CardContent>
        </Card>
      )}

      {rest.length > 0 && (
        <Card>
          <CardHeader className="pb-2"><CardTitle className="text-lg">No change proposed</CardTitle></CardHeader>
          <CardContent>
            <ul className="divide-y">
              {rest.map((r) => (
                <li key={r.nodePoolName} className="py-2 text-sm">
                  <span className="font-medium">{r.nodePoolName}</span>
                  <p className="text-muted-foreground">{r.reasoning}</p>
                </li>
              ))}
            </ul>
          </CardContent>
        </Card>
      )}
    </div>
  );
}
