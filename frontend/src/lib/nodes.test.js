import { describe, expect, test } from 'vitest';
import { ageText, costOf, fullness, matchingPods, monthly, nodeMoney, podAmounts, podCost, podsByRequest, poolsOf, roomText, rooms, shortName, verdict, whereText } from './nodes';

const NOW = new Date('2030-01-10T12:00:00Z').getTime();
const pod = (name, cpu, memory, usage, extra = {}) => ({ namespace: 'shop', name, workloadType: 'deployment', requests: { cpuCores: cpu, memoryGiB: memory }, usage, ...extra });
const node = (name, extra = {}) => ({
  name, nodePool: 'general', instanceType: 'm7g.xlarge', capacityType: 'spot', zone: 'eu-west-1a', costPerHour: 0.1, creationTime: '2030-01-01T12:00:00Z',
  cpuUsage: { used: 2, allocatable: 4 }, memoryUsage: { used: 6, allocatable: 8 }, podCount: 2,
  pods: [pod('web-1', 0.5, 1, { cpuCores: 0.2, memoryGiB: 0.5 }), pod('db-1', 1.5, 5)], ...extra,
});

describe('nodes', () => {
  test('what a node costs, what its pods hold of it, and each pod', () => {
    const money = (v) => `$${v.toFixed(2)}`;
    const [a, b] = node('a').pods;
    expect([podAmounts(a), podAmounts(b)]).toEqual(['0.2 of 0.5 CPU, 0.5 of 1 GiB', '1.5 CPU, 5 GiB']);
    expect([10, 0, 0.001, undefined].map((costPerMonth) => podCost({ costPerMonth }, money))).toEqual(['$10.00', '$0.00', '<$0.01', '']);
    const pods = [{ ...a, costPerMonth: 13 }, { ...b, costPerMonth: 30 }];
    expect(nodeMoney(node('a', { pods }), money)).toEqual({ cost: '$73.00 a month', rest: 'Pods hold $43.00 of it by what they request, or use when that is more. $30.00 is free room.' });
    expect(nodeMoney(node('a', { pods, gpuCapacity: 1 }), money).rest).toBe('Pods with a GPU hold $43.00 of it, $30.00 is for GPU room nobody asked for.');
    // Not all its pods are listed, or none has a part: only the price.
    expect(nodeMoney(node('a', { pods, podCount: 3 }), money).rest).toBe('');
    expect(nodeMoney(node('a'), money).rest).toBe('');
    expect(nodeMoney(node('a', { costPerHour: undefined }), money)).toEqual({ cost: 'No price', rest: '' });
  });

  test('used, requested and allocatable, added up', () => {
    const [cpu, memory] = rooms([node('a'), node('b')]);
    expect(cpu).toMatchObject({ total: 8, requested: 4, used: 0.4, unit: 'cores' });
    expect(memory).toMatchObject({ total: 16, requested: 12, used: 1 });
    expect(roomText(cpu)).toEqual(['0.4 used', '4 requested', 'of 8 cores']);
    expect(rooms([node('a', { pods: [] })])[0].used).toBeNull();
    expect(roomText(rooms([node('a', { pods: [] })])[0])[0]).toBe(false);
    expect(fullness(node('a'))).toBe(0.75);
    expect(fullness({ pods: [] })).toBe(0);
  });

  test('names only nodes that are hardly needed', () => {
    const agent = pod('agent', 0.1, 0.1, null, { workloadType: 'daemonset' });
    const low = { cpuUsage: { used: 0.5, allocatable: 4 }, memoryUsage: { used: 1, allocatable: 8 } };
    expect(verdict(node('a'), NOW)).toBe('');
    expect(verdict(node('a', low), NOW)).toBe('Mostly free');
    expect(verdict(node('a', { pods: [agent], podCount: 1 }), NOW)).toBe('Runs only DaemonSets');
    expect(verdict(node('a', { pods: [agent], podCount: 5 }), NOW)).toBe(''); // not all of its pods are known
    ['notReady', 'leavingSince', 'gpuCapacity'].forEach((k) => expect(verdict(node('a', { ...low, [k]: 1 }), NOW)).toBe(''));
    expect(verdict(node('a', { ...low, creationTime: '2030-01-10T11:50:00Z' }), NOW)).toBe('');
    expect(verdict(node('a', { cpuUsage: undefined, memoryUsage: undefined }), NOW)).toBe('');
  });

  test('pools: the most expensive first, and only what matches', () => {
    const nodes = [node('b'), node('a', { costPerHour: 0.2 }), node('gpu-1', { nodePool: 'gpu', costPerHour: 5, podCount: 9 }), node('own', { nodePool: '', costPerHour: null })];
    expect(poolsOf(nodes).map((p) => [p.name, p.nodes.map((n) => n.name)])).toEqual([['gpu', ['gpu-1']], ['general', ['a', 'b']], ['', ['own']]]);
    expect(poolsOf(nodes)[1].cost).toBeCloseTo(219);
    expect(poolsOf(nodes, { text: 'GPU' })).toHaveLength(1);
    expect(poolsOf(nodes, { text: 'shop/db' })).toHaveLength(3);
    expect(poolsOf(nodes, { text: 'zzz' })).toEqual([]);
    ['free', 'pods', 'newest', 'nope'].forEach((sort) => expect(poolsOf(nodes, { sort })).toHaveLength(3));
    const own = poolsOf([node('w', { nodePool: '', nodeGroup: 'general' }), node('a')], { text: 'general' });
    expect(own.map((p) => [p.name, p.label])).toEqual([['general', 'general'], ['', 'Node group general']]);
    expect(costOf(nodes).unpriced).toBe(1);
    expect(monthly(nodes[3])).toBeNull();
  });

  test('finds pods with the regular expressions of the other pages, and says where they run', () => {
    const money = (v) => `$${v.toFixed(2)}`;
    const pods = [pod('web-1', 1, 1, undefined, { workloadName: 'web', costPerMonth: 10 }), pod('db-1', 1, 1, undefined, { workloadName: 'db', costPerMonth: 5 })];
    const nodes = [node('a', { pods }), node('b', { pods: pods.slice(0, 1) }), node('c', { pods: [] })];
    const names = (text) => matchingPods(nodes[0], text).map((p) => p.name);
    expect(['^shop/', '^web$', '^shop/db$', 'web|db', '^api'].map(names)).toEqual([['web-1', 'db-1'], ['web-1'], ['db-1'], ['web-1', 'db-1'], []]);
    expect(whereText(nodes, '^web$', money)).toBe('2 pods match and run on 2 of 3 nodes, where they hold $20.00 a month.');
    expect(whereText(nodes, '^db$', money)).toBe('1 pod matches and runs on 1 of 3 nodes, where it holds $5.00 a month.');
    expect(whereText([node('a')], 'web', money)).toBe('1 pod matches and runs on 1 of 1 node.'); // it has no price
    expect([whereText(nodes, 'zzz', money), whereText(nodes, ' ', money)]).toEqual(['', '']);
  });

  test('pods and names', () => {
    expect(podsByRequest(node('a')).map((p) => p.name)).toEqual(['db-1', 'web-1']);
    expect(matchingPods(node('a'), 'WEB')).toEqual([node('a').pods[0]]);
    expect(matchingPods(node('a'), ' ')).toEqual([]);
    expect(shortName('ip-10-0-0-1.example.internal')).toBe('ip-10-0-0-1');
    expect(['2030-01-10T11:50:00Z', '2030-01-10T02:00:00Z', '2030-01-01T12:00:00Z', ''].map((t) => ageText(t, NOW))).toEqual(['up 10 min', 'up 10 h', 'up 9 days', '']);
  });
});
