import { describe, test, expect, vi } from 'vitest';
import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { ModelRow } from './ModelRow';
import { groupByModel } from '../../lib/servingModels';
import { modelCost } from '../../lib/servingCost';
import { servingPods } from '../../test/fixtures';

const llama = groupByModel([servingPods.r1, servingPods.r2, servingPods.r3])[0];

function renderRow(props = {}) {
  return render(
    <ModelRow group={llama} expanded={false} onToggle={vi.fn()} onSelectReplica={vi.fn()} {...props}>
      <p>cards</p>
    </ModelRow>,
  );
}

describe('ModelRow', () => {
  test('cost per 1M tokens with the hosted comparison and its inputs', () => {
    renderRow({ cost: modelCost(llama.replicas) });
    expect(screen.getByText('≈$1.24')).toBeInTheDocument();
    expect(screen.getByText('6.4× hosted $0.20')).toHaveClass('text-amber-700');
    fireEvent.click(screen.getByRole('button', { name: 'What is Per 1M tok, now?' }));
    expect(screen.getByText(/25% of the node’s GPUs × g6e.12xlarge at \$10.00\/h/)).toBeInTheDocument();
  });

  test('cheaper than hosted reads green', () => {
    const cost = { ...modelCost(llama.replicas), perMTok: 0.05 };
    renderRow({ cost });
    expect(screen.getByText('0.3× hosted $0.20')).toHaveClass('text-green-700');
  });

  test('without a hosted price: hourly cost; idle: no per-token figure', () => {
    const pods = llama.replicas.map((p) => ({ ...p, hostedPrice: null, tokensPerSec: 0 }));
    renderRow({ cost: modelCost(pods) });
    expect(screen.getByText('idle')).toBeInTheDocument();
    expect(screen.getByText('$7.50/h')).toBeInTheDocument();
  });

  test('hosted price without a mix shows the list prices', () => {
    const pods = llama.replicas.map((p) => ({ ...p, cost: null, promptTokensPerSec: null, generationTokensPerSec: null }));
    renderRow({ cost: modelCost(pods) });
    expect(screen.getByText('–')).toBeInTheDocument();
    expect(screen.getByText('hosted $0.13/$0.39')).toBeInTheDocument();
  });

  test('the last 7 days count and say what they cost; nothing is shown while they are read', () => {
    const week = { cost: 200, costPerMTok: 0.3, replicaHours: 80, inputTokens: 6e8, cachedTokens: 0, outputTokens: 6e7, requests: 100 };
    const cost = { ...modelCost(llama.replicas, week), hosted: null };
    const { unmount } = renderRow({ cost });
    expect(screen.getByText('≈$0.30')).toBeInTheDocument();
    expect(screen.getByText('$200 in 7 days')).toBeInTheDocument();
    expect(screen.getByText('Per 1M tok, 7d')).toBeInTheDocument();
    unmount();
    renderRow({ cost: { ...cost, loading: true } });
    expect(screen.getByText('…')).toBeInTheDocument();
    expect(screen.queryByText('≈$0.30')).not.toBeInTheDocument();
  });

  test('a model that makes video or sound has a price per request', () => {
    const pods = llama.replicas.map((p) => ({ ...p, hostedPrice: null }));
    const week = { cost: 80, costPerMTok: 0, replicaHours: 40, inputTokens: 0, cachedTokens: 0, outputTokens: 0, requests: 1600 };
    const { unmount } = renderRow({ cost: modelCost(pods, week) });
    expect(screen.getByText('Per request, 7d')).toBeInTheDocument();
    expect(screen.getByText('≈$0.050')).toBeInTheDocument();
    expect(screen.getByText('$80.00 for 1,600')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'What is Per request, 7d?' }));
    expect(screen.getByText(/Measured: 1,600 requests, \$0.050 each/)).toBeInTheDocument();
    unmount();
    renderRow({ cost: modelCost(pods, { ...week, requests: 0 }) });
    expect(screen.getByText('no requests')).toBeInTheDocument();
    expect(screen.getByText('Per 1M tok, 7d')).toBeInTheDocument();
  });

  test('no prices at all: no cost column', () => {
    const pods = llama.replicas.map((p) => ({ ...p, cost: null, hostedPrice: null }));
    renderRow({ cost: modelCost(pods) });
    expect(screen.queryByText(/Per 1M tok/)).not.toBeInTheDocument();
    renderRow();
    expect(screen.queryByText(/Per 1M tok/)).not.toBeInTheDocument();
  });

  test('headroom label and explanation', () => {
    renderRow({ headroom: { pct: null, reason: 'short-history' } });
    expect(screen.getByText('Headroom')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'What is Headroom?' }));
    expect(screen.getByText('Needs 30 minutes of serving history.')).toBeInTheDocument();
  });

  test('a gateway line says who reaches the model through LiteLLM', () => {
    const onOpenGateway = vi.fn();
    renderRow({
      gateway: { models: ['meta-llama/llama-3.3-70b-instruct'], minutes: null, teams: 2, apps: 1, requestsPerSec: 4.25, errorRatePct: 0.3 },
      onOpenGateway,
    });
    expect(screen.getByText(/· 2 teams · 1 app · 4.3 req\/s · 0.3% failed since the gateway started/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Open gateway' }));
    expect(onOpenGateway).toHaveBeenCalled();
  });

  test('no gateway, no line; a bare match shows the alias and what failed lately', () => {
    const { unmount } = renderRow();
    expect(screen.queryByText(/Via LiteLLM/)).not.toBeInTheDocument();
    unmount();
    renderRow({ gateway: { models: ['x', 'openai/x'], teams: 0, apps: 0, requestsPerSec: 0, requests: 58, errorRatePct: 2, minutes: 60 } });
    expect(screen.getByText(/Via LiteLLM as/)).toBeInTheDocument();
    expect(screen.getByText('x, openai/x')).toBeInTheDocument();
    expect(screen.getByText(/· 58 requests in the last hour · 2.0% failed$/)).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Open gateway' })).not.toBeInTheDocument();
  });
});
