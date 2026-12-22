import React from 'react';
import { describe, test, expect, vi, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import axios from 'axios';
import FootprintCard from './FootprintCard';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

describe('FootprintCard', () => {
  afterEach(() => vi.clearAllMocks());

  test('renders nothing when no provider is configured', async () => {
    axios.get.mockResolvedValue({ data: { enabled: false, byDay: [], byCategory: [], bySku: [] } });
    const { container } = render(<FootprintCard />);
    await waitFor(() => expect(axios.get).toHaveBeenCalled());
    expect(container).toBeEmptyDOMElement();
  });

  test('shows the totals, who reported them and the split', async () => {
    axios.get.mockResolvedValue({
      data: {
        enabled: true, provider: 'scaleway', from: '2026-03-01', to: '2026-03-15', firstDay: '2026-01-01', lastDay: '2026-03-14',
        totals: { kgCO2e: 40.4, m3Water: 0.031 },
        byDay: [{ day: '2026-03-13', kgCO2e: 1.2, m3Water: 0.001 }, { day: '2026-03-14', kgCO2e: 1.3, m3Water: 0.001 }],
        byCategory: [{ name: 'block_storage', kgCO2e: 26.8, m3Water: 0.015 }, { name: 'instances', kgCO2e: 13.6, m3Water: 0.016 }],
        bySku: [{ name: '/instance/server/gpu_large/zone-2', category: 'instances', kgCO2e: 10.7, m3Water: 0.0155 }],
      },
    });
    render(<FootprintCard />);
    expect(await screen.findByText('Provider footprint')).toBeInTheDocument();
    expect(screen.getByText(/as reported by Scaleway/)).toBeInTheDocument();
    expect(screen.getByText('40.4 kg')).toBeInTheDocument();
    expect(screen.getByText('31.0 L')).toBeInTheDocument();
    expect(screen.getAllByText('Block storage').length).toBeGreaterThan(0); // the bubble and its row
    expect(screen.getByText(/26\.8 kg · 66%/)).toBeInTheDocument();
    expect(screen.getByText('/instance/server/gpu_large/zone-2')).toBeInTheDocument();
    expect(screen.getByText('2026-03-14')).toBeInTheDocument();
  });

  test('splits the GPU footprint between models, with idle capacity apart', async () => {
    axios.get.mockResolvedValue({
      data: {
        enabled: true, provider: 'scaleway', from: '2026-03-01', to: '2026-03-15', lastDay: '2026-03-14',
        totals: { kgCO2e: 20, m3Water: 0.02 },
        byDay: [{ day: '2026-03-14', kgCO2e: 20, m3Water: 0.02 }],
        byCategory: [{ name: 'instances', kgCO2e: 20, m3Water: 0.02 }],
        bySku: [{ name: '/instance/server/gpu_large/zone-2', category: 'instances', kgCO2e: 10, m3Water: 0.01 }],
        gpuModels: {
          total: { kgCO2e: 10, m3Water: 0.01 },
          byModel: [{ model: 'org/chat-model', kgCO2e: 7.5, m3Water: 0.0075, gpuShare: 0.75 }],
          idle: { kgCO2e: 2.5, m3Water: 0.0025 },
          unattributed: { kgCO2e: 0, m3Water: 0 },
          firstDay: '2026-03-10',
          skus: ['/instance/server/gpu_large/zone-2'],
        },
      },
    });
    render(<FootprintCard />);
    expect(await screen.findByText('GPU footprint per model')).toBeInTheDocument();
    expect(screen.getByText('org/chat-model')).toBeInTheDocument();
    expect(screen.getByText('Idle GPU capacity')).toBeInTheDocument();
    expect(screen.queryByText('Before placement was recorded')).not.toBeInTheDocument();
    expect(screen.getByText('7.50 kg')).toBeInTheDocument();
    expect(screen.getByText(/Scaleway does not report per model/)).toBeInTheDocument();
    expect(screen.getByText(/Placement is recorded since 2026-03-10/)).toBeInTheDocument();
  });

  test('says so when the last read of the provider failed', async () => {
    axios.get.mockResolvedValue({
      data: { enabled: true, provider: 'scaleway', from: '2026-03-01', to: '2026-03-15', error: 'footprint: scaleway: HTTP 403', totals: { kgCO2e: 0, m3Water: 0 }, byDay: [], byCategory: [], bySku: [] },
    });
    render(<FootprintCard />);
    expect(await screen.findByText(/Last read of Scaleway failed: footprint: scaleway: HTTP 403/)).toBeInTheDocument();
    expect(screen.getByText(/has reported nothing for this period yet/)).toBeInTheDocument();
  });
});
