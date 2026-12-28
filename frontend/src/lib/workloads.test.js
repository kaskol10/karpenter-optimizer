import { describe, expect, test } from 'vitest';
import { allWorkloads, amount, gpuText, meters, over, rowsOf, totals, typeName, typesOf, unitOf } from './workloads';

const w = (namespace, name, type, extra = {}) => ({
  namespace, name, type, pods: 2, measuredPods: 2, costPerMonth: 10, cpuRequested: 2, measuredCpuRequested: 2, cpuUsed: 0.5, memoryRequested: 4, measuredMemoryRequested: 4, memoryUsed: 3, ...extra,
});
const list = [
  w('shop', 'web', 'deployment', { costPerMonth: 30 }),
  w('shop', 'db', 'pod', { costPerMonth: 20, volumes: 1, volumeGiB: 100, measuredVolumeGiB: 50, volumeUsedGiB: 10 }),
  w('ops', 'agent', 'daemonset', { pods: 9, cpuUsed: 3 }),
];

describe('workloads', () => {
  test('rows by type, text and order', () => {
    const names = (o) => rowsOf(list, o).map((r) => r.name);
    expect(names()).toEqual(['web', 'db', 'agent']);
    expect(names({ sort: 'cpu' })[0]).toBe('agent');
    expect(names({ sort: 'pods' })[0]).toBe('agent');
    expect(names({ sort: 'volumes' })[0]).toBe('db');
    expect(names({ sort: 'memory' })).toEqual(['agent', 'db', 'web']);
    expect(names({ sort: 'nope', type: 'other' })).toEqual(['db']);
    expect(names({ text: 'SHOP/w' })).toEqual(['web']);
    expect(typesOf(list).map((t) => t.id)).toEqual(['all', 'deployment', 'daemonset', 'other']);
    expect([typeName('job'), typeName('pod')]).toEqual(['Job', '']);
    expect(allWorkloads({ namespaces: [{ name: 'a', workloads: [{ name: 'x' }] }] })).toEqual([{ name: 'x', namespace: 'a' }]);
  });

  test('totals add up every row', () => {
    expect(totals(list)).toMatchObject({ costPerMonth: 60, pods: 13, cpuUsed: 4, memoryRequested: 12, volumeGiB: 100, unpriced: 0 });
  });

  test('use is compared with what the measured pods request', () => {
    const [cpu, memory, volumes] = meters({ ...list[1], pods: 3, measuredCpuRequested: 1 });
    expect(cpu).toMatchObject({ used: 0.5, of: 1, note: '2 of 3 pods measured' });
    expect(memory.of).toBe(4);
    expect(volumes).toMatchObject({ used: 10, of: 50, note: '50 of 100 GiB measured' });
    const none = meters({ ...list[1], measuredPods: 0, measuredVolumeGiB: 0 });
    expect(none.map((m) => [m.used, m.of, m.note])).toEqual([[null, 2, ''], [null, 4, ''], [null, 100, '']]);
    expect(meters(list[0])).toHaveLength(2);
  });

  test('over its requests, and amounts', () => {
    expect(over({ id: 'cpu', used: 3, of: 2 })).toBe(true);
    expect(over({ id: 'cpu', used: 0.001, of: 0 })).toBe(false);
    expect(over({ id: 'cpu', used: null, of: 0 })).toBe(false);
    expect(over({ id: 'volumes', used: 3, of: 2 })).toBe(false);
    expect([0, 0.004, 0.126, 2, 38.44, 861.2, 12345].map(amount)).toEqual(['0', '<0.01', '0.13', '2', '38.4', '861', '12,345']);
    expect([unitOf({ unit: 'cores' }, 1), unitOf({ unit: 'cores' }, 2), unitOf({ unit: 'GiB' }, 1)]).toEqual(['core', 'cores', 'GiB']);
  });
});

test('gpuText says how much of a shared card a workload claims', () => {
  expect(gpuText({ gpus: 1, gpuMemoryGiB: 24 })).toBe('24 GiB of GPU memory on 1 GPU');
  expect(gpuText({ gpus: 2, gpuMemoryGiB: 96 })).toBe('96 GiB of GPU memory on 2 GPUs');
  expect(gpuText({ gpus: 4 })).toBe('4 GPUs');
  expect(gpuText({})).toBe('');
});
