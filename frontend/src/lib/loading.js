// refreshEvery is how soon to ask /costs, /attention or /topology again. After
// a quiet while the backend gives its last answer and works out a new one, in
// some seconds. What pods use comes some seconds after the first start of the
// app, the prices of volumes some minutes after it.
export function refreshEvery(data) {
  if (data?.refreshing) return 3000;
  if (data?.usageLoading) return 5000;
  return data?.pricesLoading ? 15000 : 60000;
}

// oldNote says how old the last answer is while a new one is worked out, once
// that is long enough to matter.
export function oldNote(data, now = Date.now()) {
  const minutes = Math.round((now - new Date(data?.checkedAt).getTime()) / 60000);
  return data?.refreshing && minutes >= 2 ? `From ${minutes} minutes ago. The new figures come in some seconds.` : '';
}
