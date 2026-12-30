// Helpers for the Overview's "What needs attention" list. The list itself is
// ranked by the backend (GET /attention), which other clients read too.

// SHOWN is how many items are listed before "Show all".
export const SHOWN = 8;

// agoText says how long ago something started ("for 4 h"), '' when unknown.
export function agoText(since, now = Date.now()) {
  const secs = (now - new Date(since).getTime()) / 1000;
  if (!since || Number.isNaN(secs)) return '';
  if (secs < 60) return 'just now';
  if (secs < 5400) return `for ${Math.round(secs / 60)} min`;
  if (secs < 172800) return `for ${Math.round(secs / 3600)} h`;
  return `for ${Math.round(secs / 86400)} days`;
}

// headline sums the list up: problems first, then what could be saved.
export function headline(items) {
  const n = (severity) => items.filter((i) => i.severity === severity).length;
  const parts = [];
  if (n('critical')) parts.push(`${n('critical')} down`);
  if (n('warning')) parts.push(`${n('warning')} stuck or at risk`);
  if (n('saving')) parts.push(`${n('saving')} to save on`);
  if (n('info')) parts.push(`${n('info')} just to know`);
  return parts.join(', ');
}

// checksText says what the list is based on. A check that could not run is
// named with the reason, so an empty list is never read as more than it is.
export function checksText(checks = []) {
  const names = (list) => list.map((c) => c.name).join(', ');
  const ok = checks.filter((c) => c.ok);
  const failed = checks.filter((c) => !c.ok);
  return {
    ok: ok.length ? `Checked: ${names(ok)}.` : '',
    failed: failed.map((c) => `${c.name}: ${c.note || 'could not be checked'}`),
  };
}
