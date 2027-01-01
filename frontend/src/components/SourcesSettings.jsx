import React, { useEffect, useState } from 'react';
import axios from 'axios';
import { AlertTriangle, CheckCircle2, CircleHelp, MinusCircle } from 'lucide-react';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { SkeletonRows } from './ui/skeleton';
import { API_URL } from '../lib/api';
import { cn } from '../lib/utils';

const STATES = {
  found: { text: 'Found', Icon: CheckCircle2, color: 'text-emerald-700 dark:text-emerald-400' },
  missing: { text: 'Missing', Icon: AlertTriangle, color: 'text-amber-700 dark:text-amber-400' },
  'not-found': { text: 'Not found', Icon: MinusCircle, color: 'text-muted-foreground' },
  unknown: { text: 'Not known', Icon: CircleHelp, color: 'text-muted-foreground' },
};

function headline({ prometheus, sources }) {
  if (prometheus === 'not-configured') return 'Prometheus is not set. Costs work without it; what pods use over days, traffic and how full volumes are do not. Set usage.prometheusUrl of the chart, or PROMETHEUS_URL.';
  if (prometheus === 'not-answering') return 'Prometheus does not answer, so what it has is not known.';
  const missing = sources.filter((s) => s.state === 'missing').length;
  return missing ? `Prometheus answers, and ${missing} of the sources that every cluster can have ${missing === 1 ? 'is' : 'are'} missing.` : 'Prometheus answers, and has what every cluster can have.';
}

// SourcesSettings says which metrics the numbers are read from are there, for
// whoever installs this, and what to do about the ones that are missing.
export function SourcesSettings() {
  const [report, setReport] = useState(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    let gone = false;
    axios.get(`${API_URL}/api/v1/sources`).then(
      (res) => !gone && setReport(res.data),
      () => !gone && setFailed(true),
    );
    return () => {
      gone = true;
    };
  }, []);

  return (
    <Card>
      <CardHeader>
        <CardTitle className="text-lg">Where the numbers come from</CardTitle>
      </CardHeader>
      <CardContent>
        {failed && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not read which metrics are there.</p>}
        {!report && !failed && <SkeletonRows rows={3} />}
        {report && (
          <>
            <p className="text-sm">{headline(report)}</p>
            {report.error && <p className="mt-1 break-words text-xs text-muted-foreground">{report.error}</p>}
            {!report.historyDurable && (
              <p className="mt-1 text-sm text-amber-800 dark:text-amber-300">The recorded costs are only in memory: a restart loses them. Set a database to keep them (database.enabled of the chart).</p>
            )}
            {report.prometheus !== 'not-configured' && (
              <ul className="mt-3 divide-y">
                {report.sources.map((source) => {
                  const { text, Icon, color } = STATES[source.state] || STATES.unknown;
                  return (
                    <li key={source.id} className="py-2 text-sm">
                      <div className="flex items-start justify-between gap-3">
                        <div className="min-w-0">
                          <p className="font-medium">{source.name}</p>
                          <p className="text-xs text-muted-foreground">{source.from}</p>
                        </div>
                        <span className={cn('flex shrink-0 items-center gap-1', color)}>
                          <Icon className="h-4 w-4" aria-hidden="true" />
                          {text}
                        </span>
                      </div>
                      {source.hint && <p className="mt-1">{source.hint}</p>}
                      {source.missing?.length > 0 && <p className="mt-1 break-words font-mono text-xs text-muted-foreground">{source.missing.join(', ')}</p>}
                    </li>
                  );
                })}
              </ul>
            )}
          </>
        )}
      </CardContent>
    </Card>
  );
}
