import React, { useCallback, useState } from 'react';
import axios from 'axios';
import { Card, CardContent, CardHeader, CardTitle } from './ui/card';
import { API_URL } from '../lib/api';
import { usePolling } from '../hooks/usePolling';

const LIST = 10;

// Karpenter's word for why it removed a node, in plain words.
const REASONS = {
  Empty: 'No pod needed it any more.',
  Underutilized: 'Its pods fit on other nodes, or on a cheaper one.',
  Drifted: 'It was no longer as its NodePool or node class says.',
  Expired: 'It had reached the age its NodePool allows.',
  SpotInterrupted: 'The cloud took its Spot capacity back.',
};

export const reasonText = (reason) => (reason ? REASONS[reason] || `${reason}.` : 'Why is not known: removed by hand, by another controller, or the event is gone.');

const time = (at) => new Date(at).toLocaleString([], { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });

// GoneNodes is the nodes that left and why. That is mostly Karpenter doing its
// work, so nothing here is an alarm.
export function GoneNodes() {
  const [nodes, setNodes] = useState(null);
  const [error, setError] = useState(null);
  const [showAll, setShowAll] = useState(false);
  const load = useCallback(async () => {
    try {
      const res = await axios.get(`${API_URL}/api/v1/disruptions/recent`, { params: { hours: 24 } });
      setNodes(res.data.deletions || []);
      setError(null);
    } catch (err) {
      setError(err.response?.data?.error || err.message);
    }
  }, []);
  usePolling(load, 60000);

  if (!nodes && !error) return null;
  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle>Nodes that left</CardTitle>
        <p className="text-sm text-muted-foreground">From the events that Kubernetes still has, often only those of the last hour.</p>
      </CardHeader>
      <CardContent>
        {error && <p role="alert" className="text-sm text-red-700 dark:text-red-300">Could not read them: {error}</p>}
        {nodes?.length === 0 && <p className="text-sm text-muted-foreground">None in that time.</p>}
        {nodes?.length > 0 && (
          <ul className="divide-y" aria-label="Nodes that left">
            {(showAll ? nodes : nodes.slice(0, LIST)).map((n) => (
              <li key={n.nodeName} className="grid grid-cols-[1fr_auto] gap-x-4 py-2 text-sm">
                <p className="break-words font-medium">{n.nodeName}</p>
                <p className="whitespace-nowrap text-muted-foreground">{time(n.lastSeen)}</p>
                <p className="col-span-2 text-muted-foreground">{reasonText(n.reason)}</p>
              </li>
            ))}
          </ul>
        )}
        {nodes?.length > LIST && !showAll && (
          <button type="button" className="mt-2 text-sm font-medium text-primary hover:underline" onClick={() => setShowAll(true)}>Show all {nodes.length}</button>
        )}
      </CardContent>
    </Card>
  );
}
