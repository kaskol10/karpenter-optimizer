import { afterEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import { CostSummary } from './CostSummary';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const w = (name, used, idle) => ({ name, pods: 1, usedPerMonth: used, idlePerMonth: idle, unmeasuredPerMonth: 0, costPerMonth: used + idle });
const data = {
  currency: 'USD', notes: [], pricesLoading: false,
  costPerMonth: 200, storagePerMonth: 20, usedPerMonth: 50, idlePerMonth: 90, unmeasuredPerMonth: 0, freePerMonth: 60, unusedVolumesPerMonth: 0, unsplitPerMonth: 0,
  namespaces: [{ name: 'shop', workloads: [w('web', 28, 32), w('orders-db', 2, 38), w('cart', 10, 1)] }, { name: 'ops', workloads: [w('metrics', 10, 19)] }],
};

describe('CostSummary', () => {
  afterEach(() => vi.clearAllMocks());

  test('the month, what it pays for and what is not used most', async () => {
    axios.get.mockResolvedValue({ data });
    const onOpenPath = vi.fn();
    render(<CostSummary onOpenPath={onOpenPath} />);
    expect(await screen.findByText("$200.00 a month at today's size, nodes and volumes")).toBeInTheDocument();
    expect(screen.getByText(/Of every \$100, \$25 pays for what is really used/)).toBeInTheDocument();
    expect(within(screen.getByRole('list', { name: 'What the month pays for' })).getAllByRole('listitem')).toHaveLength(3);
    const idle = within(screen.getByRole('list', { name: 'Most requested and not used' })).getAllByRole('listitem');
    expect(idle.map((li) => li.textContent)).toEqual(['shop/orders-db$38.00 of $40.00', 'shop/web$32.00 of $60.00', 'ops/metrics$19.00 of $29.00']);

    await userEvent.click(screen.getByRole('link', { name: 'ops/metrics' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/cluster/costs?namespace=ops&sort=idle');
    await userEvent.click(screen.getByRole('link', { name: 'See who holds it' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/cluster/costs');
    await userEvent.click(screen.getByRole('link', { name: 'Ways to pay less' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/optimize/savings');
  });

  test('says what it really ran at when nodes come and go', async () => {
    axios.get.mockResolvedValue({ data: { ...data, recorded: { from: '2030-01-01', to: '2030-01-07', days: 7, costPerMonth: 180 } } });
    render(<CostSummary onOpenPath={() => {}} />);
    expect(await screen.findByText('It really ran at $180.00 a month from Jan 1 to Jan 7, with the nodes that came and went.')).toBeInTheDocument();
  });

  test('starts with the recorded days when now is far from them', async () => {
    const holders = [{ kind: 'workload', namespace: 'llm', name: 'big', costPerMonth: 700 }, { kind: 'free', costPerMonth: 300 }];
    axios.get.mockResolvedValue({ data: { ...data, recorded: { from: '2030-01-01', to: '2030-01-01', days: 1, costPerMonth: 1000, holders } } });
    render(<CostSummary onOpenPath={() => {}} />);
    expect(await screen.findByText('$1000.00 a month, as it ran on Jan 1, nodes and volumes')).toBeInTheDocument();
    expect(screen.getByText('With the nodes that came and went. That is less than a whole week.')).toBeInTheDocument();
    expect(screen.queryByText(/Of every/)).not.toBeInTheDocument(); // that is of now
    expect(within(screen.getByRole('list', { name: 'Held the most' })).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['llm/big$700.00']);
    expect(screen.getByText('If the nodes of now ran all month, it would be $200.00.')).toBeInTheDocument();
    expect(screen.getByRole('list', { name: 'Most requested and not used' })).toBeInTheDocument();
  });

  test('does not name the same workloads twice', async () => {
    const holders = data.namespaces.flatMap((n) => n.workloads.map((w) => ({ kind: 'workload', namespace: n.name, name: w.name, costPerMonth: 300 }))).slice(0, 3);
    const namespaces = data.namespaces.map((n) => ({ ...n, workloads: n.workloads.filter((w) => holders.some((h) => h.namespace === n.name && h.name === w.name)) }));
    axios.get.mockResolvedValue({ data: { ...data, namespaces, recorded: { from: '2030-01-01', to: '2030-01-07', days: 7, costPerMonth: 1000, holders } } });
    render(<CostSummary onOpenPath={() => {}} />);
    expect(await screen.findByRole('list', { name: 'Held the most' })).toBeInTheDocument();
    expect(screen.queryByText('Most requested and not used')).not.toBeInTheDocument();
  });

  test('without measurements it claims no share', async () => {
    axios.get.mockResolvedValue({ data: { ...data, storagePerMonth: 0, usedPerMonth: 0, idlePerMonth: 0, unmeasuredPerMonth: 140, namespaces: [], notes: ['It needs Prometheus.'] } });
    render(<CostSummary onOpenPath={() => {}} />);
    expect(await screen.findByText('It needs Prometheus.')).toBeInTheDocument();
    expect(screen.getByText("$200.00 a month at today's size, nodes only")).toBeInTheDocument();
    expect(screen.queryByText(/Of every/)).not.toBeInTheDocument();
    expect(screen.queryByText('Most requested and not used')).not.toBeInTheDocument();
  });

  test('stays away without prices, and says when it fails', async () => {
    axios.get.mockResolvedValueOnce({ data: { ...data, costPerMonth: 0 } });
    const { container, unmount } = render(<CostSummary onOpenPath={() => {}} />);
    await waitFor(() => expect(container).toBeEmptyDOMElement());
    unmount();
    axios.get.mockRejectedValueOnce(new Error('no answer'));
    render(<CostSummary onOpenPath={() => {}} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('no answer');
  });
});
