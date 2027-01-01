import { expect, test } from 'vitest';
import { groupByReason, holdLines, holdText, isStuck, makerNotes, totals } from './nodeHolds';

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

test('jobs that start all the time share a line', () => {
  const message = '120 pods started on it';
  expect(holdLines([
    { kind: 'restless', object: 'ci/poll', message }, { kind: 'budget', object: 'shop/db', covers: 1 }, { kind: 'spot-off', message: 'off' }, { kind: 'restless', object: 'ci/sync', message },
  ])).toEqual(['shop/db (for 1 pod)', message, 'Most often: ci/poll, ci/sync']);
  expect(holdLines([])).toEqual([]);
  expect(isStuck({ why: 'restless' })).toBe(true);
});

test('budgets of an operator are changed where it reads them', () => {
  const cluster = (name) => ({ group: 'postgresql.cnpg.io', kind: 'Cluster', name });
  const held = (object, maker) => ({ holds: [{ kind: 'budget', object, covers: 1, maker }] });
  expect(holdText(held('shop/orders-primary', cluster('orders')).holds[0])).toBe('shop/orders-primary (for 1 pod)'); // the name says it
  expect(holdText(held('shop/cache', { group: 'example.com', kind: 'Cache', name: 'sessions' }).holds[0])).toBe('shop/cache (for 1 pod), made by Cache sessions');
  expect(makerNotes([held('shop/web')])).toEqual([]);
  const notes = makerNotes([held('shop/orders-primary', cluster('orders')), held('shop/orders-primary', cluster('orders')), held('crm/db-primary', cluster('db')), held('shop/cache', { group: 'example.com', kind: 'Cache', name: 'sessions' })]);
  expect(notes).toHaveLength(2);
  expect(notes[0]).toMatch(/^2 of the budgets are made by CloudNativePG.*spec\.enablePDB: false/);
  expect(notes[1]).toMatch(/^1 of the budgets is made by another operator/);
});
