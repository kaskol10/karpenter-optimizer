import { describe, test, expect } from 'vitest';
import React from 'react';
import { render, screen } from '@testing-library/react';
import { GpuSummaryBadge, LeavingBadge, MetaLine, NotReadyBadge, PricingSourceLabel, gpuSummaryText, leavingText, nodeStateText, notReadyText } from './NodeBits';
import { topologyNodes } from '../test/fixtures';

describe('gpuSummaryText', () => {
  test('HAMi nodes report the GPU memory share and GPU pod count', () => {
    expect(gpuSummaryText(topologyNodes[0])).toBe('4x L40S · 50% GPU mem · 2 GPU pods');
  });

  test('whole-GPU nodes report allocation and memory', () => {
    const node = { gpuCapacity: 8, gpuAllocated: 3, gpuModel: 'H100', gpuMemTotalMiB: 655360, gpuMemAllocatedMiB: 245760 };
    expect(gpuSummaryText(node)).toBe('8x H100 (3/8) · 240/640 GiB');
  });

  test('unknown model and memory fall back to plain counts', () => {
    expect(gpuSummaryText({ gpuCapacity: 1, gpuAllocated: 1 })).toBe('1x GPU (1/1)');
    expect(gpuSummaryText({ gpuCapacity: 1, gpuAllocated: 1, gpuBusyPercent: 0 })).toBe('1x GPU (1/1) · worked less than 1% of the time (24 h)');
    expect(gpuSummaryText({ ...topologyNodes[0], gpuBusyPercent: 41.6 })).toBe('4x L40S · 50% GPU mem · 2 GPU pods · worked 42% of the time (24 h)');
  });
});

describe('nodes that are not ready', () => {
  const now = Date.parse('2026-01-01T12:00:00Z');

  test('says for how long', () => {
    expect(notReadyText({ since: '2026-01-01T11:59:30Z' }, now)).toBe('Not ready for under 1m');
    expect(notReadyText({ since: '2026-01-01T11:35:00Z' }, now)).toBe('Not ready for 25m');
    expect(notReadyText({ since: '2026-01-01T08:00:00Z' }, now)).toBe('Not ready for 4h');
    expect(notReadyText({ since: '2025-12-29T12:00:00Z' }, now)).toBe('Not ready for 3d');
    expect(notReadyText({ reason: 'KubeletNotReady' }, now)).toBe('Not ready');
  });

  test('nothing is shown while every node is ready', () => {
    const { container } = render(<NotReadyBadge node={{ name: 'a' }} />);
    expect(container).toBeEmptyDOMElement();
  });
});

describe('nodes that are being removed', () => {
  const now = Date.parse('2026-01-31T12:00:00Z');

  test('says for how long', () => {
    expect(leavingText('2026-01-31T11:59:30Z', now)).toBe('Being removed');
    expect(leavingText('2026-01-31T11:35:00Z', now)).toBe('Being removed for 25m');
    expect(leavingText('2026-01-31T08:00:00Z', now)).toBe('Being removed for 4h');
    expect(leavingText('2026-01-01T12:00:00Z', now)).toBe('Being removed for 30d');
  });

  test('the badge shows only on them', () => {
    const { container, rerender } = render(<LeavingBadge node={{ name: 'a' }} />);
    expect(container).toBeEmptyDOMElement();
    rerender(<LeavingBadge node={{ name: 'a', leavingSince: '2020-01-01T00:00:00Z' }} />);
    expect(screen.getByText(/^Being removed for \d+d$/)).toBeInTheDocument();
  });

  test('a node can be down and on its way out', () => {
    expect(nodeStateText({})).toBe('');
    expect(nodeStateText({ notReady: {}, leavingSince: 'unknown' })).toBe('Not ready, Being removed');
  });
});

describe('GpuSummaryBadge', () => {
  test('renders nothing for CPU-only nodes', () => {
    const { container } = render(<GpuSummaryBadge node={{ gpuCapacity: 0, gpuAllocated: 0 }} />);
    expect(container).toBeEmptyDOMElement();
  });

  test('renders the summary for GPU nodes', () => {
    render(<GpuSummaryBadge node={topologyNodes[1]} />);
    expect(screen.getByText('4x L40S · 53% GPU mem · 4 GPU pods')).toBeInTheDocument();
  });
});

describe('MetaLine', () => {
  test('joins the facts it has and skips missing ones', () => {
    render(<MetaLine items={['g6e.12xlarge', null, 'spot', '', undefined, 'eu-west-1a']} />);
    expect(screen.getByText(/g6e\.12xlarge/).textContent).toBe('g6e.12xlarge · spot · eu-west-1a');
  });

  test('renders nothing when every fact is missing', () => {
    const { container } = render(<MetaLine items={[null, '']} />);
    expect(container).toBeEmptyDOMElement();
  });
});

describe('PricingSourceLabel', () => {
  test.each([
    ['aws-pricing-api', 'AWS Pricing API'],
    ['spot-market', 'Spot market price'],
    ['spot-estimate', 'Spot estimated at 25% of on-demand'],
    ['hardcoded', 'Estimated (hardcoded)'],
    ['family-estimate', 'Estimated (family-based)'],
    ['ollama-cache', 'Estimated (cached)'],
    ['ollama', 'Estimated (LLM)'],
    ['something-new', 'Estimated'],
  ])('%s reads "%s"', (source, label) => {
    render(<PricingSourceLabel source={source} />);
    expect(screen.getByText(label)).toBeInTheDocument();
  });

  test('renders nothing without a source', () => {
    const { container } = render(<PricingSourceLabel source={undefined} />);
    expect(container).toBeEmptyDOMElement();
  });
});
