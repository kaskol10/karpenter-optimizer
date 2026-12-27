import { afterEach, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import NodeHolds from './NodeHolds';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));
afterEach(() => vi.clearAllMocks());

const node = (name, why, holds = [], cost = 50, free = 20) => ({ name: `${name}.example.internal`, nodePool: 'web', instanceType: 'm6g.xlarge', capacityType: 'spot', why, holds, costPerMonth: cost, freePerMonth: free });

test('which nodes Karpenter cannot move, what holds them and what they cost', async () => {
  axios.get.mockResolvedValue({ data: { currency: 'USD', nodes: [
    node('n1', 'budget', [{ kind: 'budget', object: 'shop/db', covers: 1, message: 'Pdb' }]),
    node('n2', 'spot-off', [{ kind: 'spot-off', message: 'SpotToSpotConsolidation is disabled' }]),
  ] } });
  const onOpenPath = vi.fn();
  render(<NodeHolds onOpenPath={onOpenPath} />);
  expect(await screen.findByText('Karpenter cannot move 1 of its 2 nodes')).toBeInTheDocument();
  expect(screen.getByText(/They cost \$50\.00 of \$100\.00 a month, and \$20\.00 of that is free room/)).toBeInTheDocument();
  expect(within(screen.getByRole('list', { name: 'What holds n1' })).getByText('shop/db (for 1 pod)')).toBeInTheDocument();
  expect(screen.queryByText('SpotToSpotConsolidation is disabled')).not.toBeInTheDocument();
  await userEvent.setup().click(screen.getByRole('link', { name: 'n1' }));
  expect(onOpenPath).toHaveBeenCalledWith('/cluster/topology?node=n1.example.internal');
});

test('no held node and no price: no claim about money', async () => {
  axios.get.mockResolvedValue({ data: { currency: 'USD', nodes: Array.from({ length: 12 }, (_, i) => node(`n${i}`, 'fits', [], null, null)) } });
  render(<NodeHolds />);
  expect(await screen.findByText('Why each node stays')).toBeInTheDocument();
  expect(screen.queryByText(/\$/)).not.toBeInTheDocument();
  expect(screen.getAllByText('No price')).toHaveLength(10);
  await userEvent.setup().click(screen.getByRole('button', { name: 'Show all 12' }));
  expect(screen.getAllByText('No price')).toHaveLength(12);
});

test('nothing without Karpenter nodes, and says when it cannot be read', async () => {
  axios.get.mockResolvedValue({ data: { currency: 'USD', nodes: [] } });
  const { container, unmount } = render(<NodeHolds />);
  await waitFor(() => expect(container).toBeEmptyDOMElement());
  unmount();
  axios.get.mockRejectedValue(new Error('timeout'));
  render(<NodeHolds />);
  expect(await screen.findByText('Why nodes stay could not be read: timeout')).toBeInTheDocument();
});
