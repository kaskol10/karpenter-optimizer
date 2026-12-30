import { describe, test, expect } from 'vitest';
import { deploymentRows, deploymentState, fallbackShare, gatewayLineFor, normalizeModel, sameModel } from './gatewayOperator';

describe('model names', () => {
  test('normalizeModel drops a provider prefix only', () => {
    expect(normalizeModel('hosted_vllm/meta-llama/Llama-3.3-70B')).toBe('meta-llama/llama-3.3-70b');
    expect(normalizeModel('meta-llama/Llama-3.3-70B')).toBe('meta-llama/llama-3.3-70b');
    expect(normalizeModel(' Qwen ')).toBe('qwen');
    expect(normalizeModel('')).toBe('');
    expect(normalizeModel(null)).toBe('');
  });

  test('sameModel matches across prefixes and orgs', () => {
    expect(sameModel('hosted_vllm/meta-llama/Llama-3.3-70B', 'meta-llama/llama-3.3-70b')).toBe(true);
    expect(sameModel('openai/Llama-3.3-70B', 'meta-llama/Llama-3.3-70B')).toBe(true);
    expect(sameModel('llama-70b', 'meta-llama/Llama-3.3-70B')).toBe(false);
    expect(sameModel('', 'x')).toBe(false);
  });
});

describe('deployments', () => {
  test('states and their tones', () => {
    expect(deploymentState(0)).toEqual({ label: 'Healthy', tone: '' });
    expect(deploymentState(1).tone).toBe('warn');
    expect(deploymentState(2).label).toBe('Outage');
    expect(deploymentState(7).label).toBe('Unknown');
  });

  test('rows find the serving group they route to', () => {
    const groups = [{ model: 'meta-llama/Llama-3.3-70B', kvMax: 80 }];
    const rows = deploymentRows(
      [
        { model: 'hosted_vllm/meta-llama/Llama-3.3-70B', apiBase: 'http://a', state: 1 },
        { model: 'openai/gpt-4o', apiBase: '', state: 0 },
      ],
      groups,
    );
    expect(rows[0]).toEqual(expect.objectContaining({ label: 'Partial outage', tone: 'warn', serving: groups[0] }));
    expect(rows[1].serving).toBeNull();
    expect(deploymentRows()).toEqual([]);
  });

  test('fallbackShare', () => {
    expect(fallbackShare({ requests: 200, fallbacks: 5 })).toBe(2.5);
    expect(fallbackShare({ requests: 0, fallbacks: 5 })).toBeNull();
    expect(fallbackShare({ requests: 10 })).toBeNull();
    expect(fallbackShare(null)).toBeNull();
  });
});

describe('gatewayLineFor', () => {
  const gateway = {
    models: [
      {
        model: 'meta-llama/Llama-3.3-70B',
        requestsPerSec: 4.2,
        requestsTotal: 1000,
        failedRequests: 3,
        teams: [{ name: 'search' }, { name: 'ads' }, { name: '(unattributed)' }],
        apps: [{ name: 'bot' }],
      },
      { model: 'qwen' },
    ],
  };

  test('sums up the gateway model a served model is reached through', () => {
    const line = gatewayLineFor('meta-llama/Llama-3.3-70B', gateway);
    expect(line).toMatchObject({ models: ['meta-llama/Llama-3.3-70B'], teams: 2, apps: 1, requestsPerSec: 4.2, requests: 1000, minutes: null });
    expect(line.errorRatePct).toBeCloseTo(0.3);
    expect(gatewayLineFor('Qwen', gateway)).toEqual({ models: ['qwen'], teams: 0, apps: 0, requestsPerSec: null, requests: null, errorRatePct: null, minutes: null });
  });

  test('errors are the recent ones when they are known', () => {
    const line = (recent) => gatewayLineFor('qwen', { recent: { minutes: 60 }, models: [{ model: 'qwen', requestsTotal: 100, failedRequests: 53, recent }] });
    expect(line({ totalRequests: 9, failedRequests: 0 })).toMatchObject({ requests: 9, errorRatePct: 0, minutes: 60 });
    expect(line({ totalRequests: 0, failedRequests: 0 })).toMatchObject({ requests: 0, errorRatePct: null });
    expect(line(undefined)).toMatchObject({ errorRatePct: 53, minutes: null });
  });

  test('a server the gateway knows under two names counts both', () => {
    const line = gatewayLineFor('speech', {
      recent: { minutes: 60 },
      models: [
        { model: 'openai/speech', requestsPerSec: 0, teams: [{ name: 'ads' }], recent: { totalRequests: 0, failedRequests: 0 } },
        { model: 'speech', requestsPerSec: 0.5, teams: [{ name: 'ads' }, { name: 'search' }], recent: { totalRequests: 40, failedRequests: 1 } },
      ],
    });
    expect(line).toMatchObject({ models: ['openai/speech', 'speech'], teams: 2, requestsPerSec: 0.5, requests: 40, errorRatePct: 2.5 });
  });

  test('null when not behind the gateway', () => {
    expect(gatewayLineFor('mistral', gateway)).toBeNull();
    expect(gatewayLineFor('x', null)).toBeNull();
  });
});
