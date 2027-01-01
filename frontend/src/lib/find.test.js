import { describe, expect, test } from 'vitest';
import { finder, findsWorkload } from './find';

const names = (text) => ['shop/web', 'shop/orders-worker', 'search/web-index', 'webshop/db']
  .map((s) => ({ namespace: s.split('/')[0], name: s.split('/')[1] }))
  .filter((w) => findsWorkload(finder(text), w))
  .map((w) => `${w.namespace}/${w.name}`);

describe('finder', () => {
  test('plain text, as part of the name or of namespace/name', () => {
    expect(names('')).toHaveLength(4);
    expect(names(' SHOP/W ')).toEqual(['shop/web']);
    expect(names('web')).toEqual(['shop/web', 'search/web-index', 'webshop/db']);
  });
  test('a regular expression, as on Spend', () => {
    expect(names('^web$|worker$')).toEqual(['shop/web', 'shop/orders-worker']);
    expect(names('^shop/')).toEqual(['shop/web', 'shop/orders-worker']);
  });
  test('half typed is no error', () => {
    expect(names('web(')).toEqual([]);
    expect(finder('a(')('A(b')).toBe(true);
  });
  test('names that are not there do not match', () => {
    expect(finder('undefined')(undefined, '')).toBe(false);
  });
});
