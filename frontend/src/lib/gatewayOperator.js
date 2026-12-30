// Joins the LiteLLM gateway to the model servers behind it, for the
// operator panels: deployment state (Prometheus) next to each backend's
// vLLM/sglang replicas (/serving), and a gateway line on Serving model rows
// (/serving/gateway). Pure so it is tested on its own.

// LiteLLM provider prefixes on model names ("hosted_vllm/meta-llama/…").
const PROVIDERS = new Set([
  'hosted_vllm',
  'vllm',
  'openai',
  'custom_openai',
  'text-completion-openai',
  'sglang',
  'ollama',
  'ollama_chat',
  'huggingface',
  'together_ai',
  'azure',
  'bedrock',
  'vertex_ai',
  'anthropic',
]);

// normalizeModel lowercases a model name and drops a LiteLLM provider prefix.
export function normalizeModel(name) {
  if (!name) return '';
  const lower = String(name).trim().toLowerCase();
  const slash = lower.indexOf('/');
  if (slash > 0 && PROVIDERS.has(lower.slice(0, slash))) return lower.slice(slash + 1);
  return lower;
}

const lastSegment = (n) => n.slice(n.lastIndexOf('/') + 1);

// sameModel: equal once normalized, or the same name after the last "/"
// ("meta-llama/Llama-3.3-70B-Instruct" vs "Llama-3.3-70B-Instruct").
export function sameModel(a, b) {
  const x = normalizeModel(a);
  const y = normalizeModel(b);
  if (!x || !y) return false;
  return x === y || lastSegment(x) === lastSegment(y);
}

export const DEPLOYMENT_STATES = {
  0: { label: 'Healthy', tone: '' },
  1: { label: 'Partial outage', tone: 'warn' },
  2: { label: 'Outage', tone: 'bad' },
};

export function deploymentState(state) {
  return DEPLOYMENT_STATES[Math.round(state)] || { label: 'Unknown', tone: '' };
}

// deploymentRows pairs each LiteLLM deployment with the serving model group
// (from groupByModel) it routes to, when one runs in the cluster.
export function deploymentRows(deployments = [], groups = []) {
  return deployments.map((d) => ({
    ...d,
    ...deploymentState(d.state),
    serving: groups.find((g) => sameModel(d.model, g.model)) || null,
  }));
}

// fallbackShare is the share of requests to a model alias that needed a
// fallback, as a percentage (null without requests or fallback data).
export function fallbackShare(m) {
  if (!m?.requests || m.fallbacks == null) return null;
  return (m.fallbacks / m.requests) * 100;
}

// whenOf says how far back the recent numbers of the gateway go.
export const whenOf = ({ minutes }) => (minutes >= 60 ? 'last hour' : `last ${minutes} min`);

const realName = (x) => x.name && x.name !== '(unattributed)';

const add = (list, key) => (list.every((x) => x[key] == null) ? null : list.reduce((sum, x) => sum + (x[key] ?? 0), 0));

// gatewayLineFor sums up how a served model is reached through the gateway:
// {models, teams, apps, requestsPerSec, requests, errorRatePct, minutes}. The
// gateway can know one server under more than one name, and all count. The
// requests and errors are those of the last minutes, or since the start
// (minutes: null) without them. null when the model is not behind the gateway
// (or there is no gateway).
export function gatewayLineFor(servedModel, gateway) {
  const found = (gateway?.models || []).filter((x) => sameModel(x.model, servedModel));
  if (found.length === 0) return null;
  const recent = found.every((m) => m.recent);
  const counts = found.map((m) => ({ total: recent ? m.recent.totalRequests : m.requestsTotal, failed: (recent ? m.recent : m).failedRequests }));
  const requests = add(counts, 'total');
  const names = (key) => new Set(found.flatMap((m) => m[key] || []).filter(realName).map((x) => x.name)).size;
  return {
    models: found.map((m) => m.model),
    teams: names('teams'),
    apps: names('apps'),
    requestsPerSec: add(found, 'requestsPerSec'),
    requests,
    errorRatePct: requests > 0 ? ((add(counts, 'failed') ?? 0) / requests) * 100 : null,
    minutes: recent ? gateway.recent?.minutes ?? null : null,
  };
}
