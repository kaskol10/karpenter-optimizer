import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import SpendPage from './SpendPage';
import { beforeNote, sharedNote } from '../lib/spend';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const data = {
  currency: 'USD', from: '2026-01-05', to: '2026-01-07', hours: 60, recordedHours: 36, cost: 21, clusterCost: 21, durable: true, namespaces: ['search', 'shop'],
  days: [{ day: '2026-01-05', hours: 0, cost: 0 }, { day: '2026-01-06', hours: 24, cost: 14 }, { day: '2026-01-07', hours: 12, cost: 7 }],
  rows: [
    { kind: 'free', name: 'general', cost: 8, units: 3 },
    { kind: 'workload', namespace: 'shop', name: 'web', cost: 7, units: 2 },
    { kind: 'workload', namespace: 'shop', name: 'orders-worker', cost: 2, units: 0.5 },
    { kind: 'workload', namespace: 'search', name: 'index', cost: 3.996, units: 12 },
    { kind: 'volumes', namespace: 'search', cost: 0.004, units: 1 },
  ],
};
const items = () => within(screen.getByRole('list', { name: 'Costs' })).getAllByRole('listitem').map((li) => li.textContent);

describe('SpendPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/cluster/spend'));
  afterEach(() => vi.clearAllMocks());

  test('what the days cost, by namespace, and what was not recorded', async () => {
    axios.get.mockResolvedValue({ data });
    render(<SpendPage />);
    expect(await screen.findByText('$21.00 from Jan 5 to Jan 7')).toBeInTheDocument();
    expect(axios.get.mock.calls[0][1].params).toEqual({ days: '7' });
    expect(screen.getByText(/Only 36 of these 60 hours/)).toHaveTextContent('the real cost is higher. The first day with costs is Jan 6.');
    expect(screen.getByRole('button', { name: 'Mon, Jan 5: not recorded' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Wed, Jan 7: $7.00, 12 hours recorded' })).toBeInTheDocument();
    expect(items()).toEqual(['shop2 workloads$9.0043%', 'Free room, general$8.0038%', 'search1 workload$4.0019%']);
    await userEvent.click(screen.getByRole('button', { name: 'Workload' }));
    expect(items()[2]).toBe('orders-workershop, 0.5 pods on average$2.0010%');
    expect(items()[4]).toBe('Volumes no pod usessearch, 1 volume on averageunder $0.01under 1%');
  });

  test('the name of a pod shows its workload, and nothing found is said', async () => {
    window.history.replaceState(null, '', '/cluster/spend?find=web-7d9c5f6b8-x2x4z');
    axios.get.mockResolvedValue({ data: { ...data, cost: 7, rows: [data.rows[1]], podOf: 'shop/web' } });
    const { unmount } = render(<SpendPage />);
    expect(await screen.findByText('That is the name of a pod. Shown is its workload, shop/web, with all its pods.')).toBeInTheDocument();
    expect(screen.getByText('$7.00 from Jan 5 to Jan 7')).toBeInTheDocument();
    unmount();
    axios.get.mockResolvedValue({ data: { ...data, cost: 0, rows: [] } });
    render(<SpendPage />);
    expect(await screen.findByText('Nothing found from Jan 5 to Jan 7')).toBeInTheDocument();
  });

  test('how much of what was held was really used, and who used the least', async () => {
    const rows = [
      { kind: 'workload', namespace: 'shop', name: 'web', cost: 10, units: 2, usedCost: 8, measuredCost: 10 },
      { kind: 'workload', namespace: 'shop', name: 'cron', cost: 1, units: 1 },
      { kind: 'workload', namespace: 'search', name: 'index', cost: 6, units: 1, usedCost: 0, measuredCost: 5 },
      { kind: 'free', name: 'general', cost: 4, units: 1 },
    ];
    axios.get.mockResolvedValue({ data: { ...data, rows, usedFrom: '2026-01-07' } });
    render(<SpendPage />);
    expect(await screen.findByText('Workloads really used 53% of the $15.00 they held with a known use: $7.00 of it did nothing. Of the other $2.00 it is not known. That is of the days from Jan 7 on.')).toBeInTheDocument();
    expect(items()[0]).toContain('shop2 workloads, 80% really used$11.00');
    expect(items()[2]).toMatch(/^Free room, general\$4/);
    await userEvent.click(screen.getByRole('button', { name: 'Most not used' }));
    expect(items()).toHaveLength(2);
    expect(items()[0]).toContain('search1 workload, 0% really used of the $5.00 with a known use, $5.00 not used');
    await userEvent.click(screen.getByRole('button', { name: 'Workload' }));
    expect(items().map((t) => t.slice(0, 3))).toEqual(['ind', 'web']);
  });

  test('without a recorded use nothing is said about it', async () => {
    window.history.replaceState(null, '', '/cluster/spend?sort=idle');
    axios.get.mockResolvedValue({ data });
    render(<SpendPage />);
    await screen.findByText('$21.00 from Jan 5 to Jan 7');
    expect(screen.queryByText(/really used/)).not.toBeInTheDocument();
    expect(items()).toHaveLength(3);
  });

  test('from a cost to why, with the same workloads', async () => {
    axios.get.mockResolvedValue({ data });
    const onOpenPath = vi.fn();
    render(<SpendPage onOpenPath={onOpenPath} />);
    await screen.findByText('$21.00 from Jan 5 to Jan 7');
    expect(screen.queryByRole('link', { name: 'What they really use' })).not.toBeInTheDocument();
    await userEvent.type(screen.getByRole('searchbox'), '^web|worker$');
    await userEvent.click(await screen.findByRole('link', { name: 'What they really use' }));
    expect(onOpenPath).toHaveBeenCalledWith('/cluster/workloads?find=%5Eweb%7Cworker%24');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Namespace' }), 'shop');
    expect(await screen.findByText('All of shop now:')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'The nodes they run on' })).toHaveAttribute('href', '/cluster/nodes?find=%5Eshop%2F');
    expect(screen.getByRole('link', { name: 'Their volumes' })).toHaveAttribute('href', '/cluster/storage?find=%5Eshop%2F');
  });

  test('days before the install are marked as worked out', async () => {
    const days = [{ day: '2026-01-05', hours: 24, cost: 10, filled: true }, { day: '2026-01-06', hours: 24, cost: 14, filled: true }, { day: '2026-01-07', hours: 12, cost: 7 }];
    axios.get.mockResolvedValue({ data: { ...data, days, recordedHours: 50 } });
    render(<SpendPage />);
    expect(await screen.findByRole('button', { name: 'Mon, Jan 5: $10.00, worked out from Prometheus' })).toBeEnabled();
    expect(screen.getByText(/^Jan 5 to Jan 6: before this was installed/)).toHaveTextContent('at the prices of the day it was installed');
    expect(screen.getByText(/Only 50 of these 60 hours have a cost/)).toBeInTheDocument();
    expect(screen.getByText(/Outlined: worked out from Prometheus/)).toBeInTheDocument();
  });

  test('more or less than the period before, in all and for each', async () => {
    const before = { from: '2026-01-02', to: '2026-01-04', cost: 16, now: 20, leftOut: ['balancers'], prices: [{ what: 'on-demand', type: 'm5.large', before: 1, after: 1.25 }],
      gone: [{ kind: 'workload', namespace: 'shop', name: 'old', cost: 2 }, { kind: 'workload', namespace: 'tests', name: 'load', cost: 3 }] };
    const rows = [
      { kind: 'workload', namespace: 'shop', name: 'web', cost: 12, units: 2, before: 5 },
      { kind: 'workload', namespace: 'shop', name: 'same', cost: 4, units: 1, before: 4.01 },
      { kind: 'workload', namespace: 'search', name: 'index', cost: 4, units: 1, before: 0 },
      { kind: 'balancers', namespace: 'shop', name: 'web', cost: 1, units: 1 },
    ];
    axios.get.mockResolvedValue({ data: { ...data, rows, before } });
    render(<SpendPage />);
    expect(await screen.findByText(/^\$4\.00 \(25%\) more than from Jan 2 to Jan 4, for the same number of hours\./)).toHaveTextContent('Compared without load balancers, not recorded then. List prices changed in between, which counts where it runs on them: m5.large (+25%).');
    // shop: 16 without its load balancer, against 5 + 4.01 and the 2 of what is gone.
    expect(items()[0]).toMatch(/^shop2 workloads.*81%, \$4\.99 more$/);
    expect(items()[1]).toMatch(/19%, new$/);
    expect(screen.getByText('Without a cost now: tests ($3.00 before).')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Workload' }));
    expect(items()[0]).toMatch(/\$7\.00 more$/);
    expect(items()[1]).toMatch(/19%$/);
    expect(screen.getByText('Without a cost now: load ($3.00 before), old ($2.00 before).')).toBeInTheDocument();
  });

  test('the same, less or nothing before', () => {
    const money = (v) => `$${v}`;
    const b = { from: '2026-01-04', to: '2026-01-04' };
    expect(beforeNote({ before: { ...b, cost: 10, now: 10.05 } }, money)).toBe('About the same as on Jan 4.');
    expect(beforeNote({ before: { ...b, cost: 10, now: 5, filled: true } }, money)).toMatch(/^\$5 \(50%\) less than on Jan 4, .*worked out from Prometheus/);
    expect(beforeNote({ before: { ...b, cost: 0, now: 5 } }, money)).toBe('It had no cost on Jan 4.');
    expect(beforeNote({}, money)).toBe('');
  });

  test('free room can be shared, so that namespaces add up to the cluster', async () => {
    axios.get.mockResolvedValue({ data });
    render(<SpendPage />);
    const box = await screen.findByRole('checkbox', { name: /Share the free room/ });
    expect(box).not.toBeChecked();
    axios.get.mockResolvedValue({ data: { ...data, freeShared: true, rows: [{ kind: 'workload', namespace: 'shop', name: 'web', cost: 21, freeCost: 8, volumesCost: 3, units: 2 }] } });
    await userEvent.click(box);
    expect(await screen.findByText(/shared over the whole cluster/)).toBeInTheDocument();
    expect(axios.get.mock.calls.at(-1)[1].params).toEqual({ days: '7', share: 'free' });
    const inside = 'Free room is shared inside each NodePool or node group, day by day. DaemonSets take no part of it. A pool with nothing else is shared over the whole cluster.';
    expect(sharedNote({ ...data, poolsFrom: data.days.find((d) => d.hours > 0).day })).toBe(inside);
    expect(sharedNote({ days: [{ day: '2026-01-05', hours: 24 }], poolsFrom: '2026-01-06' })).toMatch(/Before Jan 6, all of it is shared over the whole cluster\.$/);
    expect(window.location.search).toBe('?share=free');
    expect(items()).toEqual(['shop1 workloadnodes $10.00, volumes $3.00, free room $8.00$21.00100%']);
  });

  test('what the money went to, in all and in each row', async () => {
    const rows = [
      { kind: 'workload', namespace: 'shop', name: 'db', cost: 10, volumesCost: 4, units: 1 },
      { kind: 'workload', namespace: 'shop', name: 'web', cost: 5, units: 1 },
      { kind: 'balancers', namespace: 'shop', name: 'web', cost: 3, units: 1 },
      { kind: 'internet', namespace: 'shop', name: 'web', cost: 2, units: 7 },
    ];
    axios.get.mockResolvedValue({ data: { ...data, cost: 20, clusterCost: 20, rows, volumesFrom: '2026-01-06' } });
    const { unmount } = render(<SpendPage />);
    const parts = within(await screen.findByRole('list', { name: 'What the money went to' })).getAllByRole('listitem').map((li) => li.textContent);
    expect(parts).toEqual(['Room held on nodes$11.0055%', 'Volumes in use$4.0020%', 'Load balancers$3.0015%', 'Internet traffic of routes$2.0010%']);
    expect(items()).toEqual(['shop2 workloadsnodes $11.00, volumes $4.00, load balancers $3.00, internet traffic $2.00$20.00100%']);
    expect(screen.queryByText(/counted with the nodes/)).not.toBeInTheDocument();
    expect(screen.getAllByTitle('Volumes in use: $4.00').map((p) => p.style.flexGrow)).toEqual(['20', '20']);
    unmount();
    axios.get.mockResolvedValue({ data: { ...data, cost: 20, rows, volumesFrom: '2026-01-07' } });
    const later = render(<SpendPage />);
    expect(await screen.findByText('Before Jan 7, volumes in use are counted with the nodes.')).toBeInTheDocument();
    later.unmount();
    axios.get.mockResolvedValue({ data: { ...data, cost: 20, rows } });
    render(<SpendPage />);
    expect(await screen.findByText(/they were not recorded apart/)).toBeInTheDocument();
  });

  test('a month, and a day of the chart', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-01-07T12:00:00Z') });
    axios.get.mockResolvedValue({ data: { ...data, firstDay: '2025-11-20', running: true, lateFrom: { balancers: '2026-01-07', internet: '2026-01-07' }, rows: [...data.rows, { kind: 'balancers', namespace: 'shop', name: 'web', cost: 1, units: 1 }] } });
    const user = userEvent.setup();
    render(<SpendPage />);
    const select = await screen.findByRole('combobox', { name: 'Month' });
    expect(within(select).getAllByRole('option').map((o) => o.textContent)).toEqual(['Month', 'January 2026', 'December 2025', 'November 2025']);
    expect(screen.getByText(/today so far included/)).toBeInTheDocument();
    expect(screen.getByText('The first day with a cost of load balancers is Jan 7: the days before have none of it.')).toBeInTheDocument();
    expect(screen.queryByText(/cost of internet traffic/)).not.toBeInTheDocument(); // none is shown
    expect(screen.getByText(/The highest is Tue, Jan 6, \$14.00/)).toBeInTheDocument();

    axios.get.mockResolvedValue({ data: { ...data, firstDay: '2025-11-20' } });
    await user.selectOptions(select, '2025-12');
    expect(await screen.findByText('$21.00 in December 2025')).toBeInTheDocument();
    expect(axios.get.mock.calls.at(-1)[1].params).toEqual({ month: '2025-12' });
    expect(window.location.search).toBe('?month=2025-12');
    expect(screen.queryByText(/today so far included/)).not.toBeInTheDocument();

    axios.get.mockResolvedValue({ data: { ...data, cost: 14, days: data.days.slice(1, 2) } });
    await user.click(screen.getByRole('button', { name: /^Tue, Jan 6/ }));
    expect(await screen.findByText('$14.00 on Tue, Jan 6')).toBeInTheDocument();
    expect(axios.get.mock.calls.at(-1)[1].params).toEqual({ day: '2026-01-06' });
    expect(screen.getByRole('button', { name: /^Tue, Jan 6/ })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('button', { name: /^Wed, Jan 7/ })).toBeInTheDocument(); // the others stay to choose from
    axios.get.mockResolvedValue({ data });
    await user.click(screen.getByRole('button', { name: 'Show all the days' }));
    expect(await screen.findByText('$21.00 in December 2025')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: '30 days' }));
    await waitFor(() => expect(window.location.search).toBe('?days=30'));
    vi.useRealTimers();
  });

  test('a link to a day shows it among the days around it', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-01-07T12:00:00Z') });
    const one = { ...data, cost: 14, days: data.days.slice(1, 2) };
    axios.get.mockImplementation(async (url, { params }) => ({ data: params.day ? one : data }));
    const asked = () => axios.get.mock.calls.map((c) => c[1].params);
    const user = userEvent.setup();
    window.history.replaceState(null, '', '/cluster/spend?day=2026-01-06');
    const { unmount } = render(<SpendPage />);
    expect(await screen.findByRole('button', { name: /^Wed, Jan 7/ })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Tue, Jan 6/ })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByText('$14.00 on Tue, Jan 6')).toBeInTheDocument(); // still the day
    expect(asked()).toEqual([{ day: '2026-01-06' }, { days: '7' }]);

    await user.selectOptions(screen.getByRole('combobox', { name: 'Namespace' }), 'shop'); // the day and its chart stay
    await waitFor(() => expect(asked().slice(2)).toEqual([{ day: '2026-01-06', namespace: 'shop' }, { days: '7', namespace: 'shop' }]));
    expect(await screen.findByRole('button', { name: /^Wed, Jan 7/ })).toBeInTheDocument();
    unmount();

    axios.get.mockClear();
    window.history.replaceState(null, '', '/cluster/spend?day=2025-11-20'); // not in the last 7 days
    render(<SpendPage />);
    await waitFor(() => expect(asked()).toEqual([{ day: '2025-11-20' }, { month: '2025-11' }]));
    await user.click(await screen.findByRole('button', { name: 'Show all the days' }));
    expect(window.location.search).toBe('?month=2025-11');
    vi.useRealTimers();
  });

  test('who each day went to, for the day that is pointed at', async () => {
    const series = {
      free: [0, 5, 3],
      namespaces: [{ namespace: 'shop', days: [0, 6, 3] }, { namespace: 'search', days: [0, 3, 1] }],
      workloads: [{ kind: 'workload', namespace: 'shop', name: 'web', days: [0, 5, 2] }],
    };
    axios.get.mockResolvedValue({ data: { ...data, series } });
    const user = userEvent.setup();
    render(<SpendPage />);
    const list = await screen.findByRole('list', { name: 'Who the days went to' });
    const legend = () => within(list).getAllByRole('listitem').map((li) => li.textContent);
    expect(legend()).toEqual(['shop$9.00', 'search$4.00', 'Free room on nodes$8.00']);
    await user.hover(screen.getByRole('button', { name: /^Tue, Jan 6/ }));
    expect(legend()).toEqual(['shop$6.00', 'search$3.00', 'Free room on nodes$5.00']);
    expect(screen.getByText('Tue, Jan 6')).toBeInTheDocument();
    await user.unhover(screen.getByRole('list', { name: 'Cost per day' }));
    await user.click(screen.getByRole('button', { name: 'Workload' }));
    expect(legend()).toEqual(['web shop$7.00', 'Everything else$6.00', 'Free room on nodes$8.00']);
  });

  test('days that are mostly one namespace are split by its workloads', async () => {
    const series = {
      namespaces: [{ namespace: 'models', days: [0, 12, 6] }, { namespace: 'search', days: [0, 1, 1] }],
      workloads: [{ kind: 'workload', namespace: 'models', name: 'chat', days: [0, 10, 1] }, { kind: 'workload', namespace: 'models', name: 'images', days: [0, 2, 5] }],
    };
    axios.get.mockResolvedValue({ data: { ...data, series } });
    render(<SpendPage />);
    const list = await screen.findByRole('list', { name: 'Who the days went to' });
    expect(within(list).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['chat models$11.00', 'images models$7.00', 'Everything else$3.00']);
    expect(screen.getByText('models is 86% of all the days, so they are split by workload.')).toBeInTheDocument();
  });

  test('no period that is longer than what is kept', async () => {
    axios.get.mockResolvedValue({ data: { ...data, retentionDays: 4, retentionBytes: 50 * 1024 ** 3 } });
    const { unmount } = render(<SpendPage />);
    expect(await screen.findByText('Days are kept for 4 days, or until all of them take 50 GB, whichever is first.')).toBeInTheDocument();
    const periods = () => within(screen.getByRole('group', { name: 'Period' })).getAllByRole('button').map((b) => b.textContent);
    expect(periods()).toEqual(['Today', '7 days']);
    unmount();
    window.history.replaceState(null, '', '/cluster/spend?days=90');
    axios.get.mockResolvedValue({ data: { ...data, retentionDays: 1 } });
    render(<SpendPage />);
    expect(await screen.findByText('Days are kept for 1 day.')).toBeInTheDocument();
    expect(periods()).toEqual(['Today', '90 days']);
  });

  test('a namespace, a period and a regular expression', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    render(<SpendPage />);
    await user.click(await screen.findByRole('button', { name: '30 days' }));
    axios.get.mockResolvedValue({ data: { ...data, cost: 7, rows: data.rows.slice(1, 2) } });
    await user.click(screen.getByRole('button', { name: 'shop' }));
    await user.type(screen.getByRole('searchbox'), '^web');
    await waitFor(() => expect(axios.get.mock.calls.at(-1)[1].params).toEqual({ days: '30', namespace: 'shop', find: '^web' }));
    expect(axios.get.mock.calls.length).toBeLessThan(7); // not one for each key
    expect(window.location.search).toBe('?days=30&namespace=shop&find=%5Eweb');
    expect(await screen.findByText(/33% of the \$21.00 of the whole cluster/)).toBeInTheDocument();
    expect(items()).toEqual(['webshop, 2 pods on average$7.00100%']); // by workload once it is narrowed
  });

  test('a regular expression that is not valid keeps what was shown', async () => {
    axios.get.mockResolvedValue({ data });
    render(<SpendPage />);
    await screen.findByText('$21.00 from Jan 5 to Jan 7');
    axios.get.mockRejectedValue({ response: { data: { error: '"web(" is not a valid regular expression: missing closing )' } } });
    await userEvent.type(screen.getByRole('searchbox'), 'web(');
    expect(await screen.findByRole('alert')).toHaveTextContent('missing closing ). Shown is what was asked before.');
    expect(screen.getByText('$21.00 from Jan 5 to Jan 7')).toBeInTheDocument();
  });

  test('the CSV of what is shown', async () => {
    axios.get.mockResolvedValue({ data: { ...data, durable: false, recordedHours: 60 } });
    render(<SpendPage />);
    const button = await screen.findByRole('button', { name: 'CSV' });
    expect(screen.queryByText(/hours were recorded/)).not.toBeInTheDocument();
    expect(screen.getByText(/a restart loses it/)).toBeInTheDocument();
    URL.createObjectURL = vi.fn(() => 'blob:x');
    URL.revokeObjectURL = vi.fn();
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
    axios.get.mockResolvedValue({ data: new Blob(['day']) });
    await userEvent.click(button);
    await waitFor(() => expect(click).toHaveBeenCalled());
    expect(axios.get.mock.calls.at(-1)[1]).toEqual({ params: { days: '7', format: 'csv' }, responseType: 'blob' });
    axios.get.mockRejectedValue(new Error('Network Error'));
    await userEvent.click(button);
    expect(await screen.findByRole('alert')).toHaveTextContent('Network Error');
    click.mockRestore();
  });

  test('nothing to show, or not read', async () => {
    axios.get.mockResolvedValue({ data: { ...data, cost: 0, rows: [] } });
    const { unmount } = render(<SpendPage />);
    expect(await screen.findByText('Nothing with a cost matches in those days.')).toBeInTheDocument();
    unmount();
    axios.get.mockRejectedValue(new Error('Network Error'));
    render(<SpendPage />);
    expect(await screen.findByText('The costs could not be read')).toBeInTheDocument();
  });
});
