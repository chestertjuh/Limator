// ts-rename.test.mjs: run with  TS_RENAME_TYPESCRIPT=<folder of a typescript package> node --test ts/
// The fixture project cannot download typescript, so the tests that need it skip without that variable.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { splitIdent, translateIdent, run, loadTypeScript, loadProject, countDiagnostics, applyAndCheck } from './ts-rename.mjs';

const here = path.dirname(fileURLToPath(import.meta.url));
const fixture = path.join(here, 'testdata', 'proj');
const wordsFile = path.join(fixture, 'words.tsv');
const tsFolder = process.env.TS_RENAME_TYPESCRIPT || path.join(fixture, 'node_modules', 'typescript');
const noTS = fs.existsSync(path.join(tsFolder, 'package.json')) ? false :
  'no typescript package: set TS_RENAME_TYPESCRIPT to the folder of one (node_modules/typescript of any project)';

// copy puts the fixture in a fresh folder and sends the undo record there too, so a test never writes elsewhere.
function copy() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'ts-rename-'));
  fs.cpSync(fixture, path.join(dir, 'proj'), { recursive: true });
  process.env.LOCALAPPDATA = process.env.LocalAppData = process.env.XDG_CACHE_HOME = path.join(dir, 'cache');
  return path.join(dir, 'proj');
}

// A checkout with core.autocrlf gives the fixture CRLF line ends; the patterns below are written with \n.
const read = (root, rel) => fs.readFileSync(path.join(root, rel), 'utf8').replaceAll('\r\n', '\n');
const quiet = () => {};

function rename(root, ...extra) {
  const lines = [];
  const code = run([root, '-words', wordsFile, '-o', path.join(root, '..', 'plan.tsv'), ...extra], (l) => lines.push(l), (l) => lines.push(l));
  return { code, out: lines.join('\n'), plan: fs.existsSync(path.join(root, '..', 'plan.tsv')) ? fs.readFileSync(path.join(root, '..', 'plan.tsv'), 'utf8') : '' };
}

test('splitIdent cuts camelCase, PascalCase, UPPER_SNAKE and lower_snake like the Go tool', () => {
  assert.deepEqual(splitIdent('haalKlantOp'), ['haal', 'Klant', 'Op']);
  assert.deepEqual(splitIdent('KlantHTTPAntwoord'), ['Klant', 'HTTP', 'Antwoord']);
  assert.deepEqual(splitIdent('MAX_TELLER'), ['MAX', '_', 'TELLER']);
  assert.deepEqual(splitIdent('klant_naam2'), ['klant', '_', 'naam', '2']);
});

test('translateIdent keeps the case style and applies multi-word keys, overrides and the known list', () => {
  const words = new Map([['klant', 'customer'], ['naam', 'name'], ['wacht op', 'await for'], ['=tel', 'count up'], ['op', 'on']]);
  const known = new Set(['klant', 'naam', 'onbekend']);
  assert.deepEqual(translateIdent('klantNaam', words, known), ['customerName', '']);
  assert.deepEqual(translateIdent('KlantNaam', words, known), ['CustomerName', '']);
  assert.deepEqual(translateIdent('klant_naam', words, known), ['customer_name', '']);
  assert.deepEqual(translateIdent('wachtOp', words, known), ['awaitFor', '']);
  assert.deepEqual(translateIdent('tel', words, known), ['countUp', '']);
  assert.deepEqual(translateIdent('Tel', words, known), ['CountUp', '']);
  // Counter-proofs: an upper-case word stays, a known word without translation keeps the whole name.
  assert.deepEqual(translateIdent('MAX_KLANT', words, known), ['', 'upper-case word KLANT']);
  assert.deepEqual(translateIdent('klantOnbekend', words, known), ['', 'no translation for onbekend']);
  assert.deepEqual(translateIdent('other', words, known), ['', '']);
});

test('renames a local, a function and a component with every use, and keeps what must stay', { skip: noTS }, () => {
  const root = copy();
  const before = { api: read(root, 'lib/api.ts'), page: read(root, 'app/page.tsx') };
  const r = rename(root);
  assert.equal(r.code, 0, r.out);
  assert.match(r.out, /type check found 0 problems before and 0 after/);
  const card = read(root, 'components/Kaart.tsx');
  const overview = read(root, 'app/overzicht.tsx');
  const page = read(root, 'app/page.tsx');
  // The component, its props type, the parameter and the local follow, in the file and where they are used.
  assert.match(card, /export function Card\(properties: CardProperties\)/);
  assert.match(card, /const total = properties\.teller \+ 1/);
  assert.match(card, /\{total\}/);
  assert.match(overview, /import \{ Card \} from "\.\.\/components\/Kaart"/);
  assert.match(overview, /<Card titel="Overzicht" teller=\{2\} \/>/);
  assert.match(page, /import \{ fetchCustomer \} from "\.\.\/lib\/api"/);
  assert.match(page, /void fetchCustomer/);
  // Interface members stay without -props.
  assert.match(card, /  titel: string\n  teller: number/);
  // Strings, JSX text, t() keys and class names stay.
  assert.match(card, /className="kaart">\{t\("kaart\.titel"\)\} \{total\} Totaal hier</);
  assert.match(page, /<main>Pagina tekst<\/main>/);
  // The default export of a Next.js page stays.
  assert.match(page, /export default function Pagina\(\)/);
  assert.match(r.plan, /app\/page\.tsx:\d+\tPagina\tPage\tkept\tdefault export of a Next\.js route file/);
  // A rename that would collide with a local keeps its name; its sibling function is renamed.
  const sum = read(root, 'lib/reken.ts');
  assert.match(sum, /export function calculate\(waarde: number\)/);
  assert.match(sum, /return calculate\(3\)/);
  assert.match(r.plan, /\twaarde\tvalue\tkept\tthe new name value is already visible/);
  // An imported function in a shorthand property keeps the property and moves the local (the language service
  // form "calculate: reken" broke a real tree: the key no longer matched the type, the name no longer existed).
  assert.match(read(root, 'app/acties.ts'), /import \{ calculate \} from "\.\.\/lib\/reken"[\s\S]*= \{ reken: calculate \}/);
  // The JSON-bound members and literal keys stay.
  const api = read(root, 'lib/api.ts');
  assert.match(api, /interface Customer \{\n  naam: string\n  adres: string/);
  assert.match(api, /JSON\.stringify\(\{ naam: customer\.naam, telling: 1 \}\)/);
  assert.notEqual(api, before.api);
  assert.notEqual(page, before.page);
});

test('a name taken from a dynamic import keeps working, and a value merged with an imported type stays', { skip: noTS }, () => {
  const root = copy();
  const r = rename(root);
  assert.equal(r.code, 0, r.out);
  // The language service offered "KlantFout: CustomerError" here, which drops both the export and the local.
  assert.match(read(root, 'lib/fout.ts'), /export class CustomerError extends Error/);
  assert.match(read(root, 'app/laad.ts'), /const \{ CustomerError: KlantFout \} = await import\("\.\.\/lib\/fout"\)\n  return new Error\("x"\) instanceof KlantFout/);
  // The type and the component share a name; the import in voorstellen.tsx carries the component, so renaming the
  // type through it gave "declares Voorstel locally, but it is not exported". The type stays, the component moves.
  assert.match(read(root, 'lib/voorstel.ts'), /export type Voorstel = /);
  assert.match(read(root, 'components/voorstel-blok.tsx'), /import type \{ Voorstel \}[\s\S]*export function Proposal\(\)[\s\S]*const v: Voorstel =/);
  assert.match(read(root, 'app/voorstellen.tsx'), /import \{ Proposal \}[\s\S]*<Proposal \/>/);
  assert.match(r.plan, /lib\/voorstel\.ts:\d+\tVoorstel\tProposal\tkept\tan import or export of it also carries another declaration/);
  assert.match(r.out, /type check found 0 problems before and 0 after/);
});

test('-props yes renames an interface member and its JSX attribute, but never a JSON-bound property', { skip: noTS }, () => {
  const root = copy();
  const r = rename(root, '-props', 'yes');
  assert.equal(r.code, 0, r.out);
  const card = read(root, 'components/Kaart.tsx');
  assert.match(card, /  counter: number/);
  assert.match(card, /properties\.counter \+ 1/);
  assert.match(read(root, 'app/overzicht.tsx'), /<Card titel="Overzicht" counter=\{2\} \/>/);
  // titel is also a part of the key "kaart.titel", so it stays even with -props.
  assert.match(card, /  titel: string/);
  const api = read(root, 'lib/api.ts');
  assert.match(api, /  naam: string\n  adres: string/);
  assert.match(api, /\{ naam: customer\.naam, telling: 1 \}/);
  assert.match(r.plan, /\tnaam\tname\tkept\tpart of a data contract/);
  assert.match(r.plan, /\ttelling\tcount\tkept\tpart of a data contract/);
});

test('-n yes writes the plan and no source file', { skip: noTS }, () => {
  const root = copy();
  const before = read(root, 'components/Kaart.tsx');
  const r = rename(root, '-n', 'yes');
  assert.equal(r.code, 0, r.out);
  assert.equal(read(root, 'components/Kaart.tsx'), before);
  assert.match(r.plan, /^position\told\tnew\tstate\treason\n/);
  assert.match(r.plan, /components\/Kaart\.tsx:\d+\tKaart\tCard\trenamed\t\n/);
  assert.equal(fs.existsSync(path.join(root, '..', 'cache')), false);
});

test('more type errors after writing restores every file; equal counts keep the change', { skip: noTS }, () => {
  const root = copy();
  const ts = loadTypeScript(root);
  const project = loadProject(ts, root);
  const before = countDiagnostics(ts, project);
  assert.equal(before, 0);
  const rel = 'lib/vertaal.ts';
  const old = fs.readFileSync(path.join(root, rel));
  const broken = Buffer.from(old.toString().replace('return sleutel', 'return sleutel * 2'));
  const bad = applyAndCheck(ts, project, root, new Map([[rel, { before: old, after: broken }]]), before, quiet);
  assert.equal(bad.code, 1);
  assert.ok(bad.after > before);
  assert.deepEqual(fs.readFileSync(path.join(root, rel)), old);
  assert.ok(fs.existsSync(path.join(bad.undo, 'undone.json')));
  // Counter-proof: a change that keeps the count stays written, with an undo record for limator undo.
  const fine = Buffer.from(old.toString().replaceAll('sleutel', 'key'));
  const good = applyAndCheck(ts, project, root, new Map([[rel, { before: old, after: fine }]]), before, quiet);
  assert.equal(good.code, 0);
  assert.deepEqual(fs.readFileSync(path.join(root, rel)), fine);
  const record = JSON.parse(fs.readFileSync(path.join(good.undo, 'undo.json'), 'utf8'));
  assert.equal(record.root, path.resolve(root));
  assert.deepEqual(record.files.map((f) => f.rel), [rel]);
  assert.deepEqual(fs.readFileSync(path.join(good.undo, 'files', 'lib', 'vertaal.ts')), old);
});

test('a missing typescript package gives a clear message', () => {
  const saved = process.env.TS_RENAME_TYPESCRIPT;
  delete process.env.TS_RENAME_TYPESCRIPT;
  try {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'ts-rename-none-'));
    assert.throws(() => loadTypeScript(dir), /no typescript package in .*set TS_RENAME_TYPESCRIPT/);
  } finally {
    if (saved !== undefined) process.env.TS_RENAME_TYPESCRIPT = saved;
  }
});
