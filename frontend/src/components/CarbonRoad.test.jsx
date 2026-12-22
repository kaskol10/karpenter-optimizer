import React from 'react';
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import CarbonRoad from './CarbonRoad';

const parts = [
  { key: 's', label: 'Storage', kgCO2e: 6, kind: 'storage' },
  { key: 'm', label: 'chat', kgCO2e: 1.5, kind: 'compute', zoom: true },
  { key: 'i', label: 'Idle', kgCO2e: 0.5, kind: 'idle', zoom: true },
];
const stretch = (name) => screen.getByLabelText(new RegExp(`^${name}:`));

describe('CarbonRoad', () => {
  // Reduced motion: the views switch at once.
  beforeEach(() => vi.stubGlobal('matchMedia', () => ({ matches: true })));
  afterEach(() => vi.unstubAllGlobals());

  test('the trip, and the stretch under the mouse or the keyboard', () => {
    const { container } = render(<CarbonRoad parts={parts} zoomLabel="the GPU servers" />);
    expect(container.querySelectorAll('.carbon-stretch')).toHaveLength(3);
    expect(screen.getByText('The whole trip: 8.00 kg CO₂e')).toBeTruthy();
    expect(screen.getByText('Like driving a diesel car 37 km')).toBeTruthy();
    fireEvent.mouseEnter(stretch('Storage'));
    expect(screen.getByText('Storage: 6.00 kg CO₂e')).toBeTruthy();
    expect(screen.getByText('Like driving a diesel car 28 km, 75% of the trip')).toBeTruthy();
    expect(stretch('chat').style.opacity).toBe('0.25');
    fireEvent.mouseLeave(stretch('Storage'));
    fireEvent.focus(stretch('Idle'));
    expect(screen.getByText('Idle: 500 g CO₂e')).toBeTruthy();
  });

  test('side by side gives every stretch its figures', () => {
    const { container } = render(<CarbonRoad parts={parts} zoomLabel="the GPU servers" approx />);
    expect(container.textContent).not.toContain('28 km · ≈ 6.00 kg');
    fireEvent.click(screen.getByText('Side by side'));
    expect(container.textContent).toContain('28 km · ≈ 6.00 kg');
    expect(container.textContent).toContain('2.3 km · ≈ 500 g');
    fireEvent.click(screen.getByText('One trip'));
    expect(container.textContent).not.toContain('28 km · ≈ 6.00 kg');
  });

  test('zooms into a group from its stretch, and back', () => {
    const { container } = render(<CarbonRoad parts={parts} zoomLabel="the GPU servers" />);
    fireEvent.keyDown(stretch('chat'), { key: 'Enter' });
    expect(container.querySelectorAll('.carbon-stretch')).toHaveLength(2);
    expect(screen.getByText('the GPU servers: 2.00 kg CO₂e')).toBeTruthy();
    fireEvent.mouseEnter(stretch('chat'));
    expect(screen.getByText(/75% of this part/)).toBeTruthy();
    fireEvent.click(screen.getByText('← Whole trip'));
    expect(container.querySelectorAll('.carbon-stretch')).toHaveLength(3);
    fireEvent.click(stretch('Storage'));
    expect(container.querySelectorAll('.carbon-stretch')).toHaveLength(3);
  });

  test('no zoom without a group, nothing without carbon', () => {
    const { container, rerender } = render(<CarbonRoad parts={[parts[0]]} />);
    expect(screen.queryByText(/Zoom into/)).toBeNull();
    rerender(<CarbonRoad parts={[]} />);
    expect(container.innerHTML).toBe('');
  });

  test('moves between the views when motion is welcome', async () => {
    vi.stubGlobal('matchMedia', () => ({ matches: false }));
    const { container } = render(<CarbonRoad parts={parts} zoomLabel="the GPU servers" />);
    fireEvent.click(screen.getByText('Side by side'));
    await vi.waitFor(() => expect(container.textContent).toContain('28 km · 6.00 kg'), { timeout: 3000 });
  });
});
