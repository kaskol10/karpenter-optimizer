import React from 'react';
import { describe, test, expect, vi, beforeAll, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import axios from 'axios';
import FootprintEstimateCard from './FootprintEstimateCard';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const impact = { kgCO2e: 3, kgManufacturing: 1, kgElectricity: 2, kWh: 9.5, m3Water: 0.00019, nodeHours: 48 };
const answer = {
  enabled: true, from: '2026-03-01', to: '2026-03-10', lifetimeYears: 6, measuredGpuHours: 0, assumedLoadHours: 12,
  totals: impact,
  byDay: [{ day: '2026-03-08', ...impact }],
  byInstanceType: [{ instanceType: 'm5.large', region: 'eu-west-1', ...impact }],
  regions: [{ region: 'eu-west-1', pue: 1.1, gramsPerKWh: 194.2, wue: 0.02 }],
  notEstimated: [{ instanceType: 'm5.large', region: 'us-east-1', reason: 'no_daily_grid_data', nodeHours: 24 }],
};

describe('FootprintEstimateCard', () => {
  beforeAll(() => {
    window.ResizeObserver = window.ResizeObserver || class { observe() {} unobserve() {} disconnect() {} };
  });
  afterEach(() => vi.clearAllMocks());

  test('says it is an estimate, how it was made and what it leaves out', async () => {
    axios.get.mockResolvedValue({ data: answer });
    const { container } = render(<FootprintEstimateCard />);
    await screen.findByText('Estimated footprint: AWS nodes');
    expect(axios.get.mock.calls[0][0]).toMatch(/\/api\/v1\/footprint\/estimate$/);
    const text = container.textContent;
    expect(text).toContain('Estimated by Karpenter Optimizer, not reported by AWS');
    expect(text).toContain('≈ 3.00 kg');
    expect(text).toContain('eu-west-1 194 g/kWh, PUE 1.10, 0.02 L/kWh');
    expect(text).toContain('9.5 kWh by the servers, 396 W on average');
    expect(text).toContain('≈ 0.19 L');
    expect(text).toContain('50% assumed for 12 h');
    expect(text).toContain('24 h of node time is not in this estimate');
    expect(text).toContain('m5.large in us-east-1, 24 h: no daily grid data for this region');
  });

  test('days without their own electricity mix are marked', async () => {
    axios.get.mockResolvedValue({ data: { ...answer, byDay: [...answer.byDay, { day: '2026-03-09', ...impact, provisional: true }] } });
    render(<FootprintEstimateCard />);
    expect(await screen.findByText('1 of them provisional')).toBeInTheDocument();
    expect(screen.getByText(/Faded days are provisional/)).toBeInTheDocument();
  });

  test('explains an empty period', async () => {
    axios.get.mockResolvedValue({ data: { ...answer, byDay: [], byInstanceType: [], regions: [], notEstimated: [] } });
    render(<FootprintEstimateCard />);
    expect(await screen.findByText(/No day estimated in this period yet/)).toBeTruthy();
  });

  test('renders nothing when it is not configured', async () => {
    axios.get.mockResolvedValue({ data: { enabled: false } });
    const { container } = render(<FootprintEstimateCard />);
    await waitFor(() => expect(axios.get).toHaveBeenCalled());
    expect(container.innerHTML).toBe('');
  });
});
