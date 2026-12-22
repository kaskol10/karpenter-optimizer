import React from 'react';
import { describe, test, expect } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import CarbonScene from './CarbonScene';

const views = [
  { value: 'product', label: 'Products', noun: 'product', parts: [{ key: 'a', label: 'Storage', kgCO2e: 6 }, { key: 'b', label: 'Idle', kgCO2e: 2, muted: true }] },
  { value: 'model', label: 'Models', parts: [] },
  { value: 'day', label: 'Day by day', chronological: true, parts: [{ key: 'd1', label: '03-01', kgCO2e: 1 }, { key: 'd2', label: '03-02', kgCO2e: 7 }] },
];

describe('CarbonScene', () => {
  test('one bubble per part, the gas volume, and exact figures in the list', () => {
    const { container } = render(<CarbonScene views={views} color="#0f766e" />);
    expect(container.querySelectorAll('.carbon-bubble')).toHaveLength(2);
    expect(screen.getByText('All bubbles: 8.00 kg CO₂e')).toBeTruthy();
    expect(screen.getByText('Like driving a diesel car 37 km. As a gas it fills 4.4 m³.')).toBeTruthy();
    expect(screen.getByText(/carbon of one product.*not what a person\s+emits/s)).toBeTruthy();
    expect(screen.getByText('6.00 kg · 75%')).toBeTruthy();
    expect(screen.queryByText('Models')).toBeNull(); // nothing to show there
    fireEvent.mouseEnter(container.querySelectorAll('.carbon-bubble')[0]);
    expect(screen.getByText('Storage: 6.00 kg CO₂e')).toBeTruthy();
    expect(screen.getByText('Like driving a diesel car 28 km. As a gas it fills 3.3 m³.')).toBeTruthy();
  });

  test('switches view, and marks an estimate everywhere', () => {
    render(<CarbonScene views={views} color="#d97706" approx />);
    fireEvent.click(screen.getByText('Day by day'));
    expect(screen.getByText('≈ 7.00 kg · 88%')).toBeTruthy();
    expect(screen.getByText('↻ Replay')).toBeTruthy();
    expect(screen.getByText('All bubbles: ≈ 8.00 kg CO₂e')).toBeTruthy();
  });

  test('draws nothing without carbon', () => {
    const { container } = render(<CarbonScene views={[views[1]]} color="#000" />);
    expect(container.innerHTML).toBe('');
  });
});
