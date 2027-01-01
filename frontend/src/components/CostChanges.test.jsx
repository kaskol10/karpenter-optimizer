import { afterEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import CostChanges from './CostChanges';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const history = {
  currency: 'USD', durable: true, otherChange: -2,
  days: [{ day: '2026-01-05', hours: 24, costPerMonth: 900 }, { day: '2026-01-06', hours: 24, costPerMonth: 1000 }, { day: '2026-01-07', hours: 12, costPerMonth: 1118 }],
  before: { from: '2026-01-06', to: '2026-01-06', days: 1, costPerMonth: 1000 },
  after: { from: '2026-01-07', to: '2026-01-07', days: 1, costPerMonth: 1118 },
  moves: [
    { kind: 'workload', namespace: 'shop', name: 'web', before: 100, after: 240, change: 140, unitsBefore: 4, unitsAfter: 9 },
    { kind: 'free', name: 'general', before: 80, after: 60, change: -20, unitsBefore: 5, unitsAfter: 5 },
  ],
};

describe('CostChanges', () => {
  afterEach(() => vi.clearAllMocks());

  test('says how much, when and what moved', async () => {
    axios.get.mockResolvedValue({ data: history });
    const open = vi.fn();
    render(<CostChanges onOpenNamespace={open} />);
    expect(await screen.findByText('What changed: up $118.00 a month (12%)')).toBeInTheDocument();
    const moves = within(screen.getByRole('list', { name: 'What moved the most' })).getAllByRole('listitem');
    expect(moves[0]).toHaveTextContent('web');
    expect(moves[0]).toHaveTextContent('4 to 9 pods on average');
    expect(moves[0]).toHaveTextContent('+$140.00$100.00 to $240.00');
    expect(moves[1]).toHaveTextContent('Free room, general');
    expect(moves[1]).toHaveTextContent('-$20.00');
    expect(screen.getByText('Everything else together: -$2.00 a month.')).toBeInTheDocument();
    expect(screen.getByRole('listitem', { name: 'Wed, Jan 7: $1,118 a month, 12 hours recorded' })).toBeInTheDocument();
    expect(screen.queryByText(/a restart loses it/)).not.toBeInTheDocument();
    await userEvent.setup().click(screen.getByRole('button', { name: 'shop' }));
    expect(open).toHaveBeenCalledWith('shop');
  });

  test('before there is anything to compare', async () => {
    axios.get.mockResolvedValue({ data: { currency: 'USD', durable: false, otherChange: 0, days: [], moves: [] } });
    render(<CostChanges onOpenNamespace={() => {}} />);
    expect(await screen.findByText('What changed')).toBeInTheDocument();
    expect(screen.getByText(/shows after two whole days/)).toBeInTheDocument();
    expect(screen.getByText(/a restart loses it/)).toBeInTheDocument();
  });

  test('says what is only another price', async () => {
    axios.get.mockResolvedValue({ data: { ...history, prices: [{ what: 'on-demand', type: 'big', before: 0.5, after: 1.25, units: 1, change: 547.5 }] } });
    render(<CostChanges onOpenNamespace={() => {}} />);
    expect(await screen.findByText('Because prices changed, not the cluster: +$547.50 a month')).toBeInTheDocument();
    expect(screen.getByText('big: $0.5000 to $1.25 an hour on average (+150%), +$547.50 a month')).toBeInTheDocument();
  });

  test('nothing moved, or not read', async () => {
    axios.get.mockResolvedValueOnce({ data: { ...history, moves: [], otherChange: 0, after: { ...history.after, costPerMonth: 1000 } } });
    const { unmount } = render(<CostChanges onOpenNamespace={() => {}} />);
    expect(await screen.findByText('What changed: the cost has not changed')).toBeInTheDocument();
    expect(screen.getByText(/Nothing moved by \$1.00/)).toBeInTheDocument();
    unmount();
    axios.get.mockRejectedValueOnce(new Error('no answer'));
    render(<CostChanges onOpenNamespace={() => {}} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('no answer');
  });
});
