// refreshEvery is how soon to ask /costs or /topology again. What pods use comes
// some seconds after the first start of the app, the prices of volumes some
// minutes after it.
export function refreshEvery(data) {
  if (data?.usageLoading) return 5000;
  return data?.pricesLoading ? 15000 : 60000;
}
