import test from 'node:test';
import assert from 'node:assert/strict';
import { retryBusy, writeAtomic } from './ts-rename.mjs';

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

const fakeIo = (renameCode) => {
  const files = new Map([['a.ts', 'old']]);
  return {
    files,
    writeFileSync: (f, d) => files.set(f, d),
    renameSync: (from, to) => {
      if (renameCode) throw busy(renameCode);
      files.set(to, files.get(from));
      files.delete(from);
    },
    unlinkSync: (f) => files.delete(f),
    existsSync: (f) => files.has(f),
  };
};

test('a file held open by another program is written in place when the rename keeps failing', () => {
  const io = fakeIo('EPERM');
  writeAtomic('a.ts', 'new', io, [1]);
  assert.equal(io.files.get('a.ts'), 'new');
  assert.equal(io.files.has('a.ts.limator-tmp'), false);
});

test('counter-proof: a rename that fails for another reason is not hidden by writing in place', () => {
  const io = fakeIo('ENOSPC');
  assert.throws(() => writeAtomic('a.ts', 'new', io, [1]), /ENOSPC/);
  assert.equal(io.files.get('a.ts'), 'old');
});

test('counter-proof: a rename that works leaves no temporary file and no second write', () => {
  const io = fakeIo(null);
  writeAtomic('a.ts', 'new', io, [1]);
  assert.equal(io.files.get('a.ts'), 'new');
  assert.deepEqual([...io.files.keys()], ['a.ts']);
});
