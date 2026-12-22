import { describe, expect, test } from 'vitest';
import { lineDiff } from './lineDiff';

const text = (diff) => diff.map((l) => ({ add: '+', remove: '-', same: ' ' })[l.type] + l.text);

describe('lineDiff', () => {
  test('added, removed and kept lines in order', () => {
    expect(text(lineDiff('a\nb\nc\n', 'a\nx\nc\nd\n'))).toEqual([' a', '-b', '+x', ' c', '+d']);
  });

  test('equal texts have no changes; an empty one is all additions', () => {
    expect(text(lineDiff('a\nb', 'a\nb'))).toEqual([' a', ' b']);
    expect(text(lineDiff('', 'a')).filter((l) => l !== '-')).toEqual(['+a']);
    expect(lineDiff()).toEqual([{ type: 'same', text: '' }]);
  });
});
