import React from 'react';
import { expect, test, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { ClusterMap } from './ClusterMap';
import { lensContext } from '../../lib/topologyLenses';

const node = (name, more) => ({
  name: `${name}.example.internal`, nodePool: 'general', zone: 'zone-a', instanceType: 'm7g.xlarge', capacityType: 'spot', costPerHour: 0.1,
  cpuUsage: { allocatable: 4, used: 2 }, memoryUsage: { allocatable: 16, used: 4 },
  pods: [{ namespace: 'shop', name: 'web-1', workloadName: 'web', requests: { cpuCores: 2, memoryGiB: 4 }, usage: { cpuCores: 3, memoryGiB: 1 } }],
  ...more,
});
const show = (nodes, props = {}) => render(<ClusterMap nodes={nodes} lens="requests" ctx={lensContext(nodes)} onSelectNode={vi.fn()} onSelectPool={vi.fn()} {...props} />);

test('a tile says what the node is, what it costs and who holds it', () => {
  const onSelectNode = vi.fn();
  show([node('node-1')], { onSelectNode });
  const tile = screen.getByRole('button', { name: 'node-1.example.internal: 50%' });
  expect(tile.textContent).toContain('node-1$73.00');
  expect(tile.textContent).toContain('m7g.xlarge · spot · zone-a');
  expect(tile.textContent).toContain('Most CPU: shop/web, 50%');
  expect(within(tile).getByTitle('shop/web: 3 used, 2 requested of 4 cores')).toBeInTheDocument();
  expect(screen.getByRole('button', { name: /^general/ }).textContent).toBe('general1 node, $73.00 a month');
  fireEvent.click(tile);
  expect(onSelectNode).toHaveBeenCalledWith('node-1.example.internal');
});

test('a node without a price has none, and the pool claims no total; GPUs say how much they worked', () => {
  show([node('node-1'), node('node-2', { costPerHour: null, gpuCapacity: 1, gpuAllocated: 0, gpuBusyPercent: 12 })]);
  expect(screen.getByRole('button', { name: /^node-2/ }).textContent).toContain('No price');
  expect(screen.getByText(/GPUs worked/)).toBeInTheDocument();
  expect(screen.getByRole('button', { name: /^general/ }).textContent).toBe('general2 nodes');
});

test('a removed node keeps its place without strips; a large cluster keeps the small squares', () => {
  const { unmount } = show([node('node-1', { change: 'removed' })]);
  expect(screen.getByRole('button', { name: 'node-1.example.internal: removed since then' }).textContent).not.toContain('CPU');
  unmount();
  show(Array.from({ length: 61 }, (_, i) => node(`node-${i}`)));
  expect(screen.getByRole('button', { name: 'node-60.example.internal: 50%' }).textContent).toBe('');
  expect(screen.queryByRole('list', { name: 'What the strips show' })).not.toBeInTheDocument();
});
