import test from 'node:test';
import assert from 'node:assert/strict';
import { retryBusy } from './ts-rename.mjs';

const busy = (code) => Object.assign(new Error(code), { code });

test('a file that is busy for a moment is written on a later try', () => {
  let tries = 0;
  const got = retryBusy(() => {
    tries++;
    if (tries < 3) throw busy('EPERM');
    return 'written';
  }, [1, 1, 1]);
  assert.equal(got, 'written');
  assert.equal(tries, 3);
});

test('counter-proof: an error that is not about a busy file is thrown at once', () => {
  let tries = 0;
  assert.throws(() => retryBusy(() => { tries++; throw busy('ENOENT'); }, [1, 1, 1]), /ENOENT/);
  assert.equal(tries, 1);
});

test('counter-proof: a file that stays busy throws after the last pause', () => {
  let tries = 0;
  assert.throws(() => retryBusy(() => { tries++; throw busy('EBUSY'); }, [1, 1]), /EBUSY/);
  assert.equal(tries, 3);
});
