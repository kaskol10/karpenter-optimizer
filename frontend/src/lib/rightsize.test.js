import { describe, expect, test } from 'vitest';
import { poolText, readFits, rightsizeText, withRooms } from './rightsize';

const money = (v) => `$${v.toFixed(2)}`;
const data = {
  loading: false, days: 5, nodes: 4, spareNow: { nodes: 1, costPerMonth: 40 }, spareAfter: { nodes: 2, costPerMonth: 90 },
  workloads: [{ namespace: 'shop', name: 'web', roomPerMonth: 20 }, { namespace: 'shop', name: 'web', roomPerMonth: 5 }, { namespace: 'shop', name: 'db', roomPerMonth: 60 }],
};

describe('right-sizing', () => {
  test('waits for every day, and needs a whole one', () => {
    expect(readFits({ ...data, loading: true })).toBeNull();
    expect(readFits({ ...data, days: 0 })).toBeNull();
    expect(readFits({ workloads: [] })).toBeNull();
    expect(readFits(undefined)).toBeNull();
  });

  test('only the nodes that right-sizing adds are its saving', () => {
    const fits = readFits(data);
    expect(fits).toMatchObject({ room: 85, nodes: 1, saved: 50 });
    expect(rightsizeText(fits, money)).toEqual({
      title: 'Right-sized, 1 node could go: about $50.00 less a month',
      detail: 'Workloads would give back room worth $85.00 a month. Only a node that goes lowers the bill; the rest stays as free room.',
    });
    expect(rightsizeText({ ...fits, nodes: 2, saved: 0 }, money).title).toBe('Right-sized, 2 nodes could go');
  });

  test('without a node that goes the bill stays the same', () => {
    const fits = readFits({ ...data, spareAfter: data.spareNow });
    expect(fits).toMatchObject({ nodes: 0, saved: 0 });
    expect(rightsizeText(fits, money).detail).toMatch(/the bill would stay the same/);
    expect(rightsizeText(readFits({ ...data, nodes: 0, spareAfter: data.spareNow }), money).detail).toMatch(/no node here is in one/);
  });

  test('other nodes, once the requests fit', () => {
    const web = { name: 'web', nodes: 5, toNodes: 3, toType: 'm7g.xlarge', savePerMonth: 90, alreadyPerMonth: 40, podsPerNode: 64, maxPods: 58 };
    const fits = readFits({ ...data, spareAfter: data.spareNow, pools: [web, { ...web, name: 'ops', savePerMonth: 10 }] });
    expect(rightsizeText(fits, money).title).toBe('Right-sized, and then on other nodes: about $100.00 less a month');
    expect(poolText(web, money)).toBe('NodePool web: 3 × m7g.xlarge instead of 5 nodes, for about $90.00 less a month, if each may take 64 pods: the limit is 58. $40.00 of it needs no other requests.');
    expect(poolText({ ...web, nodes: 1, alreadyPerMonth: 0, podsPerNode: undefined }, money)).toBe('NodePool web: 3 × m7g.xlarge instead of 1 node, for about $90.00 less a month.');
  });

  test('withRooms puts the room on the workloads', () => {
    const costs = { namespaces: [{ name: 'shop', workloads: [{ name: 'web' }, { name: 'cron' }] }] };
    expect(withRooms(costs, readFits(data)).namespaces[0].workloads).toEqual([{ name: 'web', roomPerMonth: 25 }, { name: 'cron', roomPerMonth: 0 }]);
    expect(withRooms(costs, null)).toBe(costs);
  });
});
