import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import WorkloadsPage from './WorkloadsPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const w = (name, type, cost, extra = {}) => ({
  name, type, pods: 2, measuredPods: 2, costPerMonth: cost, cpuRequested: 2, measuredCpuRequested: 2, cpuUsed: 1.5, memoryRequested: 4, measuredMemoryRequested: 4, memoryUsed: 3, ...extra,
});
const data = {
  currency: 'USD', notes: [], pricesLoading: false, costPerMonth: 100, usageSource: 'prometheus', usageWindow: 'p95 over 24h',
  namespaces: [
    { name: 'shop', workloads: [w('web', 'deployment', 30, { cpuUsed: 3 }), w('db', 'pod', 20, { cpuUsed: 0.2, volumes: 2, volumeGiB: 100, measuredVolumeGiB: 100, volumeUsedGiB: 10, unpriced: 1 })] },
    { name: 'ops', workloads: [w('agent', 'daemonset', 0, { measuredPods: 0, unpriced: 2 })] },
  ],
};
const items = () => within(screen.getByRole('list', { name: 'Workloads' })).getAllByRole('listitem');

describe('WorkloadsPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/cluster/workloads'));
  afterEach(() => vi.clearAllMocks());

  test('what a workload really cost, when that is far from now', async () => {
    const holders = [{ kind: 'free', costPerMonth: 60 }, { kind: 'workload', namespace: 'shop', name: 'db', costPerMonth: 900 }, { kind: 'workload', namespace: 'shop', name: 'web', costPerMonth: 31 }];
    axios.get.mockResolvedValue({ data: { ...data, recorded: { from: '2030-01-01', to: '2030-01-01', days: 1, costPerMonth: 1000, holders } } });
    render(<WorkloadsPage />);
    expect(await screen.findByText('3 workloads, 6 pods, $931.00 a month, as they ran on Jan 1')).toBeInTheDocument();
    expect(screen.getByText(/The cluster ran at \$1,000 a month in all/)).toBeInTheDocument();
    expect(screen.getByText(/prices of those days/)).toBeInTheDocument();
    const [db, web] = items(); // now web costs more
    expect(db).toHaveTextContent('$900.00');
    expect(db).toHaveTextContent('$20.00 now');
    expect(web).toHaveTextContent('$31.00');
    expect(web).not.toHaveTextContent('now');
  });

  test('one that was not there on the recorded days', async () => {
    const holders = [{ kind: 'workload', namespace: 'shop', name: 'db', costPerMonth: 900 }];
    axios.get.mockResolvedValue({ data: { ...data, recorded: { from: '2030-01-01', to: '2030-01-01', days: 1, costPerMonth: 1000, holders } } });
    render(<WorkloadsPage />);
    expect(await screen.findByText(/as they ran on Jan 1/)).toBeInTheDocument();
    const web = items().find((i) => i.textContent.startsWith('web'));
    expect(web).toHaveTextContent('Not there then');
    expect(web).toHaveTextContent('$30.00 now');
    expect(items().find((i) => i.textContent.startsWith('agent'))).toHaveTextContent('No price');
  });

  test('each workload: use of what it requests, cost and where to go', async () => {
    axios.get.mockResolvedValue({ data });
    const onOpenPath = vi.fn();
    render(<WorkloadsPage onOpenPath={onOpenPath} />);
    expect(await screen.findByText('3 workloads, 6 pods, $50.00 a month')).toBeInTheDocument();
    const [web, db, agent] = items();
    expect(web).toHaveTextContent('3 of 2 cores');
    expect(web).toHaveTextContent('More than requested');
    expect(db).toHaveTextContent('10 of 100 GiB');
    expect(db).toHaveTextContent('part has no price');
    expect(agent).toHaveTextContent('2 cores, use not measured');
    expect(agent).toHaveTextContent('No price');
    expect(screen.getByText(/The cluster costs \$100.00 in all/)).toBeInTheDocument();

    await userEvent.click(within(web).getByRole('link', { name: 'What it could request' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/optimize/requests?show=raise&find=shop%2Fweb');
    await userEvent.click(within(db).getByRole('link', { name: 'Its 2 volumes' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/cluster/storage?find=db');
    expect(within(db).getByRole('link', { name: 'What it could request' })).toHaveAttribute('href', '/optimize/requests?find=shop%2Fdb');
  });

  test('filters change the totals too', async () => {
    axios.get.mockResolvedValue({ data });
    render(<WorkloadsPage />);
    await userEvent.click(await screen.findByRole('button', { name: 'Other' }));
    expect(items()).toHaveLength(1);
    expect(screen.getByText('1 of 3 workloads, 2 pods, $20.00 a month')).toBeInTheDocument();
    await userEvent.type(screen.getByRole('searchbox'), 'zzz');
    expect(screen.getByText('No workload matches.')).toBeInTheDocument();
  });

  test('those without a pod on a node, and what their volumes cost', async () => {
    const stopped = (name) => w(name, '', 8, { pods: 0, measuredPods: 0, cpuRequested: 0, memoryRequested: 0, volumes: 1, volumeGiB: 60 });
    axios.get.mockResolvedValue({ data: { ...data, namespaces: [{ name: 'shop', workloads: [w('web', 'deployment', 30), stopped('model-a'), stopped('model-b')] }] } });
    render(<WorkloadsPage />);
    expect(await screen.findByText(/2 workloads have no pod on a node and still cost \$16.00 a month/)).toBeInTheDocument();
    expect(items()[1]).toHaveTextContent('No pod on a node');
    expect(items()[1]).not.toHaveTextContent('0 cores');
    await userEvent.click(screen.getByRole('button', { name: 'Show them' }));
    expect(window.location.search).toBe('?show=idle');
    expect(items()).toHaveLength(2);
    expect(screen.getByText(/ask before you delete one/)).toBeInTheDocument();
    expect(screen.getByRole('group', { name: 'Together' })).toHaveTextContent('No pod on a node');
    await userEvent.click(screen.getByRole('button', { name: 'No pod on a node 2' }));
    expect(items()).toHaveLength(3);
  });

  test('those that hardly get any traffic, from the savings', async () => {
    const quiet = { ...data, namespaces: [{ name: 'shop', workloads: [w('web', 'deployment', 30), w('tool', 'deployment', 5, { quiet: { days: 4, mbPerDay: 5.2 } }), w('spare', 'deployment', 4, { quiet: { days: 4, mbPerDay: 0 } })] }] };
    axios.get.mockResolvedValue({ data: quiet });
    window.history.replaceState(null, '', '/cluster/workloads?show=quiet');
    render(<WorkloadsPage />);
    expect(await screen.findByText('2 of 3 workloads, 4 pods, $9.00 a month')).toBeInTheDocument();
    expect(items()[0]).toHaveTextContent('Hardly any traffic: at most 6 MB a day in 4 days');
    expect(items()[1]).toHaveTextContent('under 1 MB a day');
    expect(screen.getByText(/ask who needs it before you stop it/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Hardly any traffic 2' }));
    expect(items()).toHaveLength(3);
    expect(items()[0]).not.toHaveTextContent('Hardly any traffic');
  });

  test('says which nodes are there for one workload', async () => {
    const keeps = { ...data, namespaces: [{ name: 'shop', workloads: [w('web', 'deployment', 30, { keeps: { nodes: 1, costPerMonth: 57 } }), w('db', 'pod', 20, { keeps: { nodes: 2, costPerMonth: 90 } }), w('api', 'deployment', 3)] }] };
    axios.get.mockResolvedValue({ data: keeps });
    render(<WorkloadsPage />);
    expect(await screen.findByText('Keeps a node: without it, $57.00 less a month')).toBeInTheDocument();
    expect(items()[1]).toHaveTextContent('Keeps 2 nodes: without it, $90.00 less a month');
    expect(items()[2]).not.toHaveTextContent('Keeps');
    expect(screen.getByText(/worked out from requests, by zone and architecture/)).toBeInTheDocument();
  });

  test('a long list is cut until asked for', async () => {
    const many = Array.from({ length: 30 }, (_, i) => w(`app-${i}`, 'deployment', 30 - i));
    axios.get.mockResolvedValue({ data: { ...data, namespaces: [{ name: 'shop', workloads: many }] } });
    render(<WorkloadsPage />);
    expect(await screen.findByText(/30 workloads, 60 pods/)).toBeInTheDocument();
    expect(items()).toHaveLength(25);
    await userEvent.click(screen.getByRole('button', { name: 'Show all 30' }));
    expect(items()).toHaveLength(30);
  });

  test('footprint: on each row, in the total and as an order', async () => {
    const footprint = { enabled: true, kgPerMonth: 3, nodes: 4, notEstimated: 1, workloads: [{ namespace: 'shop', name: 'web', kgPerMonth: 0.5 }, { namespace: 'shop', name: 'db', kgPerMonth: 1.5 }] };
    axios.get.mockImplementation((url) => Promise.resolve({ data: url.endsWith('/footprint/workloads') ? footprint : data }));
    window.history.replaceState(null, '', '/cluster/workloads?sort=footprint');
    render(<WorkloadsPage />);
    expect(await screen.findByText('3 workloads, 6 pods, $50.00 a month, ≈ 2.00 kg CO₂e')).toBeInTheDocument();
    const [first, second, third] = items();
    expect(first).toHaveTextContent('≈ 1.50 kg CO₂e');
    expect(second).toHaveTextContent('≈ 500 g CO₂e');
    expect(third).not.toHaveTextContent('CO₂e');
    expect(screen.getByText(/1 of 4 nodes have none yet/)).toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Order' })).toHaveTextContent('Largest footprint');
  });

  test('without an estimate a footprint link falls back to cost', async () => {
    axios.get.mockImplementation((url) => (url.endsWith('/footprint/workloads') ? Promise.reject(new Error('404')) : Promise.resolve({ data })));
    window.history.replaceState(null, '', '/cluster/workloads?sort=footprint');
    render(<WorkloadsPage />);
    expect(await screen.findByText('3 workloads, 6 pods, $50.00 a month')).toBeInTheDocument();
    expect(screen.getByRole('combobox', { name: 'Order' })).toHaveTextContent('Costs the most');
    expect(items()[0]).toHaveTextContent('web');
  });

  test('right-sized: what the bill would drop, and what each one gives back', async () => {
    const fits = { loading: false, days: 3, nodes: 3, spareNow: { nodes: 0, costPerMonth: 0 }, spareAfter: { nodes: 1, costPerMonth: 50 }, workloads: [{ namespace: 'shop', name: 'db', roomPerMonth: 12 }, { namespace: 'shop', name: 'web', roomPerMonth: 3 }] };
    axios.get.mockImplementation((url) => Promise.resolve({ data: url.endsWith('/requests') ? fits : data }));
    window.history.replaceState(null, '', '/cluster/workloads?sort=room');
    render(<WorkloadsPage />);
    expect(await screen.findByText('Right-sized, 1 node could go: about $50.00 less a month')).toBeInTheDocument();
    expect(screen.getByText(/3 whole days of use plus a margin; busier days would need more/)).toBeInTheDocument();
    expect(items()[0]).toHaveTextContent('$12.00 to free');
    expect(items()[2]).not.toHaveTextContent('to free');
    expect(screen.getByRole('combobox', { name: 'Order' })).toHaveTextContent('Most to free');
    await userEvent.type(screen.getByRole('searchbox'), '^web$');
    expect(screen.getByText(/these would give back room worth about \$3.00 a month/)).toBeInTheDocument();
    expect(screen.queryByText(/1 node could go/)).not.toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'What each one could request' })).toHaveAttribute('href', '/optimize/requests?find=%5Eweb%24');
  });

  test('says when nothing runs, and when it fails', async () => {
    axios.get.mockResolvedValueOnce({ data: { ...data, namespaces: [] } });
    const { unmount } = render(<WorkloadsPage />);
    expect(await screen.findByText('Nothing runs in this cluster')).toBeInTheDocument();
    unmount();
    axios.get.mockRejectedValueOnce(new Error('no answer'));
    render(<WorkloadsPage />);
    expect(await screen.findByText('no answer')).toBeInTheDocument();
  });
});
