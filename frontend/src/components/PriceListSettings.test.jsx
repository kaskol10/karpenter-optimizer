import React from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, test } from 'vitest';
import { PriceListSettings } from './PriceListSettings';

describe('PriceListSettings', () => {
  test('says whose prices, and that they are of the nodes', () => {
    render(<PriceListSettings pricing={{ provider: 'scaleway', location: 'nl-ams-1', currency: 'EUR', from: 'nodes' }} />);
    expect(screen.getByText('Scaleway, nl-ams-1, in EUR')).toBeInTheDocument();
    expect(screen.getByText('Where most of the nodes run.')).toBeInTheDocument();
  });

  test('says when they are not of where the nodes run', () => {
    render(<PriceListSettings pricing={{ provider: 'aws', location: 'eu-west-1', currency: 'USD', from: 'settings', warning: 'The nodes run in us-east-2.' }} />);
    expect(screen.getByText('The nodes run in us-east-2.')).toBeInTheDocument();
  });
});
