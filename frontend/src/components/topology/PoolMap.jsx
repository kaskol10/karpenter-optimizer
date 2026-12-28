import React from 'react';
import { groupNodes } from '../../lib/topologyLenses';
import { NodeTile, StripLegend } from './NodeTile';

// PoolMap is the NodePool zoom level: the pool's nodes as tiles, by zone.
export function PoolMap({ nodes, lens, ctx, onSelectNode, matches, drained = new Set() }) {
  const [group] = groupNodes(nodes);
  if (!group) return null;
  return (
    <div className="space-y-4">
      <StripLegend />
      {group.zones.map((zone) => (
        <section key={zone.zone} aria-label={zone.zone}>
          <p className="mb-2 text-xs font-medium text-muted-foreground">{zone.zone}</p>
          <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(17rem,100%),1fr))] gap-2">
            {zone.nodes.map((node) => (
              <li key={node.name}>
                <NodeTile node={node} lens={lens} ctx={ctx} onSelect={onSelectNode} matches={matches} drained={drained.has(node.name)} />
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
