import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import NodesPage from './NodesPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const pod = (name, usage) => ({ namespace: 'shop', name, workloadType: 'deployment', requests: { cpuCores: 1, memoryGiB: 2 }, usage });
const node = (name, extra = {}) => ({
  name: `${name}.example.internal`, nodePool: 'general', instanceType: 'm7g.xlarge', capacityType: 'spot', costPerHour: 0.1, costSource: 'spot-market', creationTime: '2020-01-01T00:00:00Z',
  cpuUsage: { used: 2, allocatable: 4 }, memoryUsage: { used: 6, allocatable: 8 }, podCount: 1, pods: [pod(`web-${name}`, { cpuCores: 0.25, memoryGiB: 1 })], ...extra,
});
const topology = {
  currency: 'USD', usage: { source: 'prometheus', window: 'p95 over 24h' },
  nodes: [
    node('a'),
    node('b', { cpuUsage: { used: 0.2, allocatable: 4 }, memoryUsage: { used: 0.4, allocatable: 8 } }),
    node('own', { nodePool: '', costPerHour: null, pods: null, podCount: 3 }),
    node('down', { nodePool: 'other', costPerHour: 0.05, costSource: 'spot-estimate', notReady: { since: '2020-01-01T00:00:00Z' } }),
  ],
};
const nodepools = [{
  name: 'general', taints: [{ key: 'team', value: 'shop', effect: 'NoSchedule' }],
  capacityWhatIf: { spotNodes: 2, onDemandNodes: 0, current: { perHour: 0.2, source: 'spot-market' }, allOnDemand: { perHour: 0.5, source: 'aws-pricing-api' }, byType: [] },
}];
const serve = (t = topology) => axios.get.mockImplementation((url) => (url.endsWith('/nodepools') ? Promise.resolve({ data: { nodepools } }) : Promise.resolve({ data: t })));

describe('NodesPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/cluster/nodes'));
  afterEach(() => vi.clearAllMocks());

  test('nodes by pool, with use, cost and the ones hardly needed', async () => {
    serve();
    const onOpenPath = vi.fn();
    render(<NodesPage onOpenPath={onOpenPath} />);
    expect(await screen.findByText('4 nodes, $182.50 a month')).toBeInTheDocument();
    expect(screen.getByText(/1 node is mostly free, for \$73.00 a month/)).toBeInTheDocument();
    expect(screen.getByText(/1 node without a price is not in the total/)).toBeInTheDocument();
    const general = screen.getByRole('list', { name: 'Nodes of general' });
    expect(within(general).getAllByRole('listitem')).toHaveLength(2);
    expect(within(general).getAllByText(/0.25 used/)).toHaveLength(2);
    expect(within(general).getByText('Mostly free')).toBeInTheDocument();
    expect(await screen.findByText('All on-demand: $219.00 more a month (+150%)')).toBeInTheDocument();
    expect(screen.getByText(/Taints: team=shop:NoSchedule/)).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Nodes of other' })).toHaveTextContent(/Not ready.*estimated/);
    expect(screen.getByRole('list', { name: 'Nodes without a NodePool' })).toHaveTextContent('No price');

    await userEvent.click(within(general).getByRole('link', { name: 'a' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/cluster/topology?node=a.example.internal');
  });

  test('its pods, and finding a node by pod', async () => {
    serve();
    render(<NodesPage />);
    await userEvent.type(await screen.findByRole('searchbox'), 'web-b');
    expect(screen.getByText('1 of 4 nodes')).toBeInTheDocument();
    expect(screen.getByText(/^1 pod matches and runs on 1 of 4 nodes/)).toBeInTheDocument();
    expect(screen.getByText('shop/web-b').parentElement).toHaveTextContent(/^Runs shop\/web-b/);
    expect(screen.queryByText(/All on-demand/)).not.toBeInTheDocument(); // it is about the whole pool
    await userEvent.click(screen.getByRole('button', { name: '1 pod' }));
    expect(screen.getByRole('list', { name: 'Pods on b' })).toHaveTextContent('shop/web-b0.25 of 1 CPU, 1 of 2 GiB');
    await userEvent.type(screen.getByRole('searchbox'), 'zzz');
    expect(screen.getByText('No node matches.')).toBeInTheDocument();
  });

  test('says why a node is there, and that use is still being read', async () => {
    axios.get.mockImplementation((url) => {
      if (url.endsWith('/costs')) return Promise.resolve({ data: { spare: { nodes: 1, names: ['a.example.internal'] }, namespaces: [{ name: 'shop', workloads: [{ name: 'big', keeps: { nodes: 1, names: ['down.example.internal'] } }] }] } });
      if (url.endsWith('/holds')) return Promise.resolve({ data: { nodes: [{ name: 'a.example.internal', why: 'budget', holds: [{ kind: 'budget', object: 'shop/db', covers: 1 }] }] } });
      return Promise.resolve({ data: url.endsWith('/nodepools') ? { nodepools } : { ...topology, usage: null, usageLoading: true } });
    });
    render(<NodesPage />);
    expect(await screen.findByText(/It stays because of the disruption budget shop\/db \(for 1 pod\)/)).toBeInTheDocument();
    expect(screen.getByText(/The pods of 1 node fit on the others by what they request, for \$73.00 a month/)).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Nodes of other' })).toHaveTextContent('Could go without shop/big.');
    expect(screen.getByText(/is still being read/)).toBeInTheDocument();
  });

  test('works without NodePools and without use, and says when it fails', async () => {
    axios.get.mockImplementation((url) => (url.endsWith('/nodepools') ? Promise.reject(new Error('no Karpenter')) : Promise.resolve({ data: { ...topology, usage: null } })));
    const { unmount } = render(<NodesPage />);
    expect(await screen.findByText(/What pods really use is not known/)).toBeInTheDocument();
    unmount();
    serve({ nodes: [] });
    const empty = render(<NodesPage />);
    expect(await screen.findByText('No nodes found')).toBeInTheDocument();
    empty.unmount();
    axios.get.mockRejectedValue(new Error('no answer'));
    render(<NodesPage />);
    expect(await screen.findByText('no answer')).toBeInTheDocument();
  });
});
