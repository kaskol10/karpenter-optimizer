import { afterEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen } from '@testing-library/react';
import axios from 'axios';
import { ClusterFacts } from './ClusterFacts';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));
vi.mock('./Sparkline', () => ({ default: () => <i>trend</i> }));

const summary = {
  totalNodes: 14, spotNodes: 12, onDemandNodes: 2, totalPods: 300, cpuUsed: 20, cpuAllocatable: 50, cpuPercent: 40,
  memoryUsed: 60, memoryAllocatable: 110, memoryPercent: 54.5, estimatedCost: 1, pricingSource: 'spot-market',
};
const serve = (s, points = []) => axios.get.mockImplementation((url) => Promise.resolve({ data: url.endsWith('/history') ? { points } : { summary: s } }));

describe('ClusterFacts', () => {
  afterEach(() => vi.clearAllMocks());

  test('CPU and memory are called requested, and the cost says its source', async () => {
    serve(summary);
    render(<ClusterFacts />);
    expect(await screen.findByText('CPU requested')).toBeInTheDocument();
    expect(screen.getByText('Memory requested')).toBeInTheDocument();
    expect(screen.getByText('$1.00/h')).toBeInTheDocument();
    expect(screen.getByText('$730.00 a month')).toBeInTheDocument();
    expect(screen.getByText('Spot market price')).toBeInTheDocument();
    expect(screen.getByText('12 Spot, 2 on-demand, 300 pods')).toBeInTheDocument();
    expect(screen.queryByText(/GPU/)).not.toBeInTheDocument();
  });

  test('unpriced nodes and shared GPUs', async () => {
    serve({ ...summary, estimatedCost: undefined, gpu: { total: 2, allocated: 2, free: 0, hamiDetected: true, memoryTotalMiB: 163840, memoryAllocatedMiB: 81920, podsWithGPU: 3 } });
    render(<ClusterFacts />);
    expect(await screen.findByText('n/a')).toBeInTheDocument();
    expect(screen.getByText('GPU memory requested')).toBeInTheDocument();
    expect(screen.getByText('80 of 160 GiB, 3 pods')).toBeInTheDocument();
  });

  test('trends show once there are two points', async () => {
    const p = { cpuUsed: 1, cpuAllocatable: 2, memoryUsed: 1, memoryAllocatable: 2, costPerHour: 1 };
    serve(summary, [{ t: 1, ...p }, { t: 2, ...p }]);
    render(<ClusterFacts />);
    expect(await screen.findAllByText('trend')).toHaveLength(3);
  });

  test('says when the cluster cannot be read', async () => {
    axios.get.mockRejectedValue(new Error('boom'));
    render(<ClusterFacts />);
    expect(await screen.findByRole('alert')).toHaveTextContent('boom');
  });
});
