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
    expect(await screen.findByText('$200.00 a month, nodes and volumes')).toBeInTheDocument();
    expect(screen.getByText(/Of every \$100, \$25 pays for what is really used/)).toBeInTheDocument();
    expect(within(screen.getByRole('list', { name: 'What the month pays for' })).getAllByRole('listitem')).toHaveLength(3);
    const idle = within(screen.getByRole('list', { name: 'Most requested and not used' })).getAllByRole('listitem');
    expect(idle.map((li) => li.textContent)).toEqual(['shop/orders-db$38.00 of $40.00', 'shop/web$32.00 of $60.00', 'ops/metrics$19.00 of $29.00']);

    await userEvent.click(screen.getByRole('link', { name: 'ops/metrics' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/cluster/costs?namespace=ops&sort=idle');
    await userEvent.click(screen.getByRole('link', { name: 'See who holds it' }));
    expect(onOpenPath).toHaveBeenLastCalledWith('/cluster/costs');
  });

  test('without measurements it claims no share', async () => {
    axios.get.mockResolvedValue({ data: { ...data, storagePerMonth: 0, usedPerMonth: 0, idlePerMonth: 0, unmeasuredPerMonth: 140, namespaces: [], notes: ['It needs Prometheus.'] } });
    render(<CostSummary onOpenPath={() => {}} />);
    expect(await screen.findByText('It needs Prometheus.')).toBeInTheDocument();
    expect(screen.getByText('$200.00 a month, nodes only')).toBeInTheDocument();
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
