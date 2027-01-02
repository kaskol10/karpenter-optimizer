import React from 'react';
import { expect, test } from 'vitest';
import { render } from '@testing-library/react';
import { FocusBanner } from './FocusBanner';

test('names the node, and the pod when there is one', () => {
  const banner = (focus) => render(<FocusBanner focus={focus} nodes={[]} loading />).container;
  expect(banner({ node: 'node-a' })).toHaveTextContent(/Focused on ?node-a/);
  expect(banner({ node: 'node-a', pod: 'shop/web-1' })).toHaveTextContent(/Focused on ?shop.web-1 ?on ?node-a/);
});
