import { describe, test, expect, vi, afterEach, beforeEach } from 'vitest';
import React from 'react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axios from 'axios';
import GatewayPage from './GatewayPage';

vi.mock('axios', () => ({ default: { get: vi.fn() } }));

const gateway = {
  pods: 2,
  online: true,
  inFlightRequests: 3,
  admissionQueued: 0,
  admissionRejected: 0,
  totalRequests: 1000,
  failedRequests: 4,
  errorRatePct: 0.4,
  spend: 12.5,
  models: [{ model: 'llama-70b', requestsTotal: 1000, spend: 12.5, apps: [], apiKeys: [], teams: [] }],
  apps: [{ name: 'chatbot', requestsTotal: 900, tokensTotal: 5000, tokensInput: 3000, tokensOutput: 2000, spend: 10 }],
  apiKeys: [],
  teams: [{ name: 'search', requestsTotal: 100, tokensTotal: 800, tokensInput: 500, tokensOutput: 300, spend: 2.5 }],
};

function route(gw) {
  axios.get.mockImplementation((url) => {
    if (url.endsWith('/serving/gateway')) return gw instanceof Error ? Promise.reject(gw) : Promise.resolve({ data: { gateway: gw } });
    return Promise.resolve({ data: { days: [] } });
  });
}

describe('GatewayPage', () => {
  beforeEach(() => window.history.replaceState(null, '', '/inference/gateway'));
  afterEach(() => vi.clearAllMocks());

  test('a gateway without metrics says how to turn them on, not that it is down', async () => {
    route({ pods: 1, online: false, metricsOff: 'It answers, but its metrics are off.' });
    render(<GatewayPage />);
    expect(await screen.findByText(/its metrics are off/)).toBeInTheDocument();
    expect(screen.queryByText('The gateway is not answering')).not.toBeInTheDocument();
  });

  test('a model that failed long ago does not look broken now', async () => {
    const model = { ...gateway.models[0], errorRatePct: 53.1, e2eP95Seconds: 55, recent: { totalRequests: 31, failedRequests: 0, errorRatePct: 0, e2eP95Seconds: 1.5 } };
    route({ ...gateway, recent: { minutes: 60, totalRequests: 31, failedRequests: 0, models: [] }, models: [model] });
    const { unmount } = render(<GatewayPage />);
    await userEvent.click(await screen.findByRole('button', { name: 'models' }));
    expect(screen.getByText(/latencies are of the last hour/)).toBeInTheDocument();
    expect(screen.getByText('1.50s')).toBeInTheDocument();
    expect(screen.getByText('31')).toBeInTheDocument();
    expect(screen.queryByText('53.1%')).not.toBeInTheDocument();
    unmount();
    route({ ...gateway, models: [{ ...model, recent: undefined }] });
    render(<GatewayPage />);
    await userEvent.click(await screen.findByRole('button', { name: 'models' }));
    expect(screen.getByText(/latencies are since the gateway's pods started/)).toBeInTheDocument();
    expect(screen.getByText('53.1%')).toBeInTheDocument();
  });

  test('failures and latencies are those of the last hour, not since the pods started', async () => {
    route({ ...gateway, errorRatePct: 12.7, e2eP95Seconds: 55, overheadP95Seconds: 9.75, recent: { minutes: 60, totalRequests: 400, failedRequests: 2, errorRatePct: 0.5, e2eP95Seconds: 4.2, overheadP95Seconds: 0.031, e2eRequests: 390, overheadRequests: 12, models: [] } });
    const { unmount } = render(<GatewayPage />);
    expect(await screen.findByText('Failed, last hour')).toBeInTheDocument();
    expect(screen.getByText('E2E p95, last hour')).toHaveAttribute('title', expect.stringContaining('timed in 390 of 400 requests'));
    expect(screen.getByText('4.20s')).toBeInTheDocument();
    expect(screen.getByText('0.031s')).toBeInTheDocument();
    expect(screen.getByText('timed in 12 of 400')).toBeInTheDocument();
    expect(screen.queryByText('timed in 390 of 400')).not.toBeInTheDocument();
    expect(screen.queryByText('55.00s')).not.toBeInTheDocument();
    expect(screen.getByText('$12.50 since start')).toBeInTheDocument();
    expect(screen.getByText('0.5%')).toBeInTheDocument();
    expect(screen.queryByText('12.7%')).not.toBeInTheDocument();
    unmount();
    route({ ...gateway, recent: { minutes: 7, totalRequests: 0, failedRequests: 0, models: [] } });
    const second = render(<GatewayPage />);
    expect(await screen.findByText('Failed, last 7 min')).toBeInTheDocument();
    expect(screen.getByText('E2E p95, last 7 min')).toBeInTheDocument();
    second.unmount();
    route({ ...gateway, overheadP95Seconds: 9.75 });
    render(<GatewayPage />);
    expect(await screen.findByText('Failed lately')).toBeInTheDocument();
    expect(screen.getByText('Overhead p95, since start')).toHaveAttribute('title', expect.stringContaining('since the gateway\'s pods started'));
    expect(screen.getByText('9.750s')).toBeInTheDocument();
  });

  test('shows the gateway card; the split is a URL param', async () => {
    route(gateway);
    render(<GatewayPage />);
    expect(await screen.findByText('chatbot')).toBeInTheDocument();
    await userEvent.click(screen.getByRole('button', { name: 'Team' }));
    expect(window.location.search).toBe('?split=team');
    expect(await screen.findByText('search')).toBeInTheDocument();
  });

  test('opens on the split that has names, and an empty one says what would fill it', async () => {
    route({ ...gateway, apps: [{ name: '(unattributed)', requestsTotal: 1000, tokensTotal: 5800, spend: 12.5 }] });
    render(<GatewayPage />);
    expect(await screen.findByText('search')).toBeInTheDocument();
    expect(window.location.search).toBe('');
    await userEvent.click(screen.getByRole('button', { name: 'App' }));
    expect(window.location.search).toBe('?split=app');
    expect(screen.getByText('(unattributed)')).toBeInTheDocument();
    expect(screen.getByText(/does not say which app a request is from/)).toBeInTheDocument();
  });

  test('the Flow view shows who sends what to which model', async () => {
    route(gateway);
    render(<GatewayPage />);
    await userEvent.click(await screen.findByRole('button', { name: 'flow' }));
    expect(window.location.search).toBe('?view=flow');
    expect(screen.getByRole('region', { name: 'Gateway flow' })).toBeInTheDocument();
  });

  test('explains when no gateway is found or the request fails', async () => {
    route(null);
    const { unmount } = render(<GatewayPage />);
    expect(await screen.findByText('No LiteLLM gateway detected')).toBeInTheDocument();
    unmount();
    route(new Error('down'));
    render(<GatewayPage />);
    expect(await screen.findByText('No LiteLLM gateway detected')).toBeInTheDocument();
  });

  test('says when the gateway pods do not answer', async () => {
    route({ pods: 2, online: false });
    render(<GatewayPage />);
    expect(await screen.findByText('The gateway is not answering')).toBeInTheDocument();
    expect(screen.getByText(/Found 2 LiteLLM pod/)).toBeInTheDocument();
  });
});
