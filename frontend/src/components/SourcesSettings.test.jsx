import React from 'react';
import { render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, test, vi } from 'vitest';
import axios from 'axios';
import { SourcesSettings } from './SourcesSettings';

vi.mock('axios');

const source = (id, state, more) => ({ id, name: `Name of ${id}`, from: 'kubelet', state, ...more });

describe('SourcesSettings', () => {
  beforeEach(() => vi.clearAllMocks());

  test('a missing source says what to do', async () => {
    axios.get.mockResolvedValue({
      data: {
        prometheus: 'connected', historyDurable: true,
        sources: [source('use', 'found'), source('node-labels', 'missing', { missing: ['kube_node_labels'], hint: 'Set the allowlist.' }), source('nginx', 'not-found', { hint: 'Only if you use it.' })],
      },
    });
    render(<SourcesSettings />);
    expect(await screen.findByText(/1 of the sources that every cluster can have is missing/)).toBeInTheDocument();
    expect(screen.getByText('Set the allowlist.')).toBeInTheDocument();
    expect(screen.getByText('kube_node_labels')).toBeInTheDocument();
    expect(screen.getByText('Not found')).toBeInTheDocument();
    expect(screen.queryByText(/only in memory/)).not.toBeInTheDocument();
  });

  test('without Prometheus there is no list, and a history in memory is said', async () => {
    axios.get.mockResolvedValue({ data: { prometheus: 'not-configured', historyDurable: false, sources: [source('use', 'unknown')] } });
    render(<SourcesSettings />);
    expect(await screen.findByText(/Prometheus is not set/)).toBeInTheDocument();
    expect(screen.getByText(/only in memory/)).toBeInTheDocument();
    expect(screen.queryByText('Name of use')).not.toBeInTheDocument();
  });

  test('a Prometheus that does not answer is not the same as missing metrics', async () => {
    axios.get.mockResolvedValue({ data: { prometheus: 'not-answering', error: 'HTTP 503', historyDurable: true, sources: [source('use', 'unknown')] } });
    render(<SourcesSettings />);
    expect(await screen.findByText(/does not answer/)).toBeInTheDocument();
    expect(screen.getByText('HTTP 503')).toBeInTheDocument();
    expect(screen.getByText('Not known')).toBeInTheDocument();
  });

  test('a failure is said', async () => {
    axios.get.mockRejectedValue(new Error('boom'));
    render(<SourcesSettings />);
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not read');
  });
});
