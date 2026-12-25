import { createContext, useContext } from 'react';

const SYMBOLS = { USD: '$', CNY: 'CN¥', EUR: '€' };

// currencySymbol is the prefix for an ISO currency code from the API.
export const currencySymbol = (currency) => SYMBOLS[currency] || SYMBOLS.USD;

// The currency of every cost on the page (/api/v1/config, pricing.currency).
export const CurrencyContext = createContext('USD');

export function formatCurrency(value, currency = 'USD') {
  return `${currencySymbol(currency)}${Number(value || 0).toFixed(2)}`;
}

export function useCurrencyFormatter() {
  const currency = useContext(CurrencyContext);
  return (value) => formatCurrency(value, currency);
}
