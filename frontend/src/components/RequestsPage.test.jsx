import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import RequestsPage from './RequestsPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const data = {
  currency: 'USD', notes: [], loading: false, days: 6, since: '2026-03-02T12:00:00Z', nodes: 8, fitting: 12, tooNew: 1, less: { cpu: 3.2, memory: 7.5 }, more: { cpu: 0, memory: 1.5 },
  spareNow: { nodes: 0, costPerMonth: 0 }, spareAfter: { nodes: 2, costPerMonth: 120 },
  workloads: [
    { namespace: 'orders', name: 'orders-db', type: 'pod', pods: 3, days: 6, lower: true, raise: false, roomPerMonth: 22, containers: [{ name: 'postgres', cpu: { request: 1, used: 0.1, suggested: 0.12 }, memory: { request: 4, limit: 4, used: 2, suggested: 4 }, oomKilled: true }] },
    { namespace: 'shop', name: 'web', type: 'deployment', pods: 1, days: 2, lower: false, raise: true, roomPerMonth: 0, containers: [{ name: 'web', cpu: { request: 0.1, used: 0.1, suggested: 0.1 }, memory: { request: 0, used: 0.5, suggested: 0.609375 } }, { name: 'proxy', cpu: { request: 0.1, used: 0.1, suggested: 0.1 }, memory: { request: 1, used: 1, suggested: 1 } }] },
  ],
};

describe('RequestsPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/optimize/requests'));
  afterEach(() => vi.clearAllMocks());

  test('what could go, on how many days it rests, and the change to copy', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    render(<RequestsPage />);
    expect(await screen.findByText('Requests that fit could free 2 nodes, $120.00 a month')).toBeInTheDocument();
    expect(screen.getByText(/Based on 6 days of use, since Mon, Mar 2/)).toHaveTextContent('such as a holiday');
    expect(screen.getByText(/give back 3.2 cores and 7.5 GiB/)).toHaveTextContent('those that request too little would take 1.5 GiB more');
    expect(screen.queryByText(/not lower the bill/)).not.toBeInTheDocument();
    const list = screen.getByRole('list', { name: 'Workloads' });
    expect(within(list).getByText('orders-db')).toBeInTheDocument();
    expect(within(list).queryByText('web')).not.toBeInTheDocument();
    expect(within(list).getByText('CPU: 100m used of 1 core')).toBeInTheDocument();
    expect(within(list).getByText('request 120m')).toBeInTheDocument();
    expect(within(list).getByText(/stopped for lack of memory/)).toHaveTextContent('with a limit of 4 GiB');
    expect(within(list).getByText(/An operator runs these pods/)).toBeInTheDocument();
    await user.click(within(list).getByText('The change'));
    await user.click(within(list).getByRole('button', { name: 'Copy' }));
    expect(await navigator.clipboard.readText()).toContain('cpu: 120m');
    expect(await within(list).findByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  test('when it all saves nothing, that is said', async () => {
    axios.get.mockResolvedValue({ data: { ...data, spareAfter: data.spareNow } });
    render(<RequestsPage />);
    expect(await screen.findByText(/would not lower the bill now/)).toBeInTheDocument();
  });

  test('nodes that just started are said to be left out', async () => {
    axios.get.mockResolvedValue({ data: { ...data, newNodes: 2 } });
    render(<RequestsPage />);
    expect(await screen.findByText(/The nodes are an estimate/)).toHaveTextContent('on 8 nodes. Nodes that started in the last 24 hours are left out, as they may leave by themselves: 2. It does not');
  });

  test('the same workload in several namespaces is one row', async () => {
    const of = (namespace, used, suggested, room, request = 1) => ({
      namespace, name: 'api', type: 'deployment', pods: 1, days: 6, lower: true, raise: false, roomPerMonth: room,
      containers: [{ name: 'api', cpu: { request, used, suggested }, memory: { request: 1, used: 0.5, suggested: 0.625 } }],
    });
    axios.get.mockResolvedValue({ data: { ...data, workloads: [data.workloads[0], of('team-red', 0.1, 0.12, 15), of('team-blue', 0.2, 0.24, 14), of('team-old', 0.2, 0.24, 9, 2)] } });
    const user = userEvent.setup();
    render(<RequestsPage />);
    const list = await screen.findByRole('list', { name: 'Workloads' });
    const [api, db, old] = within(list).getAllByRole('listitem').filter((li) => li.parentElement === list);
    expect(api).toHaveTextContent('the same in 2 namespaces');
    expect(api).toHaveTextContent('up to $29.00');
    expect(api).toHaveTextContent('CPU: 200m used of 1 core'); // the most, so the request fits both
    expect(api).toHaveTextContent('request 240m');
    expect(db).toHaveTextContent('orders-db');
    expect(old).toHaveTextContent('team-old'); // requests something else
    await user.click(within(api).getByText('In each namespace'));
    expect(within(api).getByRole('list', { name: 'Namespaces of api' })).toHaveTextContent('team-red$15.00CPU used 100m, request 120m');
  });

  test('what requests too little', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    render(<RequestsPage />);
    await user.click(await screen.findByRole('button', { name: 'Request too little 1' }));
    expect(window.location.search).toBe('?show=raise');
    expect(screen.getByText('Memory: 512 MiB used of none requested')).toBeInTheDocument();
    expect(screen.getByText(/only 2 days of readings/)).toBeInTheDocument();
    await user.type(screen.getByRole('searchbox'), 'zzz');
    expect(screen.getByText('No workload matches.')).toBeInTheDocument();
  });

  test('suggests nothing until every day is read', async () => {
    axios.get.mockResolvedValue({ data: { ...data, days: 1, loading: true } });
    render(<RequestsPage />);
    expect(await screen.findByText('Reading what the workloads used')).toBeInTheDocument();
    expect(screen.getByText(/1 day read so far/)).toBeInTheDocument();
    expect(screen.queryByText('orders-db')).not.toBeInTheDocument();
  });

  test('says when use is not known, and when it fails', async () => {
    axios.get.mockResolvedValueOnce({ data: { ...data, days: 0, workloads: [], notes: ['It needs Prometheus.'] } });
    const { unmount } = render(<RequestsPage />);
    expect(await screen.findByText('It needs Prometheus.')).toBeInTheDocument();
    unmount();
    axios.get.mockRejectedValueOnce(new Error('no answer'));
    render(<RequestsPage />);
    expect(await screen.findByText('no answer')).toBeInTheDocument();
  });
});
