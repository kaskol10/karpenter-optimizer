import { afterEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import { NeedsAttention } from './NeedsAttention';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const item = (n, extra = {}) => ({ id: `i${n}`, severity: 'warning', title: `item ${n}`, evidence: [`why ${n}`], basis: 'measured', action: `act ${n}`, path: `/cluster/topology?node=n${n}`, ...extra });
const serve = (data) => axios.get.mockResolvedValue({ data });

describe('NeedsAttention', () => {
  afterEach(() => vi.clearAllMocks());

  test('each item says what, why and where to act', async () => {
    serve({ items: [item(1, { severity: 'critical' }), item(2, { severity: 'saving', basis: 'estimated' })], checks: [{ name: 'Nodes', ok: true }] });
    const onOpenPath = vi.fn();
    render(<NeedsAttention onOpenPath={onOpenPath} />);
    expect(await screen.findByText('item 1')).toBeInTheDocument();
    expect(screen.getByText('why 1')).toBeInTheDocument();
    expect(screen.getByText('1 down, 1 to save on')).toBeInTheDocument();
    expect(screen.getByRole('img', { name: 'Down' })).toBeInTheDocument();
    expect(screen.getAllByText('Estimated')).toHaveLength(1);
    expect(screen.getByRole('link', { name: 'act 1' })).toHaveAttribute('href', '/cluster/topology?node=n1');
    await userEvent.click(screen.getByRole('link', { name: 'act 1' }));
    expect(onOpenPath).toHaveBeenCalledWith('/cluster/topology?node=n1');
  });

  test('the last list is there at once, with its age, while a new one is made', async () => {
    serve({ items: [item(1)], checks: [], refreshing: true, checkedAt: new Date(Date.now() - 20 * 60000).toISOString() });
    render(<NeedsAttention onOpenPath={() => {}} />);
    expect(await screen.findByText('item 1')).toBeInTheDocument();
    expect(screen.getByRole('status')).toHaveTextContent('From 20 minutes ago.');
  });

  test('long evidence can be opened, and what is down is never cut', async () => {
    const height = vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(200);
    serve({ items: [item(1, { severity: 'critical' }), item(2)], checks: [] });
    render(<NeedsAttention onOpenPath={() => {}} />);
    const more = await screen.findByRole('button', { name: 'More' });
    expect(screen.getByText('why 1').parentElement).not.toHaveClass('max-sm:line-clamp-3');
    expect(screen.getByText('why 2').parentElement).toHaveClass('max-sm:line-clamp-3');
    await userEvent.click(more);
    expect(screen.getByText('why 2').parentElement).not.toHaveClass('max-sm:line-clamp-3');
    await userEvent.click(screen.getByRole('button', { name: 'Less' }));
    expect(screen.getByRole('button', { name: 'More' })).toHaveAttribute('aria-expanded', 'false');
    height.mockRestore();
  });

  test('evidence that fits has no button', async () => {
    serve({ items: [item(1)], checks: [] });
    render(<NeedsAttention onOpenPath={() => {}} />);
    expect(await screen.findByText('why 1')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'More' })).not.toBeInTheDocument();
  });

  test('an empty list says what was checked and what was not', async () => {
    serve({ items: [], checks: [{ name: 'Nodes', ok: true }, { name: 'NodePool sizes', ok: false, note: 'still being worked out' }] });
    render(<NeedsAttention onOpenPath={() => {}} />);
    expect(await screen.findByText('Nothing needs attention')).toBeInTheDocument();
    expect(screen.getByText('Checked: Nodes.')).toBeInTheDocument();
    expect(screen.getByText('NodePool sizes: still being worked out')).toBeInTheDocument();
  });

  test('a long list is cut, and can be opened', async () => {
    serve({ items: Array.from({ length: 10 }, (_, n) => item(n)), checks: [] });
    render(<NeedsAttention onOpenPath={() => {}} />);
    await screen.findByText('item 0');
    expect(screen.queryByText('item 9')).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Show all 10' }));
    expect(screen.getByText('item 9')).toBeInTheDocument();
  });

  test('a failed check is an error, not an empty list', async () => {
    axios.get.mockRejectedValue(new Error('boom'));
    render(<NeedsAttention onOpenPath={() => {}} />);
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not check the cluster: boom');
    expect(screen.queryByText('Nothing needs attention')).not.toBeInTheDocument();
  });
});
