import React from 'react';

const CLOUDS = { aws: 'AWS', scaleway: 'Scaleway' };
const FROM = {
  settings: 'As set.',
  nodes: 'Where most of the nodes run.',
  default: 'The default: it is not set, and the nodes do not say where they run.',
};

// PriceListSettings says whose list prices are in use, and why those.
export function PriceListSettings({ pricing }) {
  if (!pricing) return <p className="text-sm text-muted-foreground">Not known.</p>;
  const { provider, location, currency, from, warning } = pricing;
  return (
    <>
      <p className="text-sm font-medium">
        {CLOUDS[provider] || provider}, {location}, in {currency}
      </p>
      {FROM[from] && <p className="mt-1 text-xs text-muted-foreground">{FROM[from]}</p>}
      {warning && <p className="mt-2 text-sm text-amber-800 dark:text-amber-300">{warning}</p>}
    </>
  );
}
