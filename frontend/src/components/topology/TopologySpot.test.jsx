import React from 'react';
import { describe, test, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import axios from 'axios';
import TopologyView from './TopologyView';
import { topologyNodes } from '../../test/fixtures';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const nodes = topologyNodes.map((n) =>
  n.capacityType === 'spot' ? { ...n, interruption: { band: 3, label: '15-20%' } } : n,
);
let topology;

describe('interruption rate', () => {
  beforeEach(() => {
    window.history.replaceState({}, '', '/');
    topology = { nodes, currency: 'USD', spotMarket: { source: 'spot.example', asOf: '2026-12-22T02:28:01Z', interruptionAsOf: '2026-12-18T23:38:55Z' } };
    axios.get.mockImplementation(() => Promise.resolve({ data: topology }));
  });

  test('the lens colours Spot nodes and names its source', async () => {
    render(<TopologyView />);
    fireEvent.click(await screen.findByRole('button', { name: 'Interruption rate' }));
    expect(screen.getByRole('button', { name: 'ip-10-0-4-12: 15–20%' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'ip-10-0-7-88: on-demand' })).toBeInTheDocument();
    expect(screen.getByText(/via spot\.example, 18 Dec/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'ip-10-0-4-12: 15–20%' }));
    expect(screen.getByText('15–20% interrupted last month')).toBeInTheDocument();
  });

  test('with prices but no usable rates the lens is not offered', async () => {
    topology = { nodes: topologyNodes, currency: 'USD', spotMarket: { source: 'spot.example', asOf: '2026-12-22T02:28:01Z' } };
    render(<TopologyView />);
    expect(await screen.findByRole('button', { name: 'Requests' })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Interruption rate' })).toBeNull();
  });

  test('without a Spot market the lens is not offered, and its URL falls back', async () => {
    window.history.replaceState({}, '', '/?lens=interruption');
    topology = { nodes: topologyNodes, currency: 'USD', spotMarket: null };
    render(<TopologyView />);
    expect(await screen.findByRole('button', { name: 'Requests' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.queryByRole('button', { name: 'Interruption rate' })).toBeNull();
  });
});
