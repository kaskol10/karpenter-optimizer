import React, { useMemo } from 'react';
import { ChevronRight, TriangleAlert } from 'lucide-react';
import { cn } from '../../lib/utils';
import { formatCurrency } from '../../lib/currency';
import { monthly } from '../../lib/nodes';
import { nodeStateText } from '../NodeBits';
import { groupNodes, lensColor, tileSize } from '../../lib/topologyLenses';
import { NodeTile, StripLegend, tileLabel } from './NodeTile';

// Up to this many nodes, the map shows what is on each one. Above it, a node
// is a small square, so the whole cluster still fits on a screen.
const MAX_TILES = 60;

// tileRange is the smallest and largest tile side (px) for a cluster size.
export function tileRange(count) {
  if (count > 300) return [10, 22];
  if (count > 100) return [12, 30];
  return [22, 56];
}

// PoolCount says how many nodes a NodePool has; in compare mode the ghosts
// of removed nodes are counted apart ("14 nodes, 4 removed").
// The cost is left out when a node has no price: the sum would be too low.
function PoolCount({ group, currency }) {
  const nodes = group.zones.flatMap((z) => z.nodes);
  const removed = nodes.filter((n) => n.change === 'removed').length;
  const costs = nodes.filter((n) => n.change !== 'removed').map(monthly);
  const count = group.count - removed;
  return (
    <span className="text-xs font-normal text-muted-foreground">
      {count} node{count === 1 ? '' : 's'}
      {removed > 0 && `, ${removed} removed`}
      {costs.length > 0 && costs.every((c) => c !== null) && `, ${formatCurrency(costs.reduce((a, b) => a + b, 0), currency)} a month`}
    </span>
  );
}

// ClusterMap is the Cluster zoom level, by NodePool: a tile per node with its
// workloads, or in a large cluster a small square per node, by zone, sized by
// allocatable CPU and coloured by the lens. Plain DOM: a 1,000-node cluster is 1,000 small buttons, which the
// browser lays out in a few milliseconds. In compare mode nodes carry a
// `change`: launched nodes get a green ring, removed ones come back as
// dashed red ghosts.
export function ClusterMap({ nodes, lens, ctx, onSelectNode, onSelectPool, matches, drained = new Set() }) {
  const groups = useMemo(() => groupNodes(nodes), [nodes]);
  const maxCpu = useMemo(() => Math.max(0, ...nodes.map((n) => n.cpuUsage?.allocatable || 0)), [nodes]);
  // Smaller tiles as the cluster grows, so a few hundred nodes fit on one screen.
  const [minPx, maxPx] = tileRange(nodes.length);
  const tiles = nodes.length <= MAX_TILES;

  return (
    <div className={tiles ? 'space-y-6' : 'grid gap-x-8 gap-y-5 lg:grid-cols-2'}>
      {tiles && <StripLegend />}
      {groups.map((group) => (
        <section key={group.pool} aria-label={`Nodes of ${group.pool}`}>
          <button
            type="button"
            onClick={() => onSelectPool(group.pool)}
            className="mb-2 flex flex-wrap items-center gap-x-1.5 text-left text-sm font-semibold hover:underline"
          >
            {group.pool}
            <PoolCount group={group} currency={ctx.currency} />
            <ChevronRight className="h-3.5 w-3.5 text-muted-foreground" aria-hidden="true" />
          </button>
          {tiles ? (
            <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(17rem,100%),1fr))] gap-2">
              {group.zones.flatMap((z) => z.nodes).map((node) => (
                <li key={node.name}>
                  <NodeTile node={node} lens={lens} ctx={ctx} onSelect={onSelectNode} matches={matches} drained={drained.has(node.name)} />
                </li>
              ))}
            </ul>
          ) : (
          <div className="space-y-2">
            {group.zones.map((zone) => (
              <div key={zone.zone} className="flex items-start gap-3">
                <span className="w-20 shrink-0 pt-0.5 text-xs text-muted-foreground">{zone.zone}</span>
                <ul className="flex flex-wrap items-end gap-1" aria-label={`${group.pool} in ${zone.zone}`}>
                  {zone.nodes.map((node) => {
                    const c = lensColor(lens, node, ctx);
                    const size = tileSize(node, maxCpu, minPx, maxPx);
                    const ghost = node.change === 'removed';
                    return (
                      <li key={node.name}>
                        <button
                          type="button"
                          onClick={() => onSelectNode(node.name)}
                          aria-label={tileLabel(node, c.value, drained.has(node.name))}
                          title={`${node.name}\n${node.instanceType || ''}\n${c.title}${nodeStateText(node) ? `\n${nodeStateText(node)}` : ''}`}
                          className={cn(
                            'block rounded-sm ring-offset-background transition-transform hover:scale-110 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1',
                            drained.has(node.name) && 'opacity-30 outline outline-2 outline-dashed outline-sky-500',
                            node.change === 'added' && 'ring-2 ring-emerald-500 ring-offset-2',
                            node.leavingSince && !drained.has(node.name) && 'outline outline-2 outline-offset-2 outline-dashed outline-amber-500',
                            node.notReady && 'flex items-center justify-center ring-2 ring-red-500 ring-offset-2',
                            ghost && 'border-2 border-dashed border-red-500',
                          )}
                          style={{ width: size, height: size, background: ghost ? 'transparent' : c.fill }}
                        >
                          {node.notReady && size >= 20 && <TriangleAlert className="h-4 w-4 text-black" aria-hidden="true" />}
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </div>
            ))}
          </div>
          )}
        </section>
      ))}
    </div>
  );
}
