import { describe, expect, test } from 'vitest';
import { dayLegend, dayStack, largestOfDays } from './spendDays';

const days = [{ day: '2026-01-06', hours: 24, cost: 10 }, { day: '2026-01-07', hours: 12, cost: 7 }];
const series = {
  free: [2, 1],
  namespaces: [{ namespace: 'shop', days: [5, 3] }, { namespace: 'search', days: [2, 3] }],
  workloads: [{ kind: 'workload', namespace: 'shop', name: 'web', days: [5, 3] }, { kind: 'balancers', namespace: 'shop', name: 'web', days: [1, 1] }],
};

describe('dayStack', () => {
  test('the parts of a day add up to what it cost', () => {
    const stack = dayStack({ days, series }, 'namespace');
    expect(stack.map((p) => [p.name, p.values])).toEqual([['shop', [5, 3]], ['search', [2, 3]], ['Everything else', [1, 0]], ['Free room on nodes', [2, 1]]]);
    days.forEach((d, i) => expect(stack.reduce((sum, p) => sum + p.values[i], 0)).toBeCloseTo(d.cost));
  });

  test('workloads have their namespace, and their own colours', () => {
    const stack = dayStack({ days, series }, 'workload');
    expect(stack.slice(0, 2).map((p) => [p.name, p.namespace])).toEqual([['web', 'shop'], ['Load balancer, web', 'shop']]);
    expect(new Set(stack.map((p) => p.color)).size).toBe(stack.length);
  });

  test('nothing to split', () => {
    expect(dayStack({ days }, 'namespace')).toEqual([]); // one day, or an older backend
    expect(dayStack({ days, series: { namespaces: [{ namespace: 'shop', days: [10, 7] }], workloads: [] } }, 'namespace')).toEqual([]);
  });
});

test('largestOfDays is a namespace that would be one colour for most of the bars', () => {
  const gpu = { namespace: 'models', days: [6, 5] };
  const workloads = [{ kind: 'workload', namespace: 'models', name: 'chat', days: [6, 1] }, { kind: 'workload', namespace: 'models', name: 'images', days: [0, 4] }];
  expect(largestOfDays({ days, series: { namespaces: [gpu], workloads } })).toEqual({ namespace: 'models', held: 11, all: 17 });
  expect(largestOfDays({ days, series: { namespaces: [gpu], workloads: workloads.slice(0, 1) } })).toBeNull(); // nothing to tell apart
  expect(largestOfDays({ days, series })).toBeNull(); // 8 of 17
  expect(largestOfDays({ days })).toBeNull();
});

test('dayLegend is of one day, or of all', () => {
  const stack = dayStack({ days, series }, 'namespace');
  expect(dayLegend(stack, 1).map((p) => p.cost)).toEqual([3, 3, 0, 1]);
  expect(dayLegend(stack, -1).map((p) => p.cost)).toEqual([8, 5, 1, 3]);
});
