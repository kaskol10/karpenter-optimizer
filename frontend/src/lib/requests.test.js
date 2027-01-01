import { describe, expect, test } from 'vitest';
import { cpuQuantity, cpuText, gauge, headline, memoryQuantity, memoryText, requestsYaml, rowsOf, sidesText, billText, shortfall, spareText, limitNote } from './requests';

const fit = (request, used, suggested = request) => ({ request, used, suggested });
const w = (name, cpu, memory, rest = {}) => ({ namespace: 'shop', type: 'deployment', name, pods: 1, lower: cpu.suggested < cpu.request, raise: memory.suggested > memory.request, containers: [{ name: 'app', cpu, memory }], ...rest });
const web = w('web', fit(0.5, 0.05, 0.06), fit(1, 0.9));
const db = w('db', fit(0.5, 0.05, 0.06), fit(1, 2, 2.5), { pods: 3 });
const cache = w('cache', fit(0.1, 0.1), fit(0, 1.5, 1.875));

describe('requests', () => {
  test('rows keep the order of the backend, or put the largest shortfall first', () => {
    expect(rowsOf([web, db, cache], 'lower').map((r) => r.name)).toEqual(['web', 'db']);
    expect(rowsOf([cache, web, db], 'raise').map((r) => r.name)).toEqual(['db', 'cache']);
    expect(rowsOf([web, db], 'nonsense', ' SHOP/W').map((r) => r.name)).toEqual(['web']);
    expect([shortfall(db), shortfall(web)]).toEqual([3, 0]);
  });

  test('quantities for Kubernetes and for people', () => {
    expect([cpuQuantity(0.06), cpuQuantity(1.3), cpuQuantity(2)]).toEqual(['60m', '1300m', '2']);
    expect([memoryQuantity(0.25), memoryQuantity(1.125), memoryQuantity(4)]).toEqual(['256Mi', '1152Mi', '4Gi']);
    expect([cpuText(0), cpuText(0.0001), cpuText(0.25), cpuText(1), cpuText(14.41)]).toEqual(['0m', '1m', '250m', '1 core', '14.4 cores']);
    expect([memoryText(0), memoryText(0.25), memoryText(5.93)]).toEqual(['0 MiB', '256 MiB', '5.9 GiB']);
  });

  test('the YAML has only the containers that change', () => {
    const both = { containers: [...db.containers, { name: 'side', cpu: fit(0.1, 0.1), memory: fit(1, 1) }, { name: 'agent', cpu: fit(0, 0.01), memory: fit(0, 1, 1.25) }] };
    expect(requestsYaml(both)).toBe([
      '- name: app', '  resources:', '    requests:', '      cpu: 60m', '      memory: 2560Mi',
      '- name: agent', '  resources:', '    requests:', '      memory: 1280Mi',
    ].join('\n'));
  });

  test('gauges are drawn against the largest figure', () => {
    expect(gauge(fit(1, 0.25, 0.5))).toEqual({ request: 100, used: 25, suggested: 50 });
    expect(gauge(fit(0, 0))).toEqual({ request: 0, used: 0, suggested: 0 });
  });

  test('the headline claims only the nodes that the change adds', () => {
    const money = (v) => `$${v}`;
    const data = (now, after, workloads = [web, db]) => ({ workloads, spareNow: { nodes: now, costPerMonth: now * 50 }, spareAfter: { nodes: after, costPerMonth: after * 50 } });
    expect(headline(data(1, 3), money)).toBe('Requests that fit could free 2 nodes, $100 a month');
    expect(headline({ workloads: [web], spareNow: { nodes: 0, costPerMonth: 0 }, spareAfter: { nodes: 1, costPerMonth: 0 } }, money)).toBe('Requests that fit could free 1 node');
    expect(headline(data(1, 1), money)).toBe('2 workloads request much more than they use');
    expect(headline(data(0, 0, [web]), money)).toBe('1 workload requests much more than it uses');
    expect(headline(data(0, 0, [cache]), money)).toBe('Some workloads use more than they request');
    expect(headline(data(1, 0), money)).toBe('1 node looks spare, but some pods use more than they request');
    expect(headline(data(3, 1), money)).toBe('3 nodes look spare, but some pods use more than they request');
    expect(spareText(data(1, 0))).toMatch(/^By what pods request today, 1 node could go. With requests that fit what they used, none could/);
    expect(spareText(data(3, 1))).toMatch(/only 1 could/);
    expect(spareText(data(1, 1))).toBe('');
    expect(headline(data(0, 0, []), money)).toBe('Requests fit what the workloads use');
  });
});

test('both sides of the change, and when it saves nothing', () => {
  const none = { cpu: 0, memory: 0 };
  expect(sidesText({ less: { cpu: 10.1, memory: 19 }, more: { cpu: 0.5, memory: 27 } })).toBe('With every change below, containers that request too much would give back 10.1 cores and 19 GiB, and those that request too little would take 500m of CPU and 27 GiB more.');
  expect(sidesText({ less: { cpu: 2, memory: 0 }, more: none })).toBe('With every change below, pods would request 2 cores less.');
  expect(sidesText({ less: none, more: { cpu: 0, memory: 2 } })).toBe('With every change below, pods would request 2 GiB more.');
  expect(sidesText({ less: none, more: none })).toBe('');
  const data = (now, after, rest) => ({ workloads: [web], nodes: 3, pools: [], spareNow: { nodes: now }, spareAfter: { nodes: after }, ...rest });
  expect(billText(data(1, 1))).toMatch(/^That would not lower the bill now/);
  expect(billText(data(0, 1))).toBe('');
  expect(billText(data(1, 0))).toBe(''); // spareText says more
  expect(billText(data(0, 0, { pools: [{}] }))).toBe('');
  expect(billText(data(0, 0, { poolsPending: true }))).toBe('');
  expect(billText(data(0, 0, { nodes: 0 }))).toBe(''); // not worked out
  expect(billText(data(0, 0, { workloads: [] }))).toBe('');
});

test('a memory limit that was too low is said, and comes first', () => {
  const of = (name, used, more = {}, limit = 1) => ({ namespace: 'shop', name, type: 'deployment', pods: 1, raise: true, containers: [{ name: 'app', cpu: { request: 1, used: 1, suggested: 1 }, memory: { request: 1, limit, used, suggested: 1 }, ...more }] });
  const killed = of('killed', 0.99, { oomKilled: true, nearLimit: true });
  expect(rowsOf([of('large', 9), killed], 'raise').map((w) => w.name)).toEqual(['killed', 'large']);
  expect(limitNote(killed.containers[0])).toContain('with a limit of 1 GiB. Use cannot go above the limit');
  expect(limitNote(of('a', 1, { oomKilled: true }, 0).containers[0])).toContain('without a limit: the node was full');
  expect(limitNote(of('a', 0.97, { nearLimit: true }).containers[0])).toContain('It used 993 MiB of its limit of 1 GiB');
  expect(limitNote(of('a', 0.5).containers[0])).toBe('');
});
