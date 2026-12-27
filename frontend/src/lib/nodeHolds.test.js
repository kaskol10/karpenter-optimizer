import { expect, test } from 'vitest';
import { groupByReason, holdText, isStuck, totals } from './nodeHolds';

const nodes = [
  { name: 'a', why: 'fits', costPerMonth: 50, freePerMonth: 5, holds: [] },
  { name: 'b', why: 'budget', costPerMonth: 40, freePerMonth: 10, holds: [] },
  { name: 'c', holds: [] },
  { name: 'd', why: 'from-a-newer-backend', costPerMonth: 7, holds: [] },
  { name: 'e', why: 'budget', holds: [] },
];

test('nodes go under their reason, what can be changed first', () => {
  const groups = groupByReason(nodes);
  expect(groups.map((g) => [g.id, g.nodes.map((n) => n.name).join(), g.cost])).toEqual([
    ['budget', 'b,e', 40], ['other', 'd', 7], ['fits', 'a', 50], ['', 'c', 0],
  ]);
  expect(groupByReason([])).toEqual([]);
});

test('only nodes Karpenter cannot touch count as stuck', () => {
  expect(nodes.map(isStuck)).toEqual([false, true, false, false, true]);
  expect(isStuck({ why: 'spot-off' })).toBe(false);
  expect(totals(nodes)).toEqual({ nodes: 5, stuck: 2, cost: 97, stuckCost: 40, stuckFree: 10 });
});

test('what holds a node', () => {
  expect(holdText({ kind: 'budget', object: 'shop/db', covers: 1 })).toBe('shop/db (for 1 pod)');
  expect(holdText({ kind: 'budget', object: 'shop/db', covers: 3 })).toBe('shop/db (for 3 pods)');
  expect(holdText({ kind: 'annotation', object: 'ops/job-1' })).toBe('ops/job-1');
  expect(holdText({ kind: 'other', message: 'Something new' })).toBe('Something new');
  expect(holdText({ kind: 'spot-off', message: 'SpotToSpotConsolidation is disabled' })).toBe('');
});
