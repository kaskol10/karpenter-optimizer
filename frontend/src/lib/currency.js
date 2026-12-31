import { createContext, useContext } from 'react';

const SYMBOLS = { USD: '$', CNY: 'CN¥', EUR: '€' };

// currencySymbol is the prefix for an ISO currency code from the API.
export const currencySymbol = (currency) => SYMBOLS[currency] || SYMBOLS.USD;

// The currency of every cost on the page (/api/v1/config, pricing.currency).
export const CurrencyContext = createContext('USD');

// Cents below a thousand only: in an estimate of thousands they say nothing.
export function formatCurrency(value, currency = 'USD') {
  const v = Number(value || 0);
  const text = Math.abs(v) < 999.995 ? v.toFixed(2) : Math.round(v).toLocaleString('en-US');
  return `${currencySymbol(currency)}${text}`;
}

export function useCurrencyFormatter() {
  const currency = useContext(CurrencyContext);
  return (value) => formatCurrency(value, currency);
}
