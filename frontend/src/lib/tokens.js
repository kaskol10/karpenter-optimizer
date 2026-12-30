// formatTokens renders a token count compactly (e.g. 12345 -> "12.3k") so the
// per-app table stays readable when callers consume millions of tokens.
export function formatTokens(n) {
  if (n == null) return '—';
  if (n < 1000) return String(Math.round(n));
  if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`;
  if (n < 1_000_000_000) return `${(n / 1_000_000).toFixed(n < 10_000_000 ? 2 : 1)}M`;
  return `${(n / 1_000_000_000).toFixed(2)}B`;
}
