import React from 'react';
import { render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, test, vi } from 'vitest';
import axios from 'axios';
import { GoneNodes } from './GoneNodes';

vi.mock('axios');

describe('GoneNodes', () => {
  beforeEach(() => vi.clearAllMocks());

  test('each node that left, and why', async () => {
    axios.get.mockResolvedValue({ data: { deletions: [
      { nodeName: 'node-a', reason: 'Empty', lastSeen: '2026-01-10T11:30:00Z' },
      { nodeName: 'node-b', reason: 'SpotInterrupted', lastSeen: '2026-01-10T11:20:00Z' },
      { nodeName: 'node-c', lastSeen: '2026-01-10T11:10:00Z' },
      { nodeName: 'node-d', reason: 'Unhealthy', lastSeen: '2026-01-10T11:00:00Z' },
    ] } });
    render(<GoneNodes />);
    const rows = (await screen.findAllByRole('listitem')).map((li) => li.textContent);
    expect(rows[0]).toContain('No pod needed it any more.');
    expect(rows[1]).toContain('took its Spot capacity back');
    expect(rows[2]).toContain('Why is not known');
    expect(rows[3]).toContain('Unhealthy.');
  });

  test('none, and a failure', async () => {
    axios.get.mockResolvedValueOnce({ data: { deletions: [] } });
    const { unmount } = render(<GoneNodes />);
    expect(await screen.findByText('None in that time.')).toBeInTheDocument();
    unmount();
    axios.get.mockRejectedValueOnce(new Error('boom'));
    render(<GoneNodes />);
    expect(await screen.findByRole('alert')).toHaveTextContent('boom');
  });
});
