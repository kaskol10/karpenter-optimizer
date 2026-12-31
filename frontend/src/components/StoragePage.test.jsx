import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import StoragePage from './StoragePage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const data = {
  currency: 'USD', notes: [], pricesLoading: false,
  summary: { volumes: 3, sizeGiB: 160, costPerMonth: 16, unpriced: 0, unused: 1, unusedGiB: 40, unusedCostPerMonth: 4, measured: 2, measuredGiB: 120, usedGiB: 28.4, emptyCostPerMonth: 9.16 },
  volumes: [
    { namespace: 'shop', name: 'db', pv: 'pv-1', ebsType: 'gp3', class: 'fast', sizeGiB: 100, state: 'in-use', workloads: ['postgres'], usedPercent: 10, usedGiB: 10, costPerMonth: 10 },
    { namespace: 'ops', name: 'logs', pv: 'pv-2', ebsType: 'gp3', sizeGiB: 20, state: 'in-use', workloads: ['loki'], usedPercent: 92, usedGiB: 18.4, costPerMonth: 2 },
    { namespace: 'shop', name: 'old', pv: 'pv-3', ebsType: 'gp3', sizeGiB: 40, state: 'released', reclaimPolicy: 'Retain', costPerMonth: 4 },
  ],
};

describe('StoragePage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/cluster/storage'));
  afterEach(() => vi.clearAllMocks());

  test('what the volumes cost, what is free and what nobody uses', async () => {
    axios.get.mockResolvedValue({ data });
    render(<StoragePage />);
    expect(await screen.findByText('$16.00 a month for 160 GiB of volumes')).toBeInTheDocument();
    expect(screen.getByText(/The ones in use are 24% full/)).toBeInTheDocument();
    expect(screen.getByText('$9.16 a month')).toBeInTheDocument();
    expect(screen.getByText('1 volume')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'shop/db, 100 GiB, 10 GiB (10%) used, $10.00 a month' })).toBeInTheDocument();
    expect(screen.getAllByRole('listitem').map((li) => li.textContent).filter((t) => /^(db|logs|old)/.test(t)).map((t) => t.slice(0, 2))).toEqual(['db', 'ol', 'lo']);
  });

  test('filters the list, and a tank opens its volume', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    render(<StoragePage />);
    await user.click(await screen.findByRole('button', { name: 'Not used by a pod 1' }));
    expect(screen.queryByText(/Used by postgres/)).not.toBeInTheDocument();
    expect(screen.getByText(/the disk was kept/)).toBeInTheDocument();
    expect(window.location.search).toBe('?show=unused');
    // Another volume of the same namespace stays, faded; other namespaces go.
    expect(screen.queryByRole('button', { name: /^ops\/logs/ })).not.toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: /^shop\/db/ }));
    expect(within(screen.getByRole('list', { name: 'Selected volume' })).getByText(/Used by postgres/)).toBeInTheDocument();
    await user.type(screen.getByRole('searchbox'), 'nothing like this');
    expect(screen.getByText('No volume matches.')).toBeInTheDocument();
  });

  test('says how fast a volume fills, and which ones are far too large', async () => {
    const [db, logs, old] = data.volumes;
    axios.get.mockResolvedValue({ data: {
      ...data,
      summary: { ...data.summary, oversized: 1, oversizedSavePerMonth: 7.5, growthDays: 5 },
      volumes: [{ ...db, growthPerDayGiB: 0.05, fitsGiB: 25, savePerMonth: 7.5 }, { ...logs, usedPercent: 60, usedGiB: 12, growthPerDayGiB: 1, fullInDays: 8 }, old],
    } });
    render(<StoragePage />);
    expect(await screen.findByText('1 volume is far too large: smaller ones would cost $7.50 less a month.')).toBeInTheDocument();
    expect(screen.getByText('It fills by 1 GiB on a normal day: at that pace it is full in about 8 days.')).toBeInTheDocument();
    expect(screen.getByText('It fills by 51 MiB on a normal day.')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Show them' }));
    expect(window.location.search).toBe('?show=large');
    expect(screen.getByText('25 GiB would do, for $7.50 less a month.')).toBeInTheDocument();
    expect(screen.queryByText(/Used by loki/)).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Filling up 1' }));
    expect(screen.getByText(/Used by loki/)).toBeInTheDocument();
  });

  test('names the volume that is full first, and sorts by it', async () => {
    const [db, logs, old] = data.volumes;
    const filling = (name, fullInDays) => ({ ...db, name, pv: `pv-${name}`, usedPercent: 60, usedGiB: 60, growthPerDayGiB: 1, fullInDays });
    axios.get.mockResolvedValue({ data: { ...data, volumes: [filling('later', 40), filling('sooner', 27), { ...logs, usedPercent: 60 }, old] } });
    const { unmount } = render(<StoragePage />);
    expect(await screen.findByText(/2 are filling up/)).toHaveTextContent('sooner is full in about 27 days at the pace of a normal day (estimated).');
    expect(screen.getByText('Where free space costs the most')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Show them' }));
    expect(window.location.search).toBe('?show=filling');
    expect(screen.getByText('What runs out of room first')).toBeInTheDocument();
    expect(screen.getAllByRole('listitem').map((li) => li.textContent).filter((t) => /^(sooner|later)/.test(t)).map((t) => t[0])).toEqual(['s', 'l']);
    unmount();

    window.history.replaceState(null, '', '/cluster/storage');
    axios.get.mockResolvedValue({ data: { ...data, volumes: [filling('tomorrow', 1), old] } });
    render(<StoragePage />);
    expect(await screen.findByText(/1 is filling up/)).toHaveTextContent('tomorrow is full in about 1 day at');
    expect(screen.getByRole('button', { name: 'Show it' })).toBeInTheDocument();
  });

  test('without prices or readings it says so and claims no saving', async () => {
    const bare = data.volumes.map(({ usedPercent, usedGiB, costPerMonth, ...v }) => v);
    axios.get.mockResolvedValue({ data: { ...data, volumes: bare, notes: ['It needs Prometheus.'], summary: { ...data.summary, costPerMonth: 0, unpriced: 3, measured: 0, measuredGiB: 0, usedGiB: 0, emptyCostPerMonth: 0 } } });
    render(<StoragePage />);
    expect(await screen.findByText('160 GiB of volumes')).toBeInTheDocument();
    expect(screen.getByText('It needs Prometheus.')).toBeInTheDocument();
    expect(screen.queryByText(/a month/)).not.toBeInTheDocument();
    expect(screen.getAllByText('no price')).toHaveLength(3);
  });

  test('no volumes, and an error with a way to try again', async () => {
    axios.get.mockRejectedValueOnce({ response: { data: { error: 'forbidden' } } });
    render(<StoragePage />);
    expect(await screen.findByText('forbidden')).toBeInTheDocument();
    axios.get.mockResolvedValue({ data: { ...data, volumes: [] } });
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByText('No volumes')).toBeInTheDocument();
  });
});
