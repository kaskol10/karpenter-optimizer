import { expect, test } from 'vitest';
import { spareNodes, whyNodes } from './nodeWhy';

const costs = {
  spare: { nodes: 7, names: ['a', 'b', 'c', 'd', 'e', 'f', 'g'] },
  namespaces: [
    { name: 'shop', workloads: [{ name: 'big', keeps: { nodes: 1, names: ['x', 'y'] } }, { name: 'web' }, { name: 'swap', keeps: { nodes: 1 } }] },
    { name: 'ci', workloads: [{ name: 'one', keeps: { nodes: 1, names: ['y'] } }, { name: 'two', keeps: { nodes: 1, names: ['y'] } }] },
  ],
};
const holds = {
  nodes: [
    { name: 'a', why: 'budget', holds: [{ kind: 'budget', object: 'shop/db', covers: 1 }, { kind: 'spot-off', message: 'off' }] },
    { name: 'b', why: 'annotation', holds: [{ kind: 'annotation', object: 'ci/job-1' }] },
    { name: 'c', why: 'policy', holds: [{ kind: 'policy', message: 'x' }] },
    { name: 'f', why: 'restless', holds: [{ kind: 'restless', object: 'ci/poll', message: 'm' }, { kind: 'restless', object: 'ci/sync', message: 'm' }] },
    { name: 'g', holds: [] },
    { name: 'd', why: 'spot-off', holds: [{ kind: 'spot-off', message: 'off' }] },
  ],
};

test('says why each node is there, or that it could go', () => {
  const why = whyNodes(costs, holds);
  expect(why.get('a')).toBe('Its pods fit on the other nodes. It stays because of the disruption budget shop/db (for 1 pod).');
  expect(why.get('b')).toBe('Its pods fit on the other nodes. It stays because of a pod that asks not to be moved: ci/job-1.');
  expect(why.get('c')).toBe('Its pods fit on the other nodes. It stays because of its NodePool: consolidation is off.');
  expect(why.get('d')).toBe('Its pods fit on the other nodes. That is by requests: Karpenter looked at it in the last hours and found that they need a new node in its place.');
  expect(why.get('g')).toBe('Its pods fit on the other nodes. Nothing Karpenter named lately keeps it, so it may go by itself.');
  expect(why.get('e')).toBe('Its pods fit on the other nodes.');
  expect(why.get('x')).toBe('Could go without shop/big.');
  expect(why.get('y')).toBe('Could go without shop/big or ci/one or 1 more.');
  expect(why.get('f')).toBe('Its pods fit on the other nodes. It stays because of the pods that start on it all the time: ci/poll and ci/sync.');
  expect(why.size).toBe(9);
});

test('says nothing when it is not known', () => {
  expect(whyNodes(null, null).size).toBe(0);
  expect(spareNodes({ namespaces: [] })).toEqual([]);
  const blocked = whyNodes({ spare: { names: ['a'] } }, { nodes: [{ name: 'a', why: 'blocked', holds: [{ kind: 'blocked', message: 'x' }] }] });
  expect(blocked.get('a')).toBe('Its pods fit on the other nodes. It stays because of what Karpenter names under Disruptions.');
});

test('a node of a node group does not go by itself', () => {
  const why = whyNodes({ spare: { names: ['a', 'w'], groups: [{ name: 'workers', nodes: 1, names: ['w'] }] } }, null);
  expect(why.get('a')).toBe('Its pods fit on the other nodes.');
  expect(why.get('w')).toBe('By what they request, its pods fit on the other nodes of node group workers. Look at Requests before you make it smaller.');
});
