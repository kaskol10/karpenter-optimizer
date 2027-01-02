import { describe, expect, test } from 'vitest';
import { foldSmall, gpuNote, largestOpen, mapBoxes, outOf100, nowNote, paceNotes, ranNote, percent, readableMap, sharedStarts, slices, spotGuessNote, tilesOf, treemap, workloadRows, holderCosts, realMonth, restText } from './costs';

const w = (name, used, idle, unmeasured = 0) => ({ name, usedPerMonth: used, idlePerMonth: idle, unmeasuredPerMonth: unmeasured, costPerMonth: used + idle + unmeasured });
const data = {
  costPerMonth: 100, usedPerMonth: 30, idlePerMonth: 30, unmeasuredPerMonth: 5, freePerMonth: 30, unusedVolumesPerMonth: 5, unsplitPerMonth: 0,
  namespaces: [
    { ...w('shop', 30, 10), unusedVolumesPerMonth: 5, workloads: [w('web', 25, 1), w('db', 5, 9)] },
    { ...w('', 0, 20, 5), unusedVolumesPerMonth: 0, workloads: [w('batch', 0, 20), w('probe', 0, 0, 5), w('nothing', 0, 0)] },
  ],
  freeRoom: [{ nodePool: 'general', costPerMonth: 30 }, { nodePool: '', costPerMonth: 0 }],
};

describe('costs', () => {
  test('slices leave out what has no amount', () => {
    expect(slices(data).map((s) => s.id)).toEqual(['used', 'idle', 'unmeasured', 'free', 'orphan']);
  });

  test('the map has every namespace and the free room, or one namespace', () => {
    expect(tilesOf(data, '').map((t) => [t.label, t.value])).toEqual([['shop', 45], ['Free room, general', 30], ['No namespace', 25]]);
    expect(tilesOf(data, 'shop').map((t) => [t.label, t.value])).toEqual([['web', 26], ['db', 14], ['Volumes no pod uses', 5]]);
    expect(tilesOf({ ...data, freeRoom: [{ nodePool: '', costPerMonth: 3 }] }, 'gone').at(-1).label).toBe('Free room, nodes without a NodePool');
    const groups = tilesOf({ ...data, namespaces: [], freeRoom: [{ nodePool: 'gpu', costPerMonth: 3 }, { nodePool: '', nodeGroup: 'gpu', costPerMonth: 2 }] }, '');
    expect(groups.map((t) => t.label)).toEqual(['Free room, gpu', 'Free room, node group gpu']);
    expect(groups.map((t) => t.short)).toEqual(['gpu', 'gpu']);
    expect(new Set(groups.map((t) => t.id)).size).toBe(2);
  });

  test('what is too small to name goes in one tile, with all its parts', () => {
    const tiles = tilesOf({ ...data, freeRoom: [{ nodePool: 'general', costPerMonth: 3 }] }, '');
    expect(foldSmall(tiles, 3)).toBe(tiles);
    const [first, rest] = foldSmall(tiles, 2);
    expect(first.label).toBe('shop');
    expect(rest).toMatchObject({ label: '2 smaller ones', value: 28, idle: 20, unmeasured: 5, free: 3 });
    expect(rest.small.map((t) => t.label)).toEqual(['No namespace', 'Free room, general']);
  });

  test('the map has as many boxes as can carry their name', () => {
    const tiles = Array.from({ length: 40 }, (_, i) => ({ id: i, label: `t${i}`, value: 40 - i }));
    const named = (t) => t.w >= 60 && t.h >= 30;
    const boxes = readableMap(tiles, 300, 400, named);
    expect(boxes.every(named)).toBe(true);
    expect(boxes.length).toBeGreaterThan(20); // square ones are 16
    const all = boxes.reduce((sum, t) => sum + t.value, 0);
    boxes.forEach((t) => expect((t.w * t.h) / (300 * 400)).toBeCloseTo(t.value / all, 6)); // still as large as it costs
    expect(boxes.at(-1).small).toHaveLength(41 - boxes.length);
    expect(readableMap(tiles.slice(0, 3), 300, 400, named)).toHaveLength(3);
    expect(readableMap(tiles, 300, 400, () => false)).toHaveLength(4);
  });

  test('the treemap gives each tile its share, inside the box and without overlap', () => {
    const tiles = [40, 25, 12, 9, 6, 5, 2, 1].map((value, id) => ({ id, value }));
    for (const [width, height] of [[900, 400], [300, 460]]) {
      const out = treemap(tiles, width, height);
      expect(out).toHaveLength(8);
      out.forEach((t) => {
        expect((t.w * t.h) / (width * height)).toBeCloseTo(t.value / 100, 6);
        expect(t.x).toBeGreaterThanOrEqual(0);
        expect(t.y).toBeGreaterThanOrEqual(0);
        expect(t.x + t.w).toBeLessThanOrEqual(width + 1e-6);
        expect(t.y + t.h).toBeLessThanOrEqual(height + 1e-6);
        out.filter((o) => o.id > t.id).forEach((o) => {
          const apart = o.x >= t.x + t.w - 1e-6 || t.x >= o.x + o.w - 1e-6 || o.y >= t.y + t.h - 1e-6 || t.y >= o.y + o.h - 1e-6;
          expect(apart).toBe(true);
        });
      });
    }
    expect(treemap([], 100, 100)).toEqual([]);
    expect(treemap(tiles, 0, 100)).toEqual([]);
  });

  test('a namespace that is most of the map is drawn as its workloads, in its place', () => {
    const named = (t) => t.w >= 60 && t.h >= 30;
    expect(largestOpen(data, tilesOf(data, ''))).toBeNull(); // 45 of 100
    const most = { ...data, freeRoom: [] };
    const tiles = tilesOf(most, '');
    expect(largestOpen(most, tiles)).toMatchObject({ tile: { namespace: 'shop' }, share: 45 / 70 });
    const [whole, other] = readableMap(tiles, 700, 400, named);
    const boxes = mapBoxes(most, tiles, 700, 400, named);
    expect(boxes.map((b) => [b.label, b.within])).toEqual([['web', 'shop'], ['db', 'shop'], ['Volumes no pod uses', 'shop'], ['No namespace', undefined]]);
    expect(boxes.at(-1)).toEqual(other);
    const inside = boxes.slice(0, 3);
    expect(inside.reduce((sum, b) => sum + b.w * b.h, 0)).toBeCloseTo(whole.w * whole.h);
    inside.forEach((b) => {
      expect(b.namespace).toBe('shop');
      expect((b.w * b.h) / b.value).toBeCloseTo((other.w * other.h) / other.value); // still as large as it costs
      expect(b.x >= whole.x - 1e-6 && b.x + b.w <= whole.x + whole.w + 1e-6).toBe(true);
    });
    const one = { ...most, namespaces: [{ ...most.namespaces[0], unusedVolumesPerMonth: 0, workloads: [w('web', 30, 10)] }] };
    expect(largestOpen(one, tilesOf(one, ''))).toBeNull(); // nothing to split
  });

  test('workloads by cost or by what is not used, of a namespace or by text', () => {
    expect(workloadRows(data).map((r) => r.name)).toEqual(['web', 'batch', 'db', 'probe']);
    expect(workloadRows(data, { sort: 'idle' }).map((r) => r.name)).toEqual(['batch', 'db', 'web']);
    expect(workloadRows(data, { namespace: 'shop' }).map((r) => r.name)).toEqual(['web', 'db']);
    expect(workloadRows(data, { text: 'SHOP/d' }).map((r) => r.name)).toEqual(['db']);
  });

  test('says no share when too much is not measured', () => {
    expect(outOf100(data)).toBe(30);
    expect(outOf100({ ...data, unmeasuredPerMonth: 20 })).toBeNull();
    expect(outOf100({ ...data, costPerMonth: 0 })).toBeNull();
    expect(outOf100({ ...data, usedPerMonth: 0, idlePerMonth: 0, unmeasuredPerMonth: 0 })).toBeNull();
  });

  test('GPUs that did nothing are held and not used', () => {
    const gpu = { ...w('llm', 1, 0), gpuIdlePerMonth: 60, costPerMonth: 61 };
    const all = { ...data, usedPerMonth: 31, gpuIdlePerMonth: 60, costPerMonth: 161, namespaces: [...data.namespaces, { ...gpu, name: 'models', unusedVolumesPerMonth: 0, workloads: [gpu] }] };
    expect(slices(all).map((s) => s.id)).toEqual(['used', 'idle', 'gpuIdle', 'unmeasured', 'free', 'orphan']);
    expect(workloadRows(all, { sort: 'idle' })[0].name).toBe('llm');
    expect(outOf100(all)).toBe(19);
    expect(tilesOf(all, 'models')[0]).toMatchObject({ label: 'llm', used: 1, gpuIdle: 60 });
  });

  test('percent', () => {
    expect([percent(1, 4), percent(1, 400), percent(0, 4), percent(1, 0)]).toEqual(['25%', '<1%', '0%', '0%']);
  });
});

test('spotGuessNote gives the range, and nothing with real prices', () => {
  const money = (v) => `$${v}`;
  const spotGuess = { nodes: 2, sharePercent: 40, lowPercent: 20, highPercent: 50, lowPerMonth: 80, highPerMonth: 110, marketOff: true };
  expect(spotGuessNote({ spotGuess }, money)).toBe('Likely between $80 and $110: the market price of 2 Spot nodes is not known. They count as 40% of the on-demand price, and most types cost 20% to 50%. Set SPOT_MARKET_URL to count current prices.');
  expect(spotGuessNote({ spotGuess: { ...spotGuess, nodes: 1, marketOff: false } }, money)).toMatch(/1 Spot node is not known\. It counts .* 50%\.$/);
  expect(spotGuessNote({}, money)).toBe('');
});

describe('paceNotes', () => {
  const money = (v) => `$${v}`;
  const month = { costPerMonth: 1000, newNodes: 1, newNodesPerMonth: 900 };
  const week = { from: '2030-01-01', to: '2030-01-07', days: 7, costPerMonth: 850 };
  test('nodes that just started, until a week is recorded', () => {
    expect(paceNotes(month, money)).toEqual(['$900 of it is for 1 node started in the last 24 hours, counted as if running all month. It costs less if it does not.']);
    expect(paceNotes({ ...month, newNodes: 2 }, money)[0]).toContain('2 nodes started in the last 24 hours, counted as if running all month. It costs less if they do not.');
    expect(paceNotes({ ...month, recorded: week }, money)).toEqual(['It really ran at $850 a month from Jan 1 to Jan 7, with the nodes that came and went.']);
  });
  test('a single day says so', () => {
    const notes = paceNotes({ ...month, recorded: { ...week, to: '2030-01-01', days: 1 } }, money);
    expect(notes[0]).toBe('It really ran at $850 a month on Jan 1, with the nodes that came and went. That is less than a whole week.');
    expect(notes).toHaveLength(2);
  });
  test('GPU nodes that do not run all day', () => {
    const gpuPace = { days: 7, costPerMonth: 450, nowPerMonth: 900, newPerMonth: 900 };
    const on = 'Closer to $550 a month: at the hours they ran in the last 7 days, the GPU nodes cost $450, not $900.';
    expect(paceNotes({ ...month, gpuPace }, money)).toEqual([on]);
    expect(paceNotes({ ...month, gpuPace, recorded: { ...week, days: 1 } }, money)).toEqual([on]);
    expect(paceNotes({ ...month, newNodesPerMonth: 960, newNodes: 3, gpuPace }, money)).toHaveLength(2); // others started too
    expect(paceNotes({ costPerMonth: 100, gpuPace: { ...gpuPace, nowPerMonth: 0, newPerMonth: 0 } }, money))
      .toEqual(['No GPU node runs now, so none is counted. At the hours they ran in the last 7 days they cost $450 a month, about $550 in all.']);
    expect(paceNotes({ ...month, gpuPace, recorded: week }, money)).toHaveLength(1); // a whole week is recorded
  });
  test('leaves the recorded days to the headline when now is far from them', () => {
    const far = { ...month, recorded: { ...week, costPerMonth: 400 } };
    expect(realMonth(far)).toBe(far.recorded);
    expect(paceNotes(far, money)).toEqual([]);
    expect(realMonth({ ...month, recorded: week })).toBeNull();
    expect(realMonth(month)).toBeNull();
    expect(holderCosts({ holders: [{ kind: 'workload', namespace: 'shop', name: 'web', costPerMonth: 5 }, { kind: 'free', costPerMonth: 9 }] })).toEqual({ 'shop/web': 5 });
    expect(holderCosts(null)).toEqual({});
  });
  test('one line for the recorded days and one for now', () => {
    const real = { costPerMonth: 1000, recorded: { ...week, days: 2, costPerMonth: 600 }, gpuPace: { days: 7, costPerMonth: 300, nowPerMonth: 900 }, gpu: { nodes: 1, measuredNodes: 1, costPerMonth: 900, busyPercent: 5 } };
    expect(paceNotes(real, money)).toEqual([]);
    expect(ranNote(real, money)).toBe('With the nodes that came and went. That is less than a whole week: with the GPU nodes at their hours of the last 7 days it is about $400.');
    expect(ranNote({ ...real, gpuPace: { ...real.gpuPace, costPerMonth: 490 } }, money)).toMatch(/a whole week\.$/); // next to the same
    expect(ranNote({ ...real, recorded: week }, money)).toBe('With the nodes that came and went.');
    expect(nowNote(real, money)).toBe('If the nodes of now ran all month, it would be $1000, $900 of it for 1 GPU node. The GPUs worked 5% of the time in the last 24 hours.');
    expect(nowNote({ ...real, gpu: { nodes: 2, costPerMonth: 900 } }, money)).toBe('If the nodes of now ran all month, it would be $1000, $900 of it for 2 GPU nodes.');
    expect(nowNote({ ...real, gpu: null }, money)).toBe('If the nodes of now ran all month, it would be $1000, without a GPU node.');
  });
  test('says nothing about small differences', () => {
    expect(paceNotes({ costPerMonth: 1000, newNodes: 1, newNodesPerMonth: 20, recorded: { ...week, costPerMonth: 980 } }, money)).toEqual([]);
    expect(paceNotes({ costPerMonth: 1000 }, money)).toEqual([]);
  });
});

test('gpuNote says what was measured, and nothing without it', () => {
  const money = (v) => `$${v}`;
  const gpu = { nodes: 1, measuredNodes: 1, costPerMonth: 900, busyPercent: 0.4 };
  expect(gpuNote({ gpu }, money)).toBe('$900 of it is for 1 GPU node. The GPUs worked less than 1% of the time in the last 24 hours.');
  expect(gpuNote({ gpu: { ...gpu, nodes: 3, measuredNodes: 2, busyPercent: 37.6 } }, money)).toBe('$900 of it is for 3 GPU nodes. The GPUs worked 38% of the time in the last 24 hours. Measured on 2 of the 3.');
  expect(gpuNote({ gpu: { ...gpu, busyPercent: undefined } }, money)).toBe('');
  expect(gpuNote({}, money)).toBe('');
});

describe('sharedStarts', () => {
  test('finds the start that names have in common, up to a dash', () => {
    expect(sharedStarts(['team-red', 'team-blue', 'team-blue-old', 'shop', 'team', 'team-red'])).toEqual({
      'team-red': 'team-', 'team-blue-old': 'team-',
    });
    expect(sharedStarts(['app-web-1', 'app-web-2', 'app-db', 'a-x', 'a-y', 'webs', 'website'])).toEqual({
      'app-web-1': 'app-web-', 'app-web-2': 'app-web-', 'app-db': 'app-',
    });
    expect(sharedStarts([])).toEqual({});
  });
});

test('load balancers are a part of the month and of their namespace', async () => {
  const { balancersOf, countedText, slices: cut, tilesOf: tiles, totalOf: total, recordedCosts: recorded } = await import('./costs');
  const ns = { name: 'gateway', workloads: [], costPerMonth: 0, unusedVolumesPerMonth: 0, loadBalancers: 2, loadBalancersPerMonth: 30 };
  const report = {
    namespaces: [ns], freeRoom: [], loadBalancersPerMonth: 36, storagePerMonth: 0,
    loadBalancers: [
      { namespace: 'gateway', name: 'b', type: 'LB-S', sharedBy: 1, costPerMonth: 10 }, { namespace: 'gateway', name: 'a', type: 'network', sharedBy: 1, costPerMonth: 20 },
      { namespace: 'shop', name: 'web', type: 'application', sharedBy: 3, costPerMonth: 6 }, { namespace: 'shop', name: 'none', type: '', sharedBy: 1, costPerMonth: null },
    ],
  };
  expect(total(ns)).toBe(30);
  expect(cut(report)).toEqual([{ id: 'balancer', label: 'Load balancers', value: 36 }]);
  expect(tiles(report, 'gateway')).toEqual([{ id: 'balancer', kind: 'balancer', label: 'Load balancers', value: 30 }]);
  expect(tiles(report)[0]).toMatchObject({ value: 30, balancer: 30 });
  expect(balancersOf(report).map((b) => `${b.name}: ${b.what}`)).toEqual(['a: Network Load Balancer', 'b: LB-S', 'web: Application Load Balancer, shared by 3 Ingresses']);
  expect(balancersOf({ loadBalancers: [{ namespace: 'shop', name: 'old', type: 'network', sharedBy: 1, costPerMonth: 18, empty: true }] })[0].what).toBe('Network Load Balancer, no pod behind it');
  expect(balancersOf(report, 'shop')).toHaveLength(1);
  expect(balancersOf({})).toEqual([]);
  expect([countedText(report), countedText({ ...report, storagePerMonth: 1 }), countedText({ ...report, storagePerMonth: 1 }, {}), countedText({})])
    .toEqual(['nodes and load balancers', 'nodes, volumes and load balancers', 'nodes and volumes', 'nodes only']);
  const past = recorded({ recorded: { costPerMonth: 5, holders: [{ kind: 'balancers', namespace: 'gateway', name: 'a', costPerMonth: 5 }] } });
  expect(past.namespaces[0]).toMatchObject({ name: 'gateway', loadBalancersPerMonth: 5, workloads: [] });
});

test('what the cluster costs besides workloads', () => {
  expect(restText({})).toBe('free room on nodes and volumes no pod uses');
  expect(restText({ loadBalancersPerMonth: 70, internetPerMonth: 9 })).toBe('free room on nodes, volumes no pod uses, load balancers and internet traffic');
});

describe('recorded days without load balancers', () => {
  const money = (v) => `$${Math.round(v)}`;
  const recorded = { from: '2030-01-01', to: '2030-01-03', days: 3, costPerMonth: 600, leftOut: { balancers: '2030-01-03', internet: '2030-01-03' } };
  const data = { costPerMonth: 690, loadBalancersPerMonth: 70, internetPerMonth: 10, storagePerMonth: 1, newNodesPerMonth: 0, recorded };

  test('they are no difference', () => expect(paceNotes(data, money)).toEqual([]));
  test('another difference is told, with what is not in it', () => {
    expect(paceNotes({ ...data, costPerMonth: 780 }, money)).toEqual(['It really ran at $600 a month from Jan 1 to Jan 3, with the nodes that came and went. Without load balancers and internet traffic, recorded since Jan 3. That is less than a whole week.']);
    expect(realMonth({ ...data, costPerMonth: 820 })).toBeNull();
    expect(realMonth({ ...data, costPerMonth: 900 })).toBe(recorded);
    expect(ranNote(data, money)).toBe('With the nodes that came and went. Without load balancers and internet traffic, recorded since Jan 3. That is less than a whole week.');
  });
  test('the title names them once they are in it', async () => {
    const { countedText } = await import('./costs');
    expect(countedText(data, recorded)).toBe('nodes and volumes');
    expect(countedText(data, { holders: [{ kind: 'balancers' }] })).toBe('nodes, volumes and load balancers');
  });
});

test('the free room of the last days is by NodePool or node group', async () => {
  const { recordedCosts: recorded, tilesOf: tiles } = await import('./costs');
  const past = recorded({ recorded: { costPerMonth: 9, holders: [{ kind: 'free', name: 'group/gpu', costPerMonth: 5 }, { kind: 'free', name: 'gpu', costPerMonth: 3 }, { kind: 'free', costPerMonth: 1 }] } });
  const drawn = tiles(past, '');
  expect(drawn.map((t) => [t.short, t.label])).toEqual([['gpu', 'Free room, node group gpu'], ['gpu', 'Free room, gpu'], ['no NodePool', 'Free room, nodes without a NodePool']]);
  expect(new Set(drawn.map((t) => t.id)).size).toBe(3);
});

test('the map of the last days is filled with what was really used', async () => {
  const { recordedCosts: recorded, tilesOf: tiles } = await import('./costs');
  const web = { kind: 'workload', namespace: 'shop', name: 'web', costPerMonth: 10, usedPerMonth: 2, measuredPerMonth: 8 };
  const blind = { kind: 'workload', namespace: 'shop', name: 'blind', costPerMonth: 5 };
  const past = recorded({ recorded: { costPerMonth: 15, holders: [web, blind] } });
  expect(past.knowsUse).toBe(true);
  expect(tiles(past, '')[0]).toMatchObject({ value: 15, used: 2, idle: 6, unmeasured: 7, held: undefined });
  expect(tiles(past, 'shop')[1]).toMatchObject({ label: 'blind', used: 0, idle: 0, unmeasured: 5 });
  const old = recorded({ recorded: { costPerMonth: 5, holders: [blind] } });
  expect(old.knowsUse).toBe(false);
  expect(tiles(old, '')[0]).toMatchObject({ held: 5, unmeasured: undefined });
});
