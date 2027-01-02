import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest';
import React from 'react';
import { render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import RecommendationsPage from './RecommendationsPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const rec = {
  nodePoolName: 'general', hasRecommendation: true, capacityType: 'spot', risk: 'medium', riskReasons: ['Spot types to choose from: 3.'], interruption: '<5%',
  currentNodes: 7, recommendedNodes: 5, currentInstanceTypes: ['m5.xlarge (7)'], recommendedInstanceTypes: ['m6g.xlarge'], alternativeInstanceTypes: ['m7g.xlarge'],
  currentCPUUsed: 10, currentCPUCapacity: 20, recommendedTotalCPU: 12.5, currentMemoryUsed: 40, currentMemoryCapacity: 80, recommendedTotalMemory: 50,
  currentCost: 1, recommendedCost: 0.8, costSavings: 0.2, costSavingsPercent: 20, pricingSource: 'spot-market', usageWindow: 'p95 over 24h',
  patch: { path: 'spec.template.spec.requirements', before: 'requirements: []\n', after: 'requirements:\n- key: x\n' },
};
const data = {
  asOf: '2026-01-01T12:00:00Z', spotMarket: { source: 'spot.example' }, cost: { current: 1.5, recommended: 1.3, savings: 0.2 },
  nodePools: [{ nodePoolName: 'gpu', hasRecommendation: false, reasoning: 'GPU nodes are not resized.' }, rec],
};

describe('RecommendationsPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/optimize/recommendations'));
  afterEach(() => vi.clearAllMocks());

  test('before and after, risk, alternatives and where the numbers come from', async () => {
    axios.get.mockResolvedValue({ data });
    render(<RecommendationsPage />);
    expect(await screen.findByText('general')).toBeInTheDocument();
    expect(screen.getAllByText('$146.00 less a month')).toHaveLength(2);
    expect(screen.getByText(/NodePools cost \$1,095 a month now/)).toBeInTheDocument();
    expect(screen.getByText(/\$949.00 with these nodes/)).toBeInTheDocument();
    expect(screen.getByRole('row', { name: /^Cost a month/ })).toHaveTextContent('$730.00$584.00'); // $146 apart
    expect(screen.getByText('Medium risk')).toBeInTheDocument();
    expect(within(screen.getByRole('row', { name: /^Nodes/ })).getByText('5')).toBeInTheDocument();
    expect(screen.getByRole('row', { name: /^CPU/ })).toHaveTextContent('20.0 cores (50% requested)12.5 cores (80% requested)');
    expect(screen.getByText('Spot types to choose from: 3.')).toBeInTheDocument();
    expect(screen.getByText(/one for one: m7g.xlarge/)).toBeInTheDocument();
    expect(screen.getByText(/p95 over 24h/)).toBeInTheDocument();
    expect(screen.getByText(/Spot data: spot.example/)).toBeInTheDocument();
    expect(screen.getByText('GPU nodes are not resized.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /language model/ })).not.toBeInTheDocument();
  });

  test('a NodePool that comes and goes saves for the nodes it had on average', async () => {
    const ci = { ...rec, nodePoolName: 'ci', currentNodes: 1, average: { nodes: 0.0734, from: '2026-01-01', to: '2026-01-02', savePerMonth: 10.72, savePercent: 20 } };
    axios.get.mockResolvedValue({ data: { ...data, nodePools: [ci, rec] } });
    render(<RecommendationsPage />);
    expect(await screen.findByText('$10.72 less a month')).toBeInTheDocument();
    expect(screen.getByText('$156.72 less a month')).toBeInTheDocument();
    expect(screen.getByText(/come and go: 0.073 on average from Jan 1 to Jan 2, 1 now/)).toBeInTheDocument();
  });

  test('a NodePool with more nodes than usual saves against the usual number', async () => {
    const busy = { ...rec, currentNodes: 6, average: { nodes: 5, from: '2026-01-01', to: '2026-01-02', some: true, savePerMonth: 31.5, savePercent: 13 } };
    axios.get.mockResolvedValue({ data: { ...data, nodePools: [busy] } });
    render(<RecommendationsPage />);
    expect(await screen.findByText('$31.50 less a month', { selector: 'span' })).toBeInTheDocument();
    expect(screen.getByText('(13%)')).toBeInTheDocument();
    expect(screen.getByText(/Some of its nodes came in the last day: 5 on average from Jan 1 to Jan 2, 6 now/)).toHaveTextContent('less nodes that hold all its pods of now');
    expect(screen.getByRole('row', { name: /^Cost a month, on average/ })).toHaveTextContent('$242.31$210.81'); // $31.50 apart
    expect(screen.getByText(/NodePools cost \$607.31 a month, with the nodes they had on average/)).toBeInTheDocument(); // 1095 - 730 + 242.31
    expect(screen.getByText(/\$575.81 with these nodes/)).toBeInTheDocument();
  });

  test('the NodePool change can be read as a diff and copied', async () => {
    axios.get.mockResolvedValue({ data });
    const user = userEvent.setup();
    const writeText = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue();
    render(<RecommendationsPage />);
    await user.click(await screen.findByText('The change to the NodePool'));
    expect(screen.getByLabelText('NodePool change')).toHaveTextContent(/^- requirements: \[\]\+ requirements:\+ - key: x$/);
    await user.click(screen.getByRole('button', { name: 'Copy the new block' }));
    expect(writeText).toHaveBeenCalledWith(rec.patch.after);
    expect(await screen.findByRole('button', { name: 'Copied' })).toBeInTheDocument();
  });

  test('a nearly empty NodePool is not one to leave as it is', async () => {
    const idle = { nodePoolName: 'batch', hasRecommendation: false, nearlyEmpty: true, currentCost: 0.1, reasoning: 'It is nearly empty.' };
    axios.get.mockResolvedValue({ data: { ...data, nodePools: [idle, { ...idle, nodePoolName: 'odd', currentCostUnknown: true }, ...data.nodePools] } });
    const onOpenPath = vi.fn();
    render(<RecommendationsPage onOpenPath={onOpenPath} />);
    expect(await screen.findByText('Nearly empty')).toBeInTheDocument();
    const [batch, odd] = screen.getAllByRole('link', { name: 'See what runs there' }).map((l) => l.closest('li'));
    expect(batch).toHaveTextContent('batch: $73.00 a month');
    expect(odd).not.toHaveTextContent('a month');
    await userEvent.click(within(batch).getByRole('link'));
    expect(onOpenPath).toHaveBeenCalledWith('/cluster/topology?pool=batch');
    expect(screen.getByText('No change proposed')).toBeInTheDocument();
  });

  test('works out again and explains only when asked', async () => {
    axios.get.mockImplementation((url) => Promise.resolve({ data: url.endsWith('/recommendations') ? { recommendations: [{ nodePoolName: 'general', aiReasoning: 'because' }] } : data }));
    render(<RecommendationsPage canExplain />);
    await screen.findByText('general');
    expect(axios.get).toHaveBeenCalledTimes(1);
    await userEvent.click(screen.getByRole('button', { name: /language model/ }));
    expect(await screen.findByText('because')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Work out again' }));
    expect(axios.get).toHaveBeenLastCalledWith(expect.stringContaining('/savings'), { params: { refresh: true } });
  });

  test('while only a few types were compared it does not say that none is cheaper, and looks again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const none = { ...data, cost: { current: 1.5, recommended: 1.5, savings: 0 }, nodePools: [{ ...data.nodePools[0], fewTypes: 'loading' }] };
    axios.get.mockResolvedValueOnce({ data: none }).mockResolvedValue({ data });
    render(<RecommendationsPage />);
    expect(await screen.findByText('No cheaper setup found yet')).toBeInTheDocument();
    expect(screen.getByText(/still being downloaded/)).toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(30000);
    expect(await screen.findByText('general')).toBeInTheDocument();
    expect(screen.queryByText(/still being downloaded/)).not.toBeInTheDocument();
    vi.useRealTimers();
  });

  test('no Karpenter is not an error', async () => {
    axios.get.mockRejectedValue({ response: { data: { error: 'x', code: 'karpenter_not_found' } } });
    const onOpenPath = vi.fn();
    render(<RecommendationsPage onOpenPath={onOpenPath} />);
    expect(await screen.findByText('Recommendations need Karpenter')).toBeInTheDocument();
    expect(screen.getByRole('link', { name: 'What each workload could request' })).toHaveAttribute('href', '/optimize/requests');
    await userEvent.click(screen.getByRole('link', { name: 'Other ways to pay less' }));
    expect(onOpenPath).toHaveBeenCalledWith('/optimize/savings');
  });

  test('a page of a proxy in place of the answer still leaves a reason', async () => {
    axios.get.mockRejectedValue({ message: 'Request failed with status code 503', response: { status: 503, data: '<html>Unavailable</html>' } });
    render(<RecommendationsPage />);
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not work out the recommendations: Request failed with status code 503');
  });

  test('a failure is said', async () => {
    axios.get.mockRejectedValue(new Error('boom'));
    render(<RecommendationsPage />);
    expect(await screen.findByRole('alert')).toHaveTextContent('boom');
  });
});
