import { describe, expect, test } from 'vitest';
import { largest, nodeStrips } from './nodeStrips';

const pod = (name, cpu, memory, usage, more = {}) => ({ namespace: 'shop', name, workloadName: name, requests: { cpuCores: cpu, memoryGiB: memory, ...more }, usage });
const node = (pods, more = {}) => ({ cpuUsage: { allocatable: 4, used: 3 }, memoryUsage: { allocatable: 16, used: 4 }, pods, ...more });

describe('nodeStrips', () => {
  test('one cell per workload, widest first, filled by real use', () => {
    const [cpu, memory] = nodeStrips(node([
      pod('web', 0.5, 1, { cpuCores: 0.1, memoryGiB: 2 }),
      pod('web', 0.5, 1, { cpuCores: 0.1, memoryGiB: 2 }),
      pod('db', 2, 2, { cpuCores: 1, memoryGiB: 1 }),
      pod('none', 0, 0, { cpuCores: 1, memoryGiB: 1 }),
    ]));
    expect(cpu.requested).toBe(0.75);
    expect(cpu.cells.map((c) => [c.key, c.share, c.used, c.over])).toEqual([['shop/db', 0.5, 0.5, false], ['shop/web', 0.25, 0.2, false]]);
    expect(memory.cells.find((c) => c.key === 'shop/web')).toMatchObject({ used: 1, over: true, title: 'shop/web: 4 used, 2 requested of 16 GiB' });
  });

  test('a workload with an unmeasured pod is not measured, and pods left out are one cell', () => {
    const [cpu] = nodeStrips(node([pod('web', 1, 1, { cpuCores: 0.5, memoryGiB: 1 }), pod('web', 1, 1)]));
    expect(cpu.cells[0].used).toBeNull();
    expect(cpu.cells[0].title).toBe('shop/web: 2 requested of 4 cores');
    expect(cpu.cells[1]).toMatchObject({ key: 'Other pods', share: 0.25 });
  });

  test('a pod filter fades the others', () => {
    const [cpu] = nodeStrips(node([pod('web', 1, 1), pod('db', 2, 1)]), (p) => p.name === 'web');
    expect(cpu.cells.map((c) => c.dim)).toEqual([true, false]);
  });

  test('GPUs: memory where it is known, else cards', () => {
    const shared = nodeStrips(node([pod('llm', 1, 1, undefined, { gpuMemMiB: 40960 })], { gpuCapacity: 1, gpuMemTotalMiB: 81920, gpuMemAllocatedMiB: 40960 }));
    expect(shared.map((s) => [s.label, s.requested])).toEqual([['CPU', 0.75], ['Mem', 0.25], ['GPU', 0.5]]);
    const whole = nodeStrips(node([pod('llm', 1, 1, undefined, { gpu: 1 })], { gpuCapacity: 1, gpuAllocated: 1 }));
    expect(whole[2].cells[0]).toMatchObject({ share: 1, title: 'shop/llm: 1 requested of 1 GPUs' });
    expect(largest(whole)).toBe('Most GPUs: shop/llm, 100%');
  });

  test('largest names who holds what runs out first', () => {
    expect(largest(nodeStrips(node([pod('web', 1, 3), pod('db', 2, 1)])))).toBe('Most CPU: shop/db, 50%');
    expect(largest(nodeStrips({ cpuUsage: { allocatable: 4 } }))).toBe('');
    expect(largest(nodeStrips({}))).toBe('');
  });
});
