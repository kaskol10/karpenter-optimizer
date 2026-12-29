import { afterEach, expect, test, vi } from 'vitest';
import React from 'react';
import { act, render, screen, waitFor } from '@testing-library/react';
import axios from 'axios';
import GpuHours from './GpuHours';
import { hourLabel, level, quietText, week } from '../lib/gpuHours';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));
afterEach(() => vi.clearAllMocks());

const hour = (day, h, busyPercent = 0, topPercent = busyPercent) => ({ at: new Date(2030, 0, day, h).toISOString(), gpus: 2, busyPercent, topPercent });
const data = { currency: 'USD', days: 7, busyPercent: 12, gpuHours: 6, loading: false, hours: [hour(7, 3), hour(7, 4, 40), hour(9, 3)], quiet: [{ fromHour: 3, toHour: 6, days: 7, gpuHours: 42, costPerMonth: 600 }] };

test('a row per day, and the hours in which no GPU ever worked', async () => {
  axios.get.mockResolvedValue({ data });
  render(<GpuHours />);
  expect(await screen.findByText('The GPUs worked 12% of the time they ran')).toBeInTheDocument();
  expect(screen.getByText(/None ever worked from .* to .*, for up to \$600.00 a month/)).toBeInTheDocument();
  expect(screen.getAllByRole('row')).toHaveLength(4); // the hours, and three days
  expect(screen.getByRole('cell', { name: /04:00: 2 GPUs, worked 40% of the time/ })).toBeInTheDocument();
  expect(screen.getAllByRole('cell', { name: /did nothing/ })).toHaveLength(2);
});

test.each([
  ['without GPUs', () => axios.get.mockResolvedValue({ data: { ...data, hours: [] } })],
  ['when it cannot be read', () => axios.get.mockRejectedValue(new Error('404'))],
])('nothing %s', async (_, answer) => {
  answer();
  const { container } = render(<GpuHours />);
  await waitFor(() => expect(axios.get).toHaveBeenCalled());
  await act(async () => {}); // let the answer arrive
  expect(container).toBeEmptyDOMElement();
});

test('levels, labels and times', () => {
  expect([null, hour(1, 1), hour(1, 1, 0.5, 2), hour(1, 1, 20), hour(1, 1, 45), hour(1, 1, 60)].map(level)).toEqual([null, 0, 1, 2, 3, 4]);
  expect(hourLabel('Mon 7', 5, null)).toBe('Mon 7, 05:00: no GPU node');
  expect(hourLabel('Mon 7', 5, { ...hour(7, 5), gpus: 0.3 })).toBe('Mon 7, 05:00: 1 GPU, did nothing');
  expect(week([])).toEqual([]);
  const now = new Date(2030, 0, 7, 12);
  const utc = new Date(2030, 0, 7, 22).getUTCHours();
  expect(quietText({ fromHour: utc, toHour: (utc + 5) % 24 }, now)).toBe('from 22:00 to 03:00');
  expect(quietText({ fromHour: 0, toHour: 0 })).toBe('at any hour');
});
