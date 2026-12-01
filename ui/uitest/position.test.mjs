import assert from 'node:assert/strict';
import { test } from 'node:test';
import { assertReadingPosition } from './position.mjs';

test('position checks require a visible row and a scrolled page', async () => {
  const page = { waitForFunction: (probe, selector) => {
    assert.equal(selector, '#row-42');
    let row;
    globalThis.document = { querySelector: () => row };
    globalThis.window = { scrollY: 0, innerHeight: 400 };
    try {
      assert.equal(probe(selector), false);
      row = { getBoundingClientRect: () => ({ top: 25, bottom: 50 }) };
      assert.equal(probe(selector), false);
      window.scrollY = 100;
      assert.equal(probe(selector), true);
      row = { getBoundingClientRect: () => ({ top: -50, bottom: -20 }) };
      assert.equal(probe(selector), false);
    } finally {
      delete globalThis.document;
      delete globalThis.window;
    }
  }};
  await assertReadingPosition(page, '#row-42');
});
