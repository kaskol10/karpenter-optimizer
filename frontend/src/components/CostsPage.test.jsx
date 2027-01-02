import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import CostsPage from './CostsPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));
vi.mock('./CostChanges', () => ({ default: () => null }));
vi.mock('./GpuHours', () => ({ default: () => null }));

const w = (name, used, idle, rest = {}) => ({ name, pods: 1, usedPerMonth: used, idlePerMonth: idle, unmeasuredPerMonth: 0, costPerMonth: used + idle, nodesPerMonth: used + idle, storagePerMonth: 0, ...rest });
const data = {
  currency: 'USD', notes: [], pricesLoading: false, nodes: 3, unpricedNodes: 0, unpricedVolumes: 0, estimatedPriceNodes: 1, usageSource: 'prometheus', usageWindow: 'p95 over 24h',
  costPerMonth: 200, nodesPerMonth: 180, storagePerMonth: 20, usedPerMonth: 50, idlePerMonth: 90, unmeasuredPerMonth: 0, freePerMonth: 55, unusedVolumesPerMonth: 5, unsplitPerMonth: 0,
  namespaces: [
    { ...w('shop', 30, 70), unusedVolumes: 1, unusedVolumesPerMonth: 5, workloads: [w('web', 28, 32, { pods: 3 }), w('orders-db', 2, 38, { nodesPerMonth: 25, storagePerMonth: 15 })] },
    { ...w('ops', 20, 20), unusedVolumes: 0, unusedVolumesPerMonth: 0, workloads: [w('metrics', 20, 20)] },
  ],
  freeRoom: [{ nodePool: 'general', nodes: 3, costPerMonth: 55, poolPerMonth: 180 }],
};
const names = () => within(screen.getByRole('list', { name: 'Workloads by cost' })).getAllByRole('listitem').map((li) => li.querySelector('p').textContent);

describe('CostsPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/cluster/costs'));
  afterEach(() => vi.clearAllMocks());

  test('the month, what it pays for and who holds it', async () => {
    axios.get.mockResolvedValue({ data });
    render(<CostsPage />);
    expect(await screen.findByText("$200.00 a month at today's size")).toBeInTheDocument();
    expect(screen.getByText(/Of every \$100, \$25 pays for what is really used/)).toBeInTheDocument();
    const bill = screen.getByRole('list', { name: 'What the month pays for' });
    expect(within(bill).getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'Really used$50.0025%', 'Requested, not used$90.0045%', 'Free room on nodes$55.0028%', 'Volumes no pod uses$5.003%',
    ]);
    expect(screen.getByRole('button', { name: 'shop, $105.00 a month, 29% really used' })).toBeInTheDocument();
    expect(screen.getByRole('img', { name: 'Free room, general, $55.00 a month' })).toHaveTextContent('general$55.00 free');
    expect(names()).toEqual(['web', 'metrics', 'orders-db']);
    expect(screen.getByText(/For 1 node the hourly price is an estimate too/)).toBeInTheDocument();
  });

  test('says when volumes have no price, and what it really ran at', async () => {
    axios.get.mockResolvedValue({ data: { ...data, storagePerMonth: 0, unpricedVolumes: 3, recorded: { from: '2030-01-01', to: '2030-01-07', days: 7, costPerMonth: 180 } } });
    render(<CostsPage />);
    expect(await screen.findByText(/is for 3 nodes\. 3 volumes are not in it, without a known price/)).toBeInTheDocument();
    expect(screen.queryByText(/for volumes\./)).not.toBeInTheDocument();
    expect(screen.getByText(/It really ran at \$180\.00 a month from Jan 1 to Jan 7/)).toBeInTheDocument();
  });

  test('right-sized: a note, and an order that is only there with it', async () => {
    const fits = { loading: false, days: 3, nodes: 3, spareNow: { nodes: 0, costPerMonth: 0 }, spareAfter: { nodes: 1, costPerMonth: 50 }, workloads: [{ namespace: 'shop', name: 'orders-db', roomPerMonth: 12 }, { namespace: 'shop', name: 'web', roomPerMonth: 3 }] };
    axios.get.mockImplementation((url) => Promise.resolve({ data: url.endsWith('/requests') ? fits : { ...data, gpu: { nodes: 1, gpus: 2, costPerMonth: 10, measuredNodes: 0 } } }));
    render(<CostsPage />);
    expect(await screen.findByText(/GPU nodes are not in it/)).toBeInTheDocument();
    expect(screen.getByText('Right-sized, 1 node could go: about $50.00 less a month')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Most to free' }));
    expect(names()).toEqual(['orders-db', 'web']);
    expect(screen.getByText('$12.00 to free')).toBeInTheDocument();
  });

  test('without suggestions there is no such order', async () => {
    axios.get.mockImplementation((url) => (url.endsWith('/requests') ? Promise.reject(new Error('404')) : Promise.resolve({ data })));
    window.history.replaceState(null, '', '/cluster/costs?sort=room');
    render(<CostsPage />);
    expect(await screen.findByRole('button', { name: 'Costs the most' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByRole('button', { name: 'Most to free' })).not.toBeInTheDocument();
  });

  test('the footprint of who holds it, when there is an estimate', async () => {
    const c = (namespace, name, used, idle) => ({ namespace, name, kgPerMonth: used + idle, usedKgPerMonth: used, idleKgPerMonth: idle, gpuIdleKgPerMonth: 0, unmeasuredKgPerMonth: 0 });
    const footprint = { enabled: true, nodes: 3, notEstimated: 1, kgPerMonth: 10, usedKgPerMonth: 3, idleKgPerMonth: 5, gpuIdleKgPerMonth: 0, unmeasuredKgPerMonth: 0, freeKgPerMonth: 2, unsplitKgPerMonth: 0, workloads: [c('shop', 'web', 1, 4), c('shop', 'orders-db', 2, 1)] };
    axios.get.mockImplementation((url) => (url.endsWith('/footprint/workloads') ? Promise.resolve({ data: footprint }) : Promise.resolve({ data })));
    const user = userEvent.setup();
    render(<CostsPage />);
    await user.click(await screen.findByRole('button', { name: 'Footprint' }));
    expect(screen.getByRole('img', { name: /^Free room on nodes, ≈ 2/ })).toBeInTheDocument();
    expect(screen.getByText(/1 of the 3 nodes left out/)).toBeInTheDocument();
    // shop is 80% of it, so its workloads are on the map already.
    expect(screen.getByRole('button', { name: /^web in shop, ≈ 5/ })).toBeInTheDocument();
    expect(screen.getByText(/is 80% of this map, ≈ 8.* a month, so it is split into its workloads/)).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^orders-db in shop, / }));
    expect(screen.getByText(/^shop: ≈ 8.*CO₂e a month/)).toBeInTheDocument();
    expect(screen.getByRole('img', { name: /^web, ≈ 5/ })).toBeInTheDocument();
    // A namespace without a footprint shows its cost.
    await user.click(screen.getByRole('button', { name: 'All namespaces' }));
    await user.click(screen.getByRole('button', { name: 'Cost' }));
    await user.click(screen.getByRole('button', { name: /^ops, / }));
    expect(screen.queryByRole('button', { name: 'Footprint' })).not.toBeInTheDocument();
  });

  test('small boxes are one, which opens', async () => {
    const many = Array.from({ length: 60 }, (_, i) => ({ ...w(`team-${i}`, 1, 100 - i), unusedVolumes: 0, unusedVolumesPerMonth: 0, workloads: [] }));
    axios.get.mockImplementation((url) => (url.endsWith('/costs') ? Promise.resolve({ data: { ...data, namespaces: many } }) : Promise.reject(new Error('404'))));
    const user = userEvent.setup();
    render(<CostsPage />);
    const rest = await screen.findByRole('button', { name: /smaller ones, / });
    expect(screen.queryByRole('button', { name: /^team-59, / })).not.toBeInTheDocument();
    await user.click(rest);
    expect(screen.getByRole('button', { name: /^team-59, / })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^team-0, / })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Larger ones' }));
    expect(screen.getByRole('button', { name: /^team-0, / })).toBeInTheDocument();
  });

  test('opens a namespace, and goes back', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    const onOpenPath = vi.fn();
    render(<CostsPage onOpenPath={onOpenPath} />);
    await user.click(await screen.findByRole('button', { name: /^shop, / }));
    expect(screen.getByText('shop: $105.00 a month')).toBeInTheDocument();
    expect(window.location.search).toBe('?namespace=shop');
    expect(screen.getByRole('img', { name: 'web, $60.00 a month, 47% really used' })).toBeInTheDocument();
    expect(names()).toEqual(['web', 'orders-db']);
    await user.click(screen.getByRole('link', { name: 'See them' }));
    expect(onOpenPath).toHaveBeenCalledWith('/cluster/storage?show=unused&find=shop');
    await user.click(screen.getByRole('button', { name: 'All namespaces' }));
    await user.click(screen.getByRole('button', { name: 'ops' }));
    expect(names()).toEqual(['metrics']);
  });

  test('orders by what is not used and finds a workload', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    render(<CostsPage />);
    await user.click(await screen.findByRole('button', { name: 'Most requested and not used' }));
    expect(names()).toEqual(['orders-db', 'web', 'metrics']);
    await user.type(screen.getByRole('searchbox'), 'zzz');
    expect(screen.getByText('No workload matches.')).toBeInTheDocument();
  });

  test('says which nodes are there for one workload', async () => {
    const [first, ...rest] = data.namespaces;
    const keeps = { ...first, workloads: first.workloads.map((x, i) => (i === 0 ? { ...x, keeps: { nodes: 1, costPerMonth: 57 } } : x)) };
    axios.get.mockResolvedValue({ data: { ...data, namespaces: [keeps, ...rest] } });
    render(<CostsPage />);
    expect(await screen.findByText('Keeps a node: without it, $57.00 less a month')).toBeInTheDocument();
  });

  test('does not claim a share without measurements', async () => {
    const plain = (c) => ({ ...c, usedPerMonth: 0, idlePerMonth: 0, unmeasuredPerMonth: c.costPerMonth });
    const bare = { ...data, usedPerMonth: 0, idlePerMonth: 0, unmeasuredPerMonth: 140, usageWindow: undefined, notes: ['It needs Prometheus.'], namespaces: data.namespaces.map((n) => ({ ...plain(n), workloads: n.workloads.map(plain) })) };
    axios.get.mockResolvedValue({ data: bare });
    render(<CostsPage />);
    expect(await screen.findByText('It needs Prometheus.')).toBeInTheDocument();
    expect(screen.queryByText(/Of every/)).not.toBeInTheDocument();
    expect(screen.getAllByText('use not measured')).toHaveLength(3);
  });

  test('who held it on the recorded days comes first when now is far from them', async () => {
    const holders = [{ kind: 'workload', namespace: 'llm', name: 'big', costPerMonth: 700 }, { kind: 'free', costPerMonth: 200 }, { kind: 'workload', namespace: 'shop', name: 'web', costPerMonth: 60 }, { kind: 'volumes', namespace: 'shop', costPerMonth: 5 }, { kind: 'unsplit', costPerMonth: 35 }];
    const recorded = { from: '2030-01-01', to: '2030-01-07', days: 7, costPerMonth: 1000, holders };
    axios.get.mockResolvedValue({ data: { ...data, recorded } });
    const { unmount } = render(<CostsPage />);
    expect(await screen.findByText('$1,000 a month, as it ran from Jan 1 to Jan 7')).toBeInTheDocument();
    expect(screen.getByText(/If the nodes of now ran all month, it would be \$200\.00\./)).toBeInTheDocument();
    const map = await screen.findByRole('group', { name: 'What the boxes show' });
    expect(within(map).getByRole('button', { name: 'Jan 1 to Jan 7' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByText(/What the cluster really ran at, \$1,000 a month/)).toBeInTheDocument();
    expect(screen.getByRole('img', { name: 'Free room, nodes without a NodePool, $200.00 a month' })).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'llm, $700.00 a month' })); // gone now
    expect(screen.getByText('llm: $700.00 a month')).toBeInTheDocument();
    expect(screen.getByRole('img', { name: 'big, $700.00 a month' })).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'All namespaces' }));
    await userEvent.click(screen.getByRole('button', { name: 'Now' }));
    expect(screen.getByRole('button', { name: 'shop, $105.00 a month, 29% really used' })).toBeInTheDocument();
    unmount();
    window.history.replaceState(null, '', '/cluster/costs');
    axios.get.mockResolvedValue({ data: { ...data, recorded: { ...recorded, costPerMonth: 220 } } });
    render(<CostsPage />);
    expect(await screen.findByRole('button', { name: 'Now' })).toHaveAttribute('aria-pressed', 'true');
  });

  test('shows GPUs that did nothing apart', async () => {
    const llm = w('llm', 10, 0, { gpuIdlePerMonth: 990, costPerMonth: 1000, nodesPerMonth: 1000, gpuNodesPerMonth: 1000 });
    axios.get.mockResolvedValue({ data: { ...data, costPerMonth: 1200, usedPerMonth: 60, gpuIdlePerMonth: 990, namespaces: [...data.namespaces, { ...llm, name: 'models', unusedVolumes: 0, unusedVolumesPerMonth: 0, workloads: [llm] }] } });
    render(<CostsPage />);
    expect(await screen.findByText('GPUs held, doing nothing')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^models, .*1% really used, 99% for GPUs that did nothing$/ })).toBeInTheDocument();
    expect(screen.getByText('$990.00 not used')).toBeInTheDocument();
    expect(screen.getByText(/GPU use is that of its node/)).toBeInTheDocument();
    expect(screen.getByText(/Of every \$100, \$5 pays/)).toBeInTheDocument();
  });

  test('says when there is no price, and when it fails', async () => {
    axios.get.mockResolvedValueOnce({ data: { ...data, costPerMonth: 0, notes: ['3 nodes have no known price and are left out.'] } });
    const { unmount } = render(<CostsPage />);
    expect(await screen.findByText('3 nodes have no known price and are left out.')).toBeInTheDocument();
    unmount();
    axios.get.mockRejectedValueOnce(new Error('no answer'));
    render(<CostsPage />);
    expect(await screen.findByText('no answer')).toBeInTheDocument();
  });

  test('load balancers, of the cluster and of a namespace', async () => {
    const gateway = { ...w('gateway', 1, 1), unusedVolumes: 0, unusedVolumesPerMonth: 0, loadBalancers: 1, loadBalancersPerMonth: 18, workloads: [] };
    axios.get.mockResolvedValue({ data: {
      ...data, costPerMonth: data.costPerMonth + 18, loadBalancersPerMonth: 18, namespaces: [...data.namespaces, gateway],
      loadBalancers: [{ namespace: 'gateway', name: 'public', type: 'network', sharedBy: 1, costPerMonth: 18 }],
    } });
    render(<CostsPage />);
    expect(await screen.findByText(/and \$18.00 for load balancers/)).toBeInTheDocument();
    expect(within(screen.getByRole('list', { name: 'Load balancers' })).getByRole('listitem')).toHaveTextContent('gateway/public Network Load Balancer$18.00');
  });

  test('what the network costs, and its limits', async () => {
    axios.get.mockResolvedValue({ data: {
      ...data, costPerMonth: data.costPerMonth + 11, internetPerMonth: 11,
      network: {
        gbPerDay: 14, zones: 3, zonesAtMostPerMonth: 8, exposedAtMostPerMonth: 0, prices: { internet: 0.09, zone: 0.01 },
        receivers: [{ namespace: 'scan', name: 'pods that are gone', gbPerDay: 30 }], outsideGBPerDay: 25, outsideNATPerMonth: 36, missedHours: 2,
        senders: Array.from({ length: 10 }, (_, i) => ({ namespace: 'shop', name: `web-${i}`, gbPerDay: 1.4 })),
        routes: [{ namespace: 'shop', name: 'public', gbPerDay: 4, costPerMonth: 11 }],
      },
    } });
    render(<CostsPage />);
    expect(await screen.findByText('Network: $11.00 a month to the internet')).toBeInTheDocument();
    expect(within(screen.getByRole('list', { name: 'Routes that answer the internet' })).getByRole('listitem')).toHaveTextContent('public shop4 GB a day, $11.00 a month');
    expect(within(screen.getByRole('list', { name: 'Received the most' })).getByRole('listitem')).toHaveTextContent('pods that are gone scan30 GB a day');
    expect(screen.getByText('At least 25 GB a day came from outside the cluster')).toBeInTheDocument();
    expect(screen.getByText(/^2 of the 24 hours could not be read yet/)).toBeInTheDocument();
    const sent = screen.getByRole('list', { name: 'Sent the most' });
    expect(within(sent).getAllByRole('listitem')).toHaveLength(8);
    await userEvent.click(screen.getByRole('button', { name: 'Show all 10' }));
    expect(within(sent).getAllByRole('listitem')).toHaveLength(10);
    expect(screen.getByText(/between the 3 zones it would be \$8.00 a month: a limit/)).toBeInTheDocument();
  });
});
