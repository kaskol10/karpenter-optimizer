import React from 'react';
import { test, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import { CapacityWhatIf } from './CapacityWhatIf';

const base = {
  spotNodes: 0,
  onDemandNodes: 2,
  current: { perHour: 0.4, source: 'aws-pricing-api' },
  allSpot: { perHour: 0.2, source: 'spot-market' },
  allOnDemand: { perHour: 0.4, source: 'aws-pricing-api' },
  byType: [
    { instanceType: 'c6a.xlarge', spotNodes: 0, onDemandNodes: 2, spotPerHour: 0.1, onDemandPerHour: 0.2, interruption: { band: 3, label: '15-20%' } },
  ],
};

test('on-demand pool: the saving on Spot, with its risk', () => {
  render(<CapacityWhatIf whatIf={base} />);
  expect(screen.getByText('Now (2 on-demand)')).toBeInTheDocument();
  expect(screen.getByText('$146.00 less a month (−50%)')).toBeInTheDocument();
  expect(screen.getByText(/took back 15–20% of c6a\.xlarge last month/)).toBeInTheDocument();
  expect(screen.queryByText('All on-demand')).toBeNull();
});

test('Spot pool: what on-demand would add, without a Spot warning', () => {
  render(<CapacityWhatIf whatIf={{ ...base, spotNodes: 2, onDemandNodes: 0, current: base.allSpot }} />);
  expect(screen.getByText('$146.00 more a month (+100%)')).toBeInTheDocument();
  expect(screen.queryByText(/took back/)).toBeNull();
});

test('a missing price is said, and nothing to price renders nothing', () => {
  const noSpot = { ...base, allSpot: { perHour: null }, byType: [{ ...base.byType[0], spotPerHour: null, interruption: undefined }] };
  const { unmount } = render(<CapacityWhatIf whatIf={noSpot} />);
  expect(screen.getByText('n/a')).toBeInTheDocument();
  expect(screen.getByText('no price')).toBeInTheDocument();
  expect(screen.getByText('unknown')).toBeInTheDocument();
  unmount();
  expect(render(<CapacityWhatIf />).container).toBeEmptyDOMElement();
});
