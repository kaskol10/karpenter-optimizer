import React from 'react';
import { Card, CardContent, CardHeader, CardTitle } from '../ui/card';
import { Button } from '../ui/button';
import { Badge } from '../ui/badge';
import { Input } from '../ui/input';
import { cn, formatGPUMem } from '../../lib/utils';
import { CopyablePodName } from './CopyablePodName';
import { GPUTanks } from './GPUTanks';
import { NodeActions } from './NodeActions';
import { BlastRadiusNote } from './BlastRadius';
import { NodePodBar } from './NodePodBar';
import { GpuSummaryBadge, LeavingBadge, MetaLine, NotReadyBadge, livePrice } from '../NodeBits';
import { getPodKey, formatNodeAge, hashToHue, isDaemonSetPod } from './podUtils';
import { formatCurrency } from '../../lib/currency';
import { nodeMoney, podAmounts, podCost } from '../../lib/nodes';
import { nodeGpus } from '../../lib/gpuFit';
import { interruptionText } from '../../lib/topologyLenses';

// NodeCard renders one node: its badges, request bars, GPU lanes and the
// optional drill-down list of every pod on the node. `pods` is the node's pods
// after the view's filters; the drill-down always lists them all.
export function NodeCard({
  node,
  pods,
  metric,
  currency,
  focus,
  expanded,
  onToggleExpand,
  detailFilter,
  onDetailFilterChange,
  showAllPodsInList,
  copyPod,
  copiedKey,
  cardRef,
  fitMiB = null,
  onSelectGpu,
  gpuUsage,
  risks = [],
  onOpenLogs,
  onOpenDisruptions,
  onToggleDrain,
  drained = false,
  planned = [],
}) {
  const nodePods = node.pods || [];
  const money = (v) => formatCurrency(v, currency);
  const price = nodeMoney({ ...node, pods: nodePods }, money);
  const isFocusNode = !!focus && focus.node === node.name;
  const focusPodKey = isFocusNode ? focus.pod : null;

  return (
    <Card
      ref={cardRef}
      className={cn(isFocusNode && 'ring-2 ring-primary shadow-lg', drained && 'border-dashed border-sky-400 opacity-60')}
      aria-label={drained ? `${node.name} (simulated drain)` : undefined}
    >
      <CardHeader className="pb-2 space-y-1">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <CardTitle className="text-sm font-mono">{node.name}</CardTitle>
          <NotReadyBadge node={node} />
          <LeavingBadge node={node} />
          <GpuSummaryBadge node={node} />
        </div>
        <MetaLine
          items={[
            node.instanceType,
            node.capacityType,
            interruptionText(node) && (
              <span className={cn(node.interruption.band >= 3 && 'font-semibold text-amber-700 dark:text-amber-400')}>
                {interruptionText(node)}
              </span>
            ),
            node.zone,
            formatNodeAge(node.creationTime),
            `${nodePods.length} pods`,
          ]}
        />
        <p className="text-xs text-muted-foreground">
          <span className="text-sm font-semibold tabular-nums text-foreground">{price.cost}</span>
          {node.costPerHour != null && !livePrice(node.costSource) && ' (estimated)'}
          {price.rest && `. ${price.rest}`}
        </p>
        <div className="flex flex-wrap items-center gap-2 pt-1">
          <Button size="sm" variant="outline" onClick={onToggleExpand}>
            {expanded ? 'Hide node details' : 'Drill into node'}
          </Button>
          <NodeActions
            node={node}
            onOpenLogs={onOpenLogs}
            onOpenDisruptions={onOpenDisruptions}
            onToggleDrain={onToggleDrain}
            inDrain={drained}
          />
          {drained && <span className="text-xs font-medium text-sky-700 dark:text-sky-300">Drained in the simulation</span>}
        </div>
        <BlastRadiusNote risks={risks} />
      </CardHeader>
      <CardContent>
        <NodePodBar
          node={node}
          pods={pods}
          metric={metric}
          money={money}
          showAllPodsInList={showAllPodsInList}
          copyPod={copyPod}
          copiedKey={copiedKey}
          focusPodKey={focusPodKey}
        />
        {(() => {
          const gpuPods = pods.filter(
            (p) => (p.requests?.gpu || 0) > 0 || (p.requests?.gpuMemMiB || 0) > 0,
          );
          if ((node.gpuCapacity || 0) === 0 && (node.gpuPods || 0) === 0) return null;
          // Tanks whenever the node's GPU memory is known: they need a per-card
          // size. Otherwise the count-based bar.
          const layout = nodeGpus(node);
          return (
            <div className="mt-4 space-y-3 border-t pt-3">
              {layout ? (
                <GPUTanks
                  layout={layout}
                  visibleKeys={new Set(gpuPods.map(getPodKey))}
                  fitMiB={node.leavingSince ? null : fitMiB}
                  copyPod={copyPod}
                  copiedKey={copiedKey}
                  focusPodKey={focusPodKey}
                  focusGpu={isFocusNode ? focus.gpu || null : null}
                  onSelectGpu={onSelectGpu}
                  gpuUsage={gpuUsage}
                  planned={planned}
                />
              ) : (
                <NodePodBar
                  node={node}
                  pods={gpuPods}
                  metric="gpu"
                  money={money}
                  title="GPU requests"
                  showAllPodsInList={showAllPodsInList}
                  copyPod={copyPod}
                  copiedKey={copiedKey}
                  focusPodKey={focusPodKey}
                />
              )}
              {layout && (
                <NodePodBar
                  node={node}
                  pods={gpuPods}
                  metric="gpu"
                  money={money}
                  hideBar
                  showAllPodsInList={showAllPodsInList}
                  copyPod={copyPod}
                  copiedKey={copiedKey}
                  focusPodKey={focusPodKey}
                />
              )}
            </div>
          );
        })()}
        {pods.length === 0 && (
          <p className="text-xs text-muted-foreground mt-2">No pods match filters.</p>
        )}
        {expanded && (
          <div className="mt-4 space-y-2 border-t pt-3">
            {(() => {
              const detail = detailFilter;
              return (
                <>
                  <div className="flex items-center justify-between">
                    <p className="text-xs font-semibold">
                      Node detail pods (includes daemonsets)
                    </p>
                    <Badge variant="outline">{nodePods.length} pods</Badge>
                  </div>
                  <div className="flex flex-wrap gap-2 items-center">
                    <Button
                      size="sm"
                      variant={detail.daemonSetsOnly ? 'default' : 'outline'}
                      onClick={() =>
                        onDetailFilterChange({
                          daemonSetsOnly: !detail.daemonSetsOnly,
                        })
                      }
                    >
                      {detail.daemonSetsOnly ? 'DaemonSets only' : 'All pod types'}
                    </Button>
                    <Input
                      value={detail.search}
                      onChange={(e) =>
                        onDetailFilterChange({ search: e.target.value })
                      }
                      placeholder="Search in selected node"
                      className="h-8 max-w-xs"
                    />
                  </div>
                  <div className="max-h-72 overflow-y-auto space-y-1 pr-1">
                    {nodePods
                      .filter((pod) => {
                        if (detail.daemonSetsOnly && !isDaemonSetPod(pod)) return false;
                        if (!detail.search) return true;
                        const q = detail.search.toLowerCase();
                        return (
                          pod.name.toLowerCase().includes(q) ||
                          pod.namespace.toLowerCase().includes(q) ||
                          (pod.workloadType || '').toLowerCase().includes(q)
                        );
                      })
                      .map((pod) => (
                        <div
                          key={`detail-${getPodKey(pod)}`}
                          className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs rounded-md border bg-card/60 px-2 py-1 min-w-0"
                          title={`${pod.namespace}/${pod.name}`}
                        >
                          <span
                            className="inline-block w-2 h-2 rounded-full border border-foreground/10 shrink-0"
                            style={{
                              background: `hsl(${hashToHue(getPodKey(pod))} 70% 50% / 0.55)`,
                            }}
                          />
                          <CopyablePodName
                            pod={pod}
                            onCopy={copyPod}
                            copiedKey={copiedKey}
                            className="text-xs max-w-[calc(100%-1rem)]"
                          />
                          {pod.workloadType && (
                            <Badge variant="secondary" className="text-[11px]">
                              {pod.workloadType}
                            </Badge>
                          )}
                          <span className="ml-auto tabular-nums text-muted-foreground shrink-0">{podAmounts(pod)}</span>
                          {podCost(pod, money) && <span className="tabular-nums font-medium shrink-0">{podCost(pod, money)}</span>}
                          {(pod.requests?.gpu || 0) > 0 && (
                            <Badge
                              variant="outline"
                              className="text-[11px] border-purple-500 text-purple-700 shrink-0"
                            >
                              {pod.requests.gpu} GPU{pod.requests.gpuMemMiB > 0 ? ` / ${formatGPUMem(pod.requests.gpuMemMiB)}` : ''}
                            </Badge>
                          )}
                        </div>
                      ))}
                  </div>
                </>
              );
            })()}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
