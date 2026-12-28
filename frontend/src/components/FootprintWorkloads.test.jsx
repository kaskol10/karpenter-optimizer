import React from 'react';
import { afterEach, describe, expect, test, vi } from 'vitest';
import { render, screen, waitFor, within } from '@testing-library/react';
import axios from 'axios';
import { FootprintWorkloads } from './FootprintWorkloads';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const split = (kg, used, unmeasured = 0) => ({ kgPerMonth: kg, usedKgPerMonth: used, idleKgPerMonth: kg - used - unmeasured, gpuIdleKgPerMonth: 0, unmeasuredKgPerMonth: unmeasured });
const data = {
  enabled: true, kgPerMonth: 20, usedKgPerMonth: 5, idleKgPerMonth: 8, gpuIdleKgPerMonth: 0, unmeasuredKgPerMonth: 1, freeKgPerMonth: 6, unsplitKgPerMonth: 0,
  nodes: 9, notEstimated: 1, firstDay: '2030-01-01', lastDay: '2030-01-14',
  workloads: [{ namespace: 'shop', name: 'web', ...split(8, 4) }, { namespace: 'ops', name: 'agent', ...split(1, 0, 1) }],
};

describe('FootprintWorkloads', () => {
  afterEach(() => vi.clearAllMocks());

  test('says what the footprint is for, who holds it and what is left out', async () => {
    axios.get.mockResolvedValue({ data });
    const { container } = render(<FootprintWorkloads />);
    expect(await screen.findByText("≈ 20.0 kg CO₂e a month at today's size, 25% of it for what is really used")).toBeInTheDocument();
    expect(container.textContent).toContain('1 of the 9 nodes left out');
    const parts = within(screen.getByRole('list', { name: 'What the footprint is for' })).getAllByRole('listitem').map((li) => li.textContent);
    expect(parts).toEqual(['Really used≈ 5.00 kg25%', 'Requested, not used≈ 8.00 kg40%', 'Requested, not measured≈ 1.00 kg5%', 'Free room on nodes≈ 6.00 kg30%']);
    const top = within(screen.getByRole('list', { name: 'Workloads that hold most of it' })).getAllByRole('listitem').map((li) => li.textContent);
    expect(top).toEqual(['shop/web≈ 8.00 kg, 50% used', 'ops/agent≈ 1.00 kg']);
  });

  test('claims no share when little is measured', async () => {
    axios.get.mockResolvedValue({ data: { ...data, usedKgPerMonth: 0, idleKgPerMonth: 0, unmeasuredKgPerMonth: 14, lastDay: data.firstDay } });
    render(<FootprintWorkloads />);
    expect(await screen.findByText("≈ 20.0 kg CO₂e a month at today's size")).toBeInTheDocument();
    expect(screen.getByText(/instance type on 2030-01-01\./)).toBeInTheDocument();
  });

  test('stays away with an older backend or nothing estimated, and says when it fails', async () => {
    axios.get.mockRejectedValueOnce({ response: { status: 404 } });
    const old = render(<FootprintWorkloads />);
    await waitFor(() => expect(axios.get).toHaveBeenCalledTimes(1));
    expect(old.container).toBeEmptyDOMElement();
    old.unmount();
    axios.get.mockResolvedValueOnce({ data: { ...data, kgPerMonth: 0 } });
    const none = render(<FootprintWorkloads />);
    await waitFor(() => expect(axios.get).toHaveBeenCalledTimes(2));
    expect(none.container).toBeEmptyDOMElement();
    none.unmount();
    axios.get.mockRejectedValueOnce(new Error('no answer'));
    render(<FootprintWorkloads />);
    expect(await screen.findByText(/could not be read: no answer/)).toBeInTheDocument();
  });
});
