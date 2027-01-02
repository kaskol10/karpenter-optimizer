import { describe, expect, test } from 'vitest';
import { finder, workloadsFound } from './find';

const all = ['shop/web', 'shop/orders-worker', 'search/web-index', 'webshop/db']
  .map((s) => ({ namespace: s.split('/')[0], name: s.split('/')[1] }));
const names = (text) => workloadsFound(all, text)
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
  test('the name of a pod finds its workload', () => {
    expect(names('web-7d9c5f6b8-x2x4z')).toEqual(['shop/web']);
    expect(names(' Shop/web-7d9c5f6b8-x2x4z')).toEqual(['shop/web']);
    expect(names('search/web-7d9c5f6b8-x2x4z')).toEqual([]);
    expect(names('web-index-x2x4z')).toEqual(['search/web-index']);
    expect(names('db-0')).toEqual(['webshop/db']);
    expect(names('gone-7d9c5f6b8-x2x4z')).toEqual([]);
  });
  test('half typed is no error', () => {
    expect(names('web(')).toEqual([]);
    expect(finder('a(')('A(b')).toBe(true);
  });
  test('names that are not there do not match', () => {
    expect(finder('undefined')(undefined, '')).toBe(false);
  });
});
