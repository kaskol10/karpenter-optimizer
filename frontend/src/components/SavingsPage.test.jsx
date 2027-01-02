import React from 'react';
import { afterEach, describe, expect, test, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import axios from 'axios';
import SavingsPage from './SavingsPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const data = {
  currency: 'USD', costPerMonth: 1000, pending: [], missing: [],
  savings: [
    { kind: 'quiet-gpu', title: 'The GPUs of node gpu-1 worked 2% of the last 24 hours', perMonth: 700, upTo: true, how: 'Share the GPUs.', mind: ['This is one day.'], action: 'See who holds them', path: '/cluster/costs?sort=idle' },
    { kind: 'unused-volumes', title: '3 volumes no pod uses', perMonth: 4, how: 'Delete them.', mind: [], action: 'See the volumes', path: '/cluster/storage?show=unused' },
  ],
};

describe('SavingsPage', () => {
  afterEach(() => vi.clearAllMocks());

  test('one list, what each is worth, and where to act', async () => {
    axios.get.mockResolvedValue({ data });
    const onOpenPath = vi.fn();
    render(<SavingsPage onOpenPath={onOpenPath} />);
    expect(await screen.findByText('2 ways to pay less')).toBeInTheDocument();
    expect(screen.getByText(/Do not add them up/)).toBeInTheDocument();
    const [gpu, volumes] = within(screen.getByRole('list', { name: 'Savings' })).getAllByRole('listitem');
    expect(gpu).toHaveTextContent('up to $700.0070% of the cost');
    expect(gpu).toHaveTextContent('This is one day.');
    expect(volumes).toHaveTextContent('$4.00<1% of the cost');
    expect(volumes).not.toHaveTextContent('up to');
    fireEvent.click(within(volumes).getByRole('link', { name: 'See the volumes' }));
    expect(onOpenPath).toHaveBeenCalledWith('/cluster/storage?show=unused');
  });

  test('what may not be paid at all is no share of the cost', async () => {
    const downloads = { kind: 'downloads', title: 'Pods received 300 GB', perMonth: 300, upTo: true, onlyIf: 'if it came through a NAT gateway', how: 'Stop it.', mind: [], action: 'See who', path: '/cluster/costs' };
    axios.get.mockResolvedValue({ data: { ...data, savings: [downloads] } });
    render(<SavingsPage />);
    const row = within(await screen.findByRole('list', { name: 'Savings' })).getByRole('listitem');
    expect(row).toHaveTextContent('up to $300.00if it came through a NAT gateway');
    expect(row).not.toHaveTextContent('of the cost');
  });

  test('shares are of what it really ran at when now is far from that', async () => {
    axios.get.mockResolvedValue({ data: { ...data, recorded: { from: '2030-01-01', to: '2030-01-07', days: 7, costPerMonth: 7000 } } });
    render(<SavingsPage />);
    expect(await screen.findByText(/The cluster ran at \$7,000 a month from Jan 1 to Jan 7/)).toBeInTheDocument();
    expect(screen.getByText('10% of the cost')).toBeInTheDocument();
  });

  test('a saving on GPUs is a share of the cost at the same hours', async () => {
    axios.get.mockResolvedValue({ data: { ...data, paceCostPerMonth: 750, recorded: { from: '2030-01-01', to: '2030-01-03', days: 3, costPerMonth: 600 } } });
    render(<SavingsPage />);
    expect(await screen.findByText(/The cluster costs about \$750.00 a month with its GPU nodes at the hours they ran in the last 7 days\. What each one/)).toBeInTheDocument();
    expect(screen.getByText('93% of the cost')).toBeInTheDocument();
  });

  test('says what is still coming, what is missing, and when there is nothing', async () => {
    axios.get.mockResolvedValue({ data: { ...data, savings: [data.savings[1]], pending: ['cheaper nodes'], missing: ['requests that fit'] } });
    const { unmount } = render(<SavingsPage />);
    expect(await screen.findByText('1 way to pay less')).toBeInTheDocument();
    expect(screen.getByText('Still being worked out: cheaper nodes.')).toBeInTheDocument();
    expect(screen.getByText('Could not be worked out: requests that fit.')).toBeInTheDocument();
    expect(screen.queryByText(/Do not add them up/)).not.toBeInTheDocument();
    unmount();
    axios.get.mockResolvedValue({ data: { ...data, savings: [] } });
    const none = render(<SavingsPage />);
    expect(await screen.findByText('No saving found')).toBeInTheDocument();
    none.unmount();
    axios.get.mockResolvedValue({ data: { ...data, savings: [], pending: ['cheaper nodes'] } });
    render(<SavingsPage />);
    expect(await screen.findByText('Looking for savings')).toBeInTheDocument();
  });

  test('says when it fails', async () => {
    axios.get.mockRejectedValue(new Error('no answer'));
    render(<SavingsPage />);
    expect(await screen.findByText('no answer')).toBeInTheDocument();
  });
});
