import { describe, test, expect, vi, afterEach } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import { DayTooltip, GatewayCostHistory } from './GatewayCostHistory';
import { usageByDay } from '../../lib/gatewayHistory';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const names = ['web', 'search', 'mobile', 'data', 'support', 'legal', 'press'];
const days = names.flatMap((value, i) => [
  { day: '2026-03-01', value, spend: 70 - i * 10, tokens: 1000 },
  ...(i === 6 ? [] : [{ day: '2026-03-02', value, spend: i === 1 ? 90 : 1, tokens: 1000 }]),
]);

describe('GatewayCostHistory', () => {
  afterEach(() => vi.clearAllMocks());

  test('says the total, the largest five with their share, and the largest of each day', async () => {
    axios.get.mockResolvedValue({ data: { days } });
    render(<GatewayCostHistory split="team" splitLabel="Team" />);
    expect(await screen.findByText('$375.00 on 2 days')).toBeInTheDocument();
    expect(screen.getByText(/at the prices LiteLLM has/)).toBeInTheDocument();
    const legend = within(screen.getByRole('list', { name: 'Usage per team' }));
    expect(legend.getAllByRole('button').map((b) => b.textContent)).toEqual([
      'search$150.00 · 40%', 'web$71.00 · 19%', 'mobile$51.00 · 14%', 'data$41.00 · 11%', 'support$31.00 · 8%', '2 others$31.00 · 8%',
    ]);
    const cells = screen.getAllByRole('row').map((r) => r.textContent);
    expect(cells[0]).toContain('Largest team');
    expect(cells[1]).toContain('search 95%');
    expect(cells[2]).toContain('web 25%');
    await userEvent.click(screen.getByRole('button', { name: 'tokens' }));
    expect(screen.getByText('13k tokens on 2 days')).toBeInTheDocument();
  });

  test('one of the others can be followed, and let go', async () => {
    axios.get.mockResolvedValue({ data: { days } });
    render(<GatewayCostHistory split="team" splitLabel="Team" />);
    await userEvent.click(await screen.findByRole('button', { name: /2 others/ }));
    await userEvent.click(screen.getByRole('button', { name: 'press' }));
    expect(screen.getByText(/press: \$10\.00, used on 1 of 2 days, \$10\.00 on each/)).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: /press/, pressed: true }));
    expect(screen.getByText(/Select one to follow that team/)).toBeInTheDocument();
  });

  test('a single name has no legend and no column of its own', async () => {
    axios.get.mockResolvedValue({ data: { days: [{ day: '2026-03-01', value: '(unattributed)', spend: 2, tokens: 10 }] } });
    render(<GatewayCostHistory />);
    expect(await screen.findByText('$2.00 on 1 day')).toBeInTheDocument();
    expect(screen.queryByText(/Largest app/)).not.toBeInTheDocument();
    expect(screen.queryByRole('list')).not.toBeInTheDocument();
  });

  test('says when the history cannot be read', async () => {
    axios.get.mockRejectedValue(new Error('down'));
    render(<GatewayCostHistory />);
    expect(await screen.findByText('history unavailable: down')).toBeInTheDocument();
  });

  test('the tooltip has every series of the day with its share', () => {
    const { rows, series } = usageByDay(days, { follow: 'press', today: '2026-03-01' });
    const { container, rerender } = render(<DayTooltip active payload={[{ payload: rows[0] }]} series={series} fmt={(v) => `$${v}`} />);
    expect(container.querySelectorAll('p')).toHaveLength(9);
    expect(screen.getByText('today, so far')).toBeInTheDocument();
    expect(screen.getByText('press').parentElement).toHaveTextContent('press$104%');
    expect(container).not.toHaveTextContent('NaN');
    rerender(<DayTooltip active={false} payload={[]} series={series} fmt={String} />);
    expect(container).toBeEmptyDOMElement();
  });
});
