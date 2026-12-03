#!/usr/bin/env node
// ts-rename.mjs renames TypeScript identifiers from a word list, with the language service of the target project
// deciding which uses belong to which declaration. It is the TypeScript side of limator-rename and uses the same
// word rules (splitIdent, translateIdent, the words file), so both programs give a name the same translation.
// It loads the typescript package of the target project, so Limator itself needs no dependency and no network.

import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const USAGE = `usage:
  node ts/ts-rename.mjs <dir> -words words.tsv [-known words.txt] [-skip names.txt] [-exclude dir;dir]
                        [-p tsconfig.json] [-props yes] [-include glob;glob] [-tests glob;glob]
                        [-testtext rewrite] [-n yes] [-o plan.tsv]

words.tsv holds "word<TAB>translation" per line; a key may be two or three words, and "=name" replaces a whole
identifier. -known lists words that must be translated: a name with such a word and no translation keeps its name.
Property names (interface and type members, object literal keys, class members, enum members) keep their names
unless -props yes is given; even then a property that reaches JSON, fetch or an api function keeps its name.
-include adds files outside the tsconfig (scripts/**/*.mjs) to the program, so references in them move along.
Files matching -tests (default: the -include globs and **/*.test.*) are read for names written as code in string,
template and regular expression literals (".name", "name(", "<Name", "name: ", a literal that is exactly a name
with a capital inside) and in property reads the language service cannot follow (mod.name on a value of type
any). Such a name keeps its declaration; with -testtext rewrite it is renamed and those mentions follow, when
every declaration of that name gets the same new name. The plan lists each rewrite as test-literal.
The typescript package is taken from <dir>/node_modules/typescript, or from TS_RENAME_TYPESCRIPT.
After writing, the project is type checked; when it has more errors than before, every file is restored.
Changed files can also be taken back with: limator undo <dir>`;

// ---- word rules, ported line by line from cmd/limator-rename/rename.go ----

const isUpperR = (c) => c !== undefined && /\p{Lu}/u.test(c);
const isLowerR = (c) => c !== undefined && /\p{Ll}/u.test(c);
const isDigitR = (c) => c !== undefined && /\p{Nd}/u.test(c);
const fields = (s) => s.split(/\s+/).filter((w) => w !== '');
const byteLen = (s) => Buffer.byteLength(s, 'utf8');
// isExported mirrors go/token.IsExported: the first letter is upper case. In TypeScript that is the case of a
// component or a type, and keeping it keeps React components PascalCase.
const isExported = (name) => isUpperR(Array.from(name)[0]);

export function splitIdent(name) {
  const rs = Array.from(name);
  const words = [];
  let start = 0;
  for (let i = 1; i <= rs.length; i++) {
    if (i === rs.length) {
      words.push(rs.slice(start, i).join(''));
      break;
    }
    const prev = rs[i - 1], cur = rs[i];
    let cut = false;
    if (cur === '_' || prev === '_') cut = true;
    else if (isDigitR(cur) !== isDigitR(prev)) cut = true;
    else if (isLowerR(prev) && isUpperR(cur)) cut = true;
    else if (isUpperR(prev) && isUpperR(cur) && i + 1 < rs.length && isLowerR(rs[i + 1])) cut = true;
    if (cut) {
      words.push(rs.slice(start, i).join(''));
      start = i;
    }
  }
  return words;
}

function isAllDigits(s) {
  for (const r of s) if (!isDigitR(r)) return false;
  return s !== '';
}

function isPlainWord(parts) {
  for (const p of parts) {
    if (p === '' || p === '_' || isAllDigits(p) || (byteLen(p) > 1 && p.toUpperCase() === p)) return false;
  }
  return true;
}

// Words that cannot be a name in TypeScript, or that read as a type or keyword; the Go tool has its own list
// (Go keywords and the universe scope), so a name that only one language reserves can differ between the two.
const RESERVED = new Set(('break case catch class const continue debugger default delete do else enum export extends ' +
  'false finally for function if import in instanceof new null return super switch this throw true try typeof var ' +
  'void while with implements interface let package private protected public static yield any boolean declare ' +
  'module require number string symbol type namespace never unknown object bigint undefined keyof readonly infer ' +
  'abstract async await constructor arguments eval satisfies NaN Infinity').split(' '));

// translateIdent returns [new name, ""], or ["", reason] when the name stays as it is (reason may be empty).
export function translateIdent(name, words, known) {
  const whole = words.get('=' + name.toLowerCase());
  if (whole !== undefined) {
    const parts = fields(whole);
    for (let i = 0; i < parts.length; i++) {
      if (i > 0 || isExported(name)) parts[i] = parts[i].slice(0, 1).toUpperCase() + parts[i].slice(1);
    }
    const next = parts.join('');
    if (next !== name) return RESERVED.has(next) ? ['', 'would become the reserved name ' + next] : [next, ''];
    return ['', ''];
  }
  const parts = splitIdent(name);
  let out = '';
  let changed = false;
  for (let i = 0; i < parts.length; i++) {
    const p = parts[i], first = i;
    let lower = p.toLowerCase();
    let to = words.get(lower);
    let ok = to !== undefined;
    for (let n = 3; n > 1; n--) {
      if (i + n > parts.length || !isPlainWord(parts.slice(i, i + n))) continue;
      const phrase = parts.slice(i, i + n).join(' ').toLowerCase();
      const t = words.get(phrase);
      if (t !== undefined) {
        to = t;
        ok = true;
        lower = phrase.replaceAll(' ', '');
        i += n - 1;
        break;
      }
    }
    if (!ok || p === '_' || isAllDigits(p)) {
      if (known.has(lower)) return ['', 'no translation for ' + lower];
      out += p;
      continue;
    }
    const allUpper = byteLen(p) > 1 && p.toUpperCase() === p;
    if (allUpper) {
      if (known.has(lower)) return ['', 'upper-case word ' + p];
      out += p;
      continue;
    }
    const upper = isUpperR(Array.from(p)[0]);
    fields(to).forEach((w, j) => {
      if (j === 0 && !upper && (first === 0 || parts[first - 1] === '_')) out += w;
      else out += w.slice(0, 1).toUpperCase() + w.slice(1);
    });
    changed = changed || to.replaceAll(' ', '').toLowerCase() !== lower.toLowerCase();
  }
  if (!changed) return ['', ''];
  const next = out;
  if (next === name) return ['', ''];
  if (RESERVED.has(next)) return ['', 'would become the reserved name ' + next];
  if (isDigitR(Array.from(next)[0])) return ['', 'would start with a digit'];
  if (isExported(name) !== isExported(next)) return ['', 'would change the case of the first letter'];
  return [next, ''];
}

export function readWordFile(file) {
  const data = fs.readFileSync(file, 'utf8');
  const out = new Map();
  data.split('\n').forEach((raw, i) => {
    const line = raw.replace(/^﻿/, '').trim();
    if (line === '' || line.startsWith('#')) return;
    const tab = line.indexOf('\t');
    if (tab < 0) throw new Error(`${file}:${i + 1}: want word<TAB>translation`);
    const from = line.slice(0, tab).trim().toLowerCase(), to = line.slice(tab + 1).trim().toLowerCase();
    if (from === '' || to === '' || to === '?') return;
    for (const r of to) {
      if (!(r === ' ' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))) {
        throw new Error(`${file}:${i + 1}: translation "${to}" may only hold a-z, 0-9 and spaces`);
      }
    }
    out.set(from, to);
  });
  return out;
}

export function readNameSet(file) {
  const out = new Set();
  if (!file) return out;
  for (const raw of fs.readFileSync(file, 'utf8').split('\n')) {
    const line = raw.replace(/^﻿/, '').trim();
    if (line !== '' && !line.startsWith('#')) out.add(fields(line)[0]);
  }
  return out;
}

// ---- loading the project ----

export function loadTypeScript(root) {
  const tried = [];
  if (process.env.TS_RENAME_TYPESCRIPT) tried.push(path.resolve(process.env.TS_RENAME_TYPESCRIPT));
  tried.push(path.join(root, 'node_modules', 'typescript'));
  for (const dir of tried) {
    if (fs.existsSync(path.join(dir, 'package.json'))) return createRequire(import.meta.url)(dir);
  }
  throw new Error(`no typescript package in ${tried.join(' or ')}; install the dependencies of the project ` +
    'or set TS_RENAME_TYPESCRIPT to the folder of a typescript package');
}

export function loadProject(ts, root, configFile) {
  const configPath = configFile ? path.resolve(configFile) : path.join(root, 'tsconfig.json');
  if (!fs.existsSync(configPath)) throw new Error(`no ${configPath}; give the project file with -p`);
  const cfg = ts.readConfigFile(configPath, ts.sys.readFile);
  if (cfg.error) throw new Error(ts.flattenDiagnosticMessageText(cfg.error.messageText, '\n'));
  const parsed = ts.parseJsonConfigFileContent(cfg.config, ts.sys, path.dirname(configPath), undefined, configPath);
  // incremental would make the check below write or read a .tsbuildinfo file; this program writes nothing but sources.
  const options = { ...parsed.options, noEmit: true, incremental: false, composite: false, tsBuildInfoFile: undefined };
  return { configPath, files: parsed.fileNames, options, refs: parsed.projectReferences, parseErrors: parsed.errors };
}

// globRegExp turns "scripts/**/*.mjs" into a pattern for a slash-separated path relative to the folder.
export function globRegExp(glob) {
  let re = '';
  const g = glob.trim().replaceAll('\\', '/').replace(/^\.\//, '');
  for (let i = 0; i < g.length; i++) {
    const c = g[i];
    if (c === '*' && g[i + 1] === '*') {
      if (g[i + 2] === '/') { re += '(?:.*/)?'; i += 2; } else { re += '.*'; i += 1; }
    } else if (c === '*') re += '[^/]*';
    else if (c === '?') re += '[^/]';
    else re += c.replace(/[.+^${}()|[\]\\]/g, '\\$&');
  }
  return new RegExp('^' + re + '$', 'i');
}

const splitGlobs = (s) => (s || '').split(';').map((g) => g.trim()).filter(Boolean);

// sourceFiles lists the files under root (relative, with slashes), without node_modules, .next and dot folders.
function sourceFiles(root) {
  const out = [];
  const walk = (dir, rel) => {
    for (const e of fs.readdirSync(dir, { withFileTypes: true })) {
      if (e.name === 'node_modules' || e.name.startsWith('.')) continue;
      const r = rel ? rel + '/' + e.name : e.name;
      if (e.isDirectory()) walk(path.join(dir, e.name), r);
      else if (e.isFile()) out.push(r);
    }
  };
  walk(root, '');
  return out;
}

// matchingFiles lists the files a glob names, relative to root; a glob that starts with "../" reaches a folder
// next to it (tools of the repository that read the project's sources), and its files keep that "../" prefix.
export function matchingFiles(root, globs) {
  const out = new Set();
  for (const g of globs) {
    const up = /^((?:\.\.\/)*)/.exec(g.replaceAll('\\', '/'))[1];
    const base = path.resolve(root, up || '.');
    const re = globRegExp(g.replaceAll('\\', '/'));
    for (const r of sourceFiles(base)) {
      const rel = path.relative(root, path.join(base, ...r.split('/'))).split(path.sep).join('/');
      if (re.test(rel)) out.add(rel);
    }
  }
  return [...out];
}

const JS_EXT = /\.(js|jsx|mjs|cjs)$/i;

// addIncludes puts extra files (tests, lint rules, scripts outside the tsconfig) in the program, so references in
// them move along. JavaScript among them turns allowJs on without checkJs, so it adds no type errors of its own.
export function addIncludes(project, root, globs) {
  const have = new Set(project.files.map((f) => path.resolve(f).toLowerCase()));
  for (const rel of matchingFiles(root, globs)) {
    if (!/\.(ts|tsx|mts|cts|js|jsx|mjs|cjs)$/i.test(rel) || /\.d\.[mc]?ts$/i.test(rel)) continue;
    const abs = path.join(root, ...rel.split('/'));
    if (have.has(abs.toLowerCase())) continue;
    have.add(abs.toLowerCase());
    project.files.push(abs.split(path.sep).join('/'));
    if (JS_EXT.test(rel)) project.options = { ...project.options, allowJs: true, checkJs: false };
  }
  return project;
}

// ---- names that tests write as code inside literals (the TypeScript side of testtext.go) ----

const IDENT_START = /[\p{L}_$]/u;
const IDENT_PART = /[\p{L}\p{N}_$]/u;
const WHOLE_IDENT = /^[\p{L}_$][\p{L}\p{N}_$]*$/u;

// codeFollows says whether the text after "name:" starts like a value: nothing, a quote, digit, bracket, an arrow
// or a keyword that starts a value. "rename: func" in a test is code; "Probeer: opnieuw" is a sentence.
function codeFollows(rest) {
  rest = rest.replace(/^[ \t]+/, '');
  if (rest === '' || '"\'`0123456789[{(&*-!<'.includes(rest[0])) return true;
  const word = /^[\p{L}\p{N}_$]*/u.exec(rest)[0];
  return ['function', 'async', 'true', 'false', 'null', 'undefined', 'new', 'typeof', 'await'].includes(word);
}

// codeMentions returns the names a literal names as code, as offsets in its raw source text: ".name", "name(" (or
// "name\(" in a regular expression), "<Name" and "</Name" for a component, "name:" followed by a blank or the end,
// and a literal that is exactly a name with a capital inside it ("zetMelding", "KaartKop"). A single word as the
// whole literal ("kaart", "Kaart") is data: a key, a label or a value compared with input. A "name:" in a literal
// without any of { ( . or an indented line, and not followed by a value, reads as prose and is marked so.
export function codeMentions(raw, value, isRegex = false) {
  const camel = (name) => /\p{Lu}/u.test(Array.from(name).slice(1).join('')) && /\p{Ll}/u.test(name);
  if (WHOLE_IDENT.test(value)) {
    // Searched for in a source file, a capitalized word is a component or a type ("Schakelknop"); a lower-case
    // word is data.
    if (!camel(value) && !isUpperR(value[0])) return [];
    const at = raw.indexOf(value);
    return at > 0 && raw.slice(at, at + value.length) === value ? [{ name: value, start: at, prose: false, kind: 'any' }] : [];
  }
  // A path, a URL, a query or a dotted key ("../lib/x.ts", "?tab=a&dialoog=b", "vloot.kol.titel") is data.
  if (!isRegex && /^[\p{L}\p{N}_$@.\/:?&=%#+-]*$/u.test(value)) return [];
  // A code fragment: a regular expression, or a string with code punctuation or a keyword. Every name in it is code
  // (tests match whole lines: /const \[bestand, zetBestand\] = useState\(false\)/), except a word or dotted key
  // that stands between quotes, which is a string of the source ('t("vloot.kol.titel")', 'soort === "cert"').
  // Parentheses alone do not make code: "Klaar (voor nu)" is a sentence, "kies(n)" is a call.
  // ".tsx" in "status.tsx" is a file name, not a member.
  // A regular expression of words ("/pas d'agent/i", "/lengte van een lijst/") is a sentence too.
  const plain = isRegex ? value.replace(/\\(.)/g, '$1') : value;
  const fragment = /[={}[\]]|&&|\|\||=>|<\/?\p{L}|[\p{L}\p{N}_$]\(|\.(?!(tsx?|mts|mjs|jsx?|json|css|go|md|txt)\b)[\p{L}_$]|\b(function|const|let|var|return|export|import|await|type|interface|class|enum)\b/u.test(plain);
  const prose = !/[{(.]/.test(value) && !value.includes('\n\t') && !value.includes('\n ');
  const out = [];
  const end = raw.endsWith('${') ? raw.length - 2 : raw.length - 1;
  // Pairs of quotes inside a fragment are strings of the source (keys, labels, sentences), unless what stands
  // between them is code joining two strings: '/taken\/" \+ taakId \+ "\/eigenaar/' starts inside a string.
  const strings = [];
  let open = -1, q = '';
  for (let i = 1; i < end; i++) {
    let c = raw[i];
    if (c === '\\') {
      c = raw[++i];
      if (c === undefined || !'"\'`'.includes(c)) continue;
    }
    if (!'"\'`'.includes(c)) continue;
    if (open < 0) { open = i; q = c; } else if (c === q) {
      if (!/\+|\$\{/.test(raw.slice(open + 1, i))) strings.push([open, i]);
      open = -1;
    }
  }
  // A quote that is still open at the end opened a string of the source that the fragment cuts off.
  if (open >= 0 && !/\+|\$\{/.test(raw.slice(open + 1, end))) strings.push([open, end]);
  const inString = (s) => strings.some(([a, b]) => s > a && s < b);
  for (let i = 1; i < end;) {
    const c = raw[i];
    if (c === '\\') { i += 2; continue; }
    if (!IDENT_START.test(c)) { i++; continue; }
    const s = i;
    while (i < end && IDENT_PART.test(raw[i])) i++;
    if (fragment && inString(s)) continue;
    // "dialoog=configuratie" without blanks is a query parameter of an address, not an assignment.
    if (raw[i] === '=' && IDENT_START.test(raw[i + 1] || '') || raw[s - 1] === '=' && IDENT_PART.test(raw[s - 2] || '')) continue;
    const name = raw.slice(s, i);
    const before = raw[s - 1], after = raw[i];
    // The kind says what the fragment can mean: ".name" a member or an export read through a module object,
    // "name(" a call of any function, "<Name" a component, any other name in a fragment anything.
    if (before === '.' && raw[s - 2] !== '.') out.push({ name, start: s, prose: false, kind: 'member' });
    // "name\(" is the regular expression form, "name\\(" the same written in a string for new RegExp.
    else if (after === '(' || raw.slice(i, i + 2) === '\\(' || raw.slice(i, i + 3) === '\\\\(') out.push({ name, start: s, prose: false, kind: 'call' });
    else if (isUpperR(name[0]) && (before === '<' || raw.slice(s - 2, s) === '</')) out.push({ name, start: s, prose: false, kind: 'tag' });
    // A name with a capital inside ("controleerOnboardingVoor") is code even in a literal without punctuation.
    else if (fragment || camel(name)) out.push({ name, start: s, prose: false, kind: 'any' });
    else if (after === ':' && (i + 1 === end || raw[i + 1] === ' ' || raw[i + 1] === '\t')) {
      out.push({ name, start: s, prose: prose && !codeFollows(raw.slice(i + 1, end)), kind: 'member' });
    }
  }
  return out;
}

// A mention of a kind can refer to declarations of these categories: a member fragment never means a local.
const MENTION_REACHES = { member: new Set(['prop', 'top']), call: new Set(['prop', 'top', 'local']),
  tag: new Set(['prop', 'top', 'local']), any: new Set(['prop', 'top', 'local']), bind: new Set(['prop', 'top']) };

const READS_SOURCE = /\b(readFileSync|readFile|readdirSync)\b/;
const SEARCH_METHODS = new Set(['includes', 'indexOf', 'lastIndexOf', 'match', 'matchAll', 'search', 'startsWith', 'endsWith',
  'split', 'replace', 'replaceAll']);
const EQUALITY = /^(equal|strictEqual|deepEqual|deepStrictEqual|notEqual|notStrictEqual|notDeepEqual|notDeepStrictEqual)$/;

// literalSearchesSource says whether a literal of a test is matched against source text (a code fragment) or
// compared with a value the code produces (data). Measured on a real tree: rewriting expected values such as
// '?tab=agents&dialog=installeren' or "/2 machines nieuw aangemeld/" broke tests whose program output keeps its
// words, because strings are never renamed.
function literalSearchesSource(ts, sf, lit, decls) {
  // A test that builds a path from import.meta.url reads a file, often through a helper module (bronVan(url, naam)).
  const fileReads = READS_SOURCE.test(sf.text) || /import\.meta\.url/.test(sf.text);
  if (!fileReads) return false;
  const fromSource = (expr, depth = 0) => {
    if (!expr || depth > 4) return true;
    const text = expr.getText(sf);
    if (READS_SOURCE.test(text)) return true;
    if (ts.isParenthesizedExpression(expr) || ts.isAsExpression(expr) || ts.isNonNullExpression(expr) || ts.isAwaitExpression(expr)) return fromSource(expr.expression, depth + 1);
    if (ts.isIdentifier(expr)) {
      const d = (decls.get(expr.text) || []).filter((x) => x.pos < expr.pos).pop();
      if (!d) return true;
      if (ts.isFunctionDeclaration(d) || ts.isParameter(d)) return true;
      return d.initializer ? fromSource(d.initializer, depth + 1) : true;
    }
    if (ts.isPropertyAccessExpression(expr) || ts.isElementAccessExpression(expr)) return fromSource(expr.expression, depth + 1);
    if (ts.isCallExpression(expr)) {
      if (ts.isPropertyAccessExpression(expr.expression)) return fromSource(expr.expression.expression, depth + 1);
      if (ts.isIdentifier(expr.expression)) {
        // A helper of the test file that reads files gives source; a function of the program gives a value.
        const f = (decls.get(expr.expression.text) || [])[0];
        if (f && ts.isImportSpecifier(f)) return /^["'](node:)?fs(\/promises)?["']$/.test(f.parent.parent.parent.moduleSpecifier.getText(sf));
        if (!f || !(ts.isFunctionDeclaration(f) || ts.isVariableDeclaration(f))) return false;
        // A local helper that reads a file, or that passes source through (zonderCommentaar(bron)).
        return READS_SOURCE.test(f.getText(sf)) || expr.arguments.some((a) => fromSource(a, depth + 1));
      }
      return false;
    }
    return false;
  };
  let n = lit;
  for (;;) {
    const p = n.parent;
    if (!p) return false;
    const join = ts.isBinaryExpression(p) && [ts.SyntaxKind.PlusToken, ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.BarBarToken].includes(p.operatorToken.kind);
    if (join || ts.isTemplateSpan(p) || ts.isConditionalExpression(p) && p.condition !== n ||
        ts.isTemplateExpression(p) || ts.isParenthesizedExpression(p) || ts.isAsExpression(p)) { n = p; continue; }
    if ((ts.isNewExpression(p) || ts.isCallExpression(p)) && ts.isIdentifier(p.expression) && p.expression.text === 'RegExp') { n = p; continue; }
    break;
  }
  const p = n.parent;
  if (ts.isCallExpression(p) && p.arguments.includes(n)) {
    const callee = p.expression;
    const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) ? callee.text : '';
    // A test title and an assertion message are prose about the code, not a search in it; the test runner and the
    // assert module may be imported under another name (import toets from "node:test").
    const moduleOf = (id) => {
      const f = (decls.get(id) || [])[0];
      if (!f) return '';
      const spec = ts.isImportSpecifier(f) ? f.parent.parent.parent.moduleSpecifier : ts.isImportClause(f) ? f.parent.moduleSpecifier :
        ts.isNamespaceImport(f) ? f.parent.parent.moduleSpecifier : null;
      if (spec) return spec.getText(sf).slice(1, -1);
      // const { default: toets } = await import("node:test")
      let v = f;
      while (v && !ts.isVariableDeclaration(v)) v = v.parent;
      const m = v && v.initializer && /\bimport\(\s*["']([^"']+)["']\s*\)/.exec(v.initializer.getText(sf));
      return m ? m[1] : '';
    };
    const head = ts.isIdentifier(callee) ? callee.text : ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.expression) ? callee.expression.text : '';
    if (['test', 'it', 'describe', 'suite'].includes(name) || /^(node:)?test$/.test(moduleOf(head))) return false;
    const onAssert = head === 'assert' || /^(node:)?assert(\/strict)?$/.test(moduleOf(head));
    if ((name === 'match' || name === 'doesNotMatch') && p.arguments.length >= 2 && p.arguments[1] === n) return fromSource(p.arguments[0]);
    if (onAssert) return false;
    if (SEARCH_METHODS.has(name) && ts.isPropertyAccessExpression(callee)) return fromSource(callee.expression);
    if (EQUALITY.test(name)) return false;
    return true;
  }
  if (ts.isPropertyAccessExpression(p) && p.expression === n && (p.name.text === 'test' || p.name.text === 'exec') && ts.isCallExpression(p.parent)) {
    return fromSource(p.parent.arguments[0]);
  }
  return ts.isArrayLiteralExpression(p) || ts.isVariableDeclaration(p) || ts.isPropertyAssignment(p) || ts.isReturnStatement(p);
}

function languageService(ts, project) {
  const texts = new Map();
  const read = (f) => {
    if (!texts.has(f)) texts.set(f, fs.existsSync(f) ? fs.readFileSync(f, 'utf8') : undefined);
    return texts.get(f);
  };
  const host = {
    getScriptFileNames: () => project.files,
    getScriptVersion: () => '0',
    getScriptSnapshot: (f) => {
      const t = read(f);
      return t === undefined ? undefined : ts.ScriptSnapshot.fromString(t);
    },
    getCurrentDirectory: () => path.dirname(project.configPath),
    getCompilationSettings: () => project.options,
    getDefaultLibFileName: (o) => ts.getDefaultLibFilePath(o),
    getProjectReferences: () => project.refs,
    fileExists: ts.sys.fileExists,
    readFile: ts.sys.readFile,
    readDirectory: ts.sys.readDirectory,
    directoryExists: ts.sys.directoryExists,
    getDirectories: ts.sys.getDirectories,
    realpath: ts.sys.realpath,
  };
  return ts.createLanguageService(host, ts.createDocumentRegistry());
}

// countDiagnostics counts what "tsc --noEmit -p <tsconfig>" would report, through the API and not a child process.
export function countDiagnostics(ts, project) {
  return diagnostics(ts, project).length;
}

// diagnostics lists the problems as "file:line message"; a problem in an included JavaScript file is not a type
// error of the project and is left out.
export function diagnostics(ts, project) {
  const program = ts.createProgram({ rootNames: project.files, options: project.options, projectReferences: project.refs });
  const all = [...program.getConfigFileParsingDiagnostics(), ...program.getOptionsDiagnostics(), ...program.getGlobalDiagnostics(),
    ...program.getSyntacticDiagnostics(), ...program.getSemanticDiagnostics(), ...project.parseErrors];
  return all.filter((d) => !d.file || !JS_EXT.test(d.file.fileName)).map((d) => {
    const where = d.file ? `${d.file.fileName}:${d.file.getLineAndCharacterOfPosition(d.start || 0).line + 1} ` : '';
    return where + ts.flattenDiagnosticMessageText(d.messageText, ' ');
  });
}

// ---- writing, with copies kept in the same layout as limator undo ----

function userCacheDir() {
  if (process.platform === 'win32') {
    if (!process.env.LocalAppData && !process.env.LOCALAPPDATA) throw new Error('%LocalAppData% is not set');
    return process.env.LocalAppData || process.env.LOCALAPPDATA;
  }
  if (process.platform === 'darwin') return path.join(process.env.HOME || '', 'Library', 'Caches');
  if (process.env.XDG_CACHE_HOME) return process.env.XDG_CACHE_HOME;
  if (!process.env.HOME) throw new Error('neither $XDG_CACHE_HOME nor $HOME are defined');
  return path.join(process.env.HOME, '.cache');
}

const sumOf = (data) => crypto.createHash('sha256').update(data).digest('hex');

function stamp() {
  const d = new Date(), p = (n, w = 2) => String(n).padStart(w, '0');
  return `${d.getUTCFullYear()}${p(d.getUTCMonth() + 1)}${p(d.getUTCDate())}T${p(d.getUTCHours())}${p(d.getUTCMinutes())}` +
    `${p(d.getUTCSeconds())}.${p(d.getUTCMilliseconds(), 3)}`;
}

// On Windows a virus scanner or indexer briefly holds a file that was just written, and the rename then fails with
// EPERM, EBUSY or EACCES although nothing is wrong. Retrying with a growing pause is what graceful-fs does; after
// about ten seconds the error is real and is thrown.
const BUSY = new Set(['EPERM', 'EBUSY', 'EACCES']);

export function retryBusy(act, pauses = [50, 100, 200, 400, 800, 1600, 3200, 3200]) {
  for (let i = 0; ; i++) {
    try {
      return act();
    } catch (e) {
      if (!BUSY.has(e.code) || i >= pauses.length) throw e;
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, pauses[i]);
    }
  }
}

// A program that keeps the file open without delete sharing (an editor or a file preview) makes every rename onto it
// fail, however long one waits, while writing into the open file is still allowed. So when the rename keeps failing
// and the file exists, the data is written in place: not atomic, but the caller keeps the original and restores it.
export function writeAtomic(file, data, io = fs, pauses) {
  const tmp = file + '.limator-tmp';
  retryBusy(() => io.writeFileSync(tmp, data), pauses);
  try {
    retryBusy(() => io.renameSync(tmp, file), pauses);
  } catch (e) {
    try { io.unlinkSync(tmp); } catch { /* the temporary file may already be gone */ }
    if (!BUSY.has(e.code) || !io.existsSync(file)) throw e;
    retryBusy(() => io.writeFileSync(file, data), pauses);
  }
}

// applyAndCheck writes the changed files (rel -> {before, after}), keeps the originals as an undo record, type checks
// the project again and restores every file when the check reports more problems than before.
export function applyAndCheck(ts, project, root, changes, before, log = console.log) {
  const abs = path.resolve(root);
  const dir = path.join(userCacheDir(), 'limator', 'undo', sumOf(abs).slice(0, 16), stamp());
  fs.mkdirSync(dir, { recursive: true });
  const record = { root: abs, files: [] };
  const rels = [...changes.keys()].sort();
  // A write that still fails after the retries would leave the tree half renamed, and a half renamed tree does not
  // build. So every file written so far goes back to its original before the error is passed on.
  const written = [];
  try {
    for (const rel of rels) {
      const { before: old, after } = changes.get(rel);
      const keep = path.join(dir, 'files', ...rel.split('/'));
      fs.mkdirSync(path.dirname(keep), { recursive: true });
      fs.writeFileSync(keep, old);
      writeAtomic(path.join(abs, ...rel.split('/')), after);
      written.push(rel);
      record.files.push({ rel, after: sumOf(after) });
    }
  } catch (e) {
    const failed = [];
    for (const rel of written) {
      try { writeAtomic(path.join(abs, ...rel.split('/')), changes.get(rel).before); } catch { failed.push(rel); }
    }
    log(`rename: writing failed (${e.message}); ${written.length - failed.length} of ${written.length} written files restored`);
    if (failed.length) log(`rename: not restored, originals are in ${dir}: ${failed.join(', ')}`);
    throw e;
  }
  fs.writeFileSync(path.join(dir, 'undo.json'), JSON.stringify(record, null, 2));
  const found = diagnostics(ts, project);
  const after = found.length;
  log(`rename: type check found ${before} problems before and ${after} after`);
  if (after <= before) return { code: 0, before, after, undo: dir };
  for (const d of found.slice(0, 30)) log('  ' + d.slice(0, 300));
  for (const rel of rels) writeAtomic(path.join(abs, ...rel.split('/')), changes.get(rel).before);
  fs.renameSync(path.join(dir, 'undo.json'), path.join(dir, 'undone.json'));
  log(`rename: more problems after the rename, so all ${rels.length} files are restored`);
  return { code: 1, before, after, undo: dir };
}

// ---- deciding what may change ----

// Next.js reads these files and names by convention, so their default export and these exported names stay.
const NEXT_FILES = new Set(['page', 'layout', 'route', 'loading', 'error', 'not-found', 'middleware', 'template',
  'default', 'global-error', 'instrumentation']);
const NEXT_NAMES = new Set(['metadata', 'generateMetadata', 'generateStaticParams', 'generateViewport', 'viewport',
  'GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS', 'dynamic', 'dynamicParams', 'revalidate', 'runtime',
  'config', 'fetchCache', 'preferredRegion', 'maxDuration', 'middleware']);
// A function with such a name in a folder called lib or api is taken to send or receive data from outside.
const API_NAME = /fetch|api|request|post|put|get|load|save/i;
const SOURCE_EXT = /\.(ts|tsx|mts|cts)$/;

export function analyze(ts, project, root, opts) {
  const K = ts.SyntaxKind;
  const absRoot = path.resolve(root);
  const ls = languageService(ts, project);
  const program = ls.getProgram();
  const checker = program.getTypeChecker();

  const relOf = (fileName) => {
    const rel = path.relative(absRoot, path.resolve(fileName));
    if (rel === '' || rel.startsWith('..') || path.isAbsolute(rel)) return null;
    return rel.split(path.sep).join('/');
  };
  const inScope = (fileName) => {
    const rel = relOf(fileName);
    if (rel === null || rel.split('/').includes('node_modules') || /\.d\.[mc]?ts$/.test(rel)) return false;
    return !opts.exclude.some((ex) => rel === ex || rel.startsWith(ex + '/'));
  };
  const inLibOrApi = (fileName) => {
    const rel = relOf(fileName);
    return rel !== null && rel.split('/').slice(0, -1).some((s) => s === 'lib' || s === 'api');
  };
  const files = program.getSourceFiles().filter((sf) => inScope(sf.fileName));
  const posKey = (sf, pos) => `${relOf(sf.fileName)}:${byteLen(sf.text.slice(0, pos))}`;
  const lineOf = (sf, pos) => `${relOf(sf.fileName) ?? path.relative(absRoot, sf.fileName).split(path.sep).join('/')}:${sf.getLineAndCharacterOfPosition(pos).line + 1}`;

  // Every string literal, and each part of a dotted one ("card.title" as a translation key), keeps a property or a
  // top-level name with exactly that text: such a literal may look the name up (t("..."), obj[key], a registry).
  // Literals in test files are not counted here: what they name as code is handled by the test text rules below.
  const testGlobs = opts.tests.map(globRegExp);
  const texts = new Set();
  for (const sf of files) {
    if (testGlobs.some((re) => re.test(relOf(sf.fileName)))) continue;
    const walk = (n) => {
      if (ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n)) {
        texts.add(n.text);
        if (/^[\w$.:-]+$/.test(n.text)) for (const part of n.text.split(/[.:]/)) texts.add(part);
      }
      ts.forEachChild(n, walk);
    };
    walk(sf);
  }

  const contract = opts.props ? dataContract() : { decls: new Set(), sinks: [] };

  function dataContract() {
    const decls = new Set();
    const sinks = [];
    const work = [];
    const push = (t) => { if (t) work.push(t); };
    const awaited = (t) => (t && checker.getAwaitedType ? checker.getAwaitedType(t) || t : t);
    const nameOf = (call) => {
      const e = call.expression;
      if (ts.isIdentifier(e)) return e;
      if (ts.isPropertyAccessExpression(e)) return e.name;
      return null;
    };
    const isMember = (call, obj, name) => ts.isPropertyAccessExpression(call.expression) &&
      call.expression.name.text === name && ts.isIdentifier(call.expression.expression) &&
      call.expression.expression.text === obj;
    const isApiCall = (call) => {
      const id = nameOf(call);
      if (!id) return false;
      if (id.text === 'fetch') return true;
      if (!API_NAME.test(id.text)) return false;
      if (inLibOrApi(call.getSourceFile().fileName)) return true;
      let s = checker.getSymbolAtLocation(id);
      if (s && s.flags & ts.SymbolFlags.Alias) s = checker.getAliasedSymbol(s);
      return !!(s && s.declarations && s.declarations.some((d) => inLibOrApi(d.getSourceFile().fileName)));
    };
    const markLiteral = (e) => {
      if (!e) return;
      if (ts.isParenthesizedExpression(e) || ts.isAsExpression(e) || ts.isNonNullExpression(e) ||
          ts.isSpreadElement(e) || ts.isSpreadAssignment(e) || (ts.isSatisfiesExpression && ts.isSatisfiesExpression(e)) ||
          ts.isTypeAssertionExpression(e) || ts.isAwaitExpression(e)) return markLiteral(e.expression);
      if (ts.isArrayLiteralExpression(e)) return e.elements.forEach(markLiteral);
      if (ts.isConditionalExpression(e)) { markLiteral(e.whenTrue); markLiteral(e.whenFalse); return; }
      if (ts.isObjectLiteralExpression(e)) {
        for (const p of e.properties) {
          decls.add(p);
          if (ts.isPropertyAssignment(p)) markLiteral(p.initializer);
          if (ts.isSpreadAssignment(p)) markLiteral(p.expression);
        }
      }
    };
    const sink = (e) => {
      if (!e) return;
      sinks.push({ file: e.getSourceFile().fileName, start: e.getStart(), end: e.end });
      push(checker.getTypeAtLocation(e));
      push(checker.getContextualType(e));
      markLiteral(e);
    };
    const source = (call) => {
      push(awaited(checker.getTypeAtLocation(call)));
      (call.typeArguments || []).forEach((a) => push(checker.getTypeFromTypeNode(a)));
      let n = call;
      while (n.parent && (ts.isAwaitExpression(n.parent) || ts.isParenthesizedExpression(n.parent) || ts.isNonNullExpression(n.parent))) n = n.parent;
      const p = n.parent;
      if (!p) return;
      if (ts.isAsExpression(p) || ts.isTypeAssertionExpression(p) || (ts.isSatisfiesExpression && ts.isSatisfiesExpression(p))) push(checker.getTypeAtLocation(p));
      else if (ts.isVariableDeclaration(p) && p.initializer === n) push(checker.getTypeAtLocation(p.name));
      else if (ts.isReturnStatement(p)) {
        let fn = p.parent;
        while (fn && !ts.isFunctionLike(fn)) fn = fn.parent;
        const sig = fn && checker.getSignatureFromDeclaration(fn);
        if (sig) push(awaited(checker.getReturnTypeOfSignature(sig)));
      }
    };
    const apiFunction = (node, name) => {
      if (!name || !API_NAME.test(name.text) || !inLibOrApi(node.getSourceFile().fileName)) return;
      const sig = checker.getSignatureFromDeclaration(node);
      if (!sig) return;
      push(awaited(checker.getReturnTypeOfSignature(sig)));
      for (const p of node.parameters) push(checker.getTypeAtLocation(p));
    };
    for (const sf of files) {
      const walk = (n) => {
        if (ts.isCallExpression(n)) {
          const stringify = isMember(n, 'JSON', 'stringify');
          const api = isApiCall(n);
          if (stringify || api) n.arguments.forEach(sink);
          if (isMember(n, 'JSON', 'parse') || api ||
              (ts.isPropertyAccessExpression(n.expression) && n.expression.name.text === 'json')) source(n);
        } else if (ts.isPropertyAssignment(n) && ts.isIdentifier(n.name) && n.name.text === 'body') {
          sink(n.initializer);
        } else if (ts.isFunctionDeclaration(n)) {
          apiFunction(n, n.name);
        } else if (ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) && n.initializer &&
                   (ts.isArrowFunction(n.initializer) || ts.isFunctionExpression(n.initializer))) {
          apiFunction(n.initializer, n.name);
        }
        ts.forEachChild(n, walk);
      };
      walk(sf);
    }
    const seen = new Set();
    const libOnly = (t) => {
      const s = t.aliasSymbol || t.symbol;
      return !!(s && s.declarations && s.declarations.length && s.declarations.every((d) => !inScope(d.getSourceFile().fileName)));
    };
    while (work.length) {
      const t = work.pop();
      if (seen.has(t)) continue;
      seen.add(t);
      if (t.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) continue;
      (t.aliasTypeArguments || []).forEach(push);
      if (t.isUnionOrIntersection()) { t.types.forEach(push); continue; }
      if (!(t.flags & ts.TypeFlags.Object)) continue;
      if (t.objectFlags & ts.ObjectFlags.Reference) checker.getTypeArguments(t).forEach(push);
      if (libOnly(t)) continue;
      for (const p of checker.getPropertiesOfType(t)) {
        (p.declarations || []).forEach((d) => decls.add(d));
        const d = p.valueDeclaration || (p.declarations || [])[0];
        if (d) push(checker.getTypeOfSymbolAtLocation(p, d));
      }
      for (const info of checker.getIndexInfosOfType(t)) push(info.type);
    }
    return { decls, sinks };
  }

  const PROP = new Set([K.PropertySignature, K.PropertyDeclaration, K.MethodDeclaration, K.MethodSignature,
    K.PropertyAssignment, K.GetAccessor, K.SetAccessor, K.EnumMember]);
  const DECL = new Set([K.VariableDeclaration, K.BindingElement, K.Parameter, K.FunctionDeclaration,
    K.FunctionExpression, K.ClassDeclaration, K.ClassExpression, K.InterfaceDeclaration, K.TypeAliasDeclaration,
    K.EnumDeclaration, K.TypeParameter]);
  const isParamProperty = (n) => ts.isParameter(n) && (ts.getCombinedModifierFlags(n) &
    (ts.ModifierFlags.Public | ts.ModifierFlags.Private | ts.ModifierFlags.Protected | ts.ModifierFlags.Readonly | ts.ModifierFlags.Override));
  const isProperty = (n) => PROP.has(n.kind) || isParamProperty(n);
  const isTopLevel = (n) => {
    let p = n.parent;
    if (ts.isVariableDeclaration(n)) p = p && p.parent && p.parent.parent;
    return !!p && ts.isSourceFile(p);
  };
  const hasModifier = (n, flag) => (ts.getCombinedModifierFlags(n) & flag) !== 0;
  const exportNames = new Map();
  const exportedAs = (sym, sf) => {
    if (!exportNames.has(sf)) {
      const m = new Map();
      const ms = checker.getSymbolAtLocation(sf);
      for (const e of ms ? checker.getExportsOfModule(ms) : []) {
        const target = e.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(e) : e;
        if (!m.has(target)) m.set(target, new Set());
        m.get(target).add(e.escapedName);
      }
      exportNames.set(sf, m);
    }
    return exportNames.get(sf).get(sym) || new Set();
  };
  // scopeOf is the part of a file in which a declaration is visible; its uses in other files see it through an import.
  const scopeOf = (n) => {
    let p = n.parent;
    const isVar = ts.isVariableDeclaration(n) && p && !(p.flags & (ts.NodeFlags.Let | ts.NodeFlags.Const));
    while (p && !ts.isSourceFile(p) && !ts.isFunctionLike(p) && !ts.isModuleBlock(p) &&
           !(!isVar && (ts.isBlock(p) || ts.isCaseBlock(p) || ts.isForStatement(p) || ts.isForInStatement(p) ||
                        ts.isForOfStatement(p) || ts.isCatchClause(p) || ts.isClassLike(p)))) p = p.parent;
    return p || n.getSourceFile();
  };
  const nodeAt = (sf, pos) => {
    let found = sf;
    const down = (n) => {
      if (pos >= n.getStart(sf) && pos < n.end) {
        found = n;
        ts.forEachChild(n, down);
      }
    };
    ts.forEachChild(sf, down);
    return found;
  };
  const memberNames = (container) => {
    const names = new Set();
    for (const m of container.members || container.properties || []) {
      if (m.name && (ts.isIdentifier(m.name) || ts.isStringLiteral(m.name))) names.add(m.name.text);
    }
    if (ts.isClassLike(container) || ts.isInterfaceDeclaration(container)) {
      try { for (const p of checker.getPropertiesOfType(checker.getTypeAtLocation(container))) names.add(p.name); } catch { /* no type */ }
    }
    if (ts.isClassLike(container)) {
      for (const m of container.members) {
        if (ts.isConstructorDeclaration(m)) for (const p of m.parameters) if (isParamProperty(p) && ts.isIdentifier(p.name)) names.add(p.name.text);
      }
    }
    return names;
  };
  // usesOf names the first identifier written as text inside the ranges that refers to one of the symbols.
  const usesOf = (text, ranges, symbols) => {
    for (const r of ranges) {
      const sf = program.getSourceFile(r.file);
      if (!sf) continue;
      let hit = null;
      const walk = (n) => {
        if (hit || n.end <= r.start || n.pos >= r.end) return;
        if (ts.isIdentifier(n) && n.text === text && symbols.has(checker.getSymbolAtLocation(n))) {
          hit = lineOf(sf, n.getStart(sf));
          return;
        }
        ts.forEachChild(n, walk);
      };
      walk(sf);
      if (hit) return hit;
    }
    return null;
  };
  const containerOf = (decl) => (ts.isParameter(decl) ? decl.parent.parent : decl.parent);
  const meaning = ts.SymbolFlags.Value | ts.SymbolFlags.Type | ts.SymbolFlags.Namespace | ts.SymbolFlags.Alias;

  const plan = [];
  const edits = new Map();
  const occupied = new Map();
  const planned = new Map();
  const plannedMembers = new Map();
  const seen = new Set();
  const declNames = new Set();
  const accepted = new Map();
  const dropped = new Map();
  const renameOpts = { providePrefixAndSuffixTextForRename: true, useAliasesForRenames: false };

  const consider = (sf, node) => {
    const nameNode = node.name;
    const name = nameNode.text;
    if (name === 'this' || name === 'constructor') return;
    declNames.add(name);
    const sym = checker.getSymbolAtLocation(nameNode);
    if (!sym || seen.has(sym)) return;
    seen.add(sym);
    const start = nameNode.getStart(sf);
    const key = posKey(sf, start);
    const cat = isProperty(node) ? 'prop' : isTopLevel(node) ? 'top' : 'local';
    const keep = (target, reason) => plan.push({ key, old: name, next: target, state: 'kept', reason, cat });
    if (opts.skip.has(name)) return keep('', 'on the skip list');
    const [next, why] = translateIdent(name, opts.words, opts.known);
    if (!next) {
      if (why) keep('', why);
      return;
    }
    const prop = isProperty(node);
    if (prop && !opts.props) return keep(next, 'a property name; -props yes renames it');
    if (ts.isBindingElement(node) && !node.propertyName && ts.isObjectBindingPattern(node.parent)) {
      return keep(next, 'destructured under the name of its property');
    }
    const base = path.basename(sf.fileName).replace(/\.[^.]+$/, '');
    if (NEXT_FILES.has(base) && (hasModifier(node, ts.ModifierFlags.Default) || exportedAs(sym, sf).has('default'))) {
      return keep(next, 'default export of a Next.js route file');
    }
    if (NEXT_NAMES.has(name) && isTopLevel(node)) return keep(next, 'a name Next.js reads by convention');
    if ((prop || isTopLevel(node)) && texts.has(name)) return keep(next, 'the name also appears as text (string literal)');
    if (prop && contract.decls.has(node)) return keep(next, 'part of a data contract (JSON, fetch or an api function)');
    const info = ls.getRenameInfo(sf.fileName, start, { allowRenameOfImportPath: false });
    if (!info.canRename) return keep(next, 'the language service refuses: ' + info.localizedErrorMessage);
    const locs = ls.findRenameLocations(sf.fileName, start, false, false, renameOpts);
    if (!locs || locs.length === 0) return keep(next, 'the language service found no uses');
    const sources = new Map();
    for (const loc of locs) {
      if (!inScope(loc.fileName)) return keep(next, 'a use lies outside the folder, in node_modules or in a declaration file');
      const lsf = program.getSourceFile(loc.fileName);
      sources.set(loc, lsf);
      const ch = lsf.text[loc.textSpan.start];
      if (ch === '"' || ch === "'" || ch === '`') return keep(next, 'a use is a string literal (' + lineOf(lsf, loc.textSpan.start) + ')');
      if (lsf.text.slice(loc.textSpan.start, loc.textSpan.start + loc.textSpan.length) !== name) {
        return keep(next, 'a use is not written as the name (' + lineOf(lsf, loc.textSpan.start) + ')');
      }
      if (prop && contract.sinks.some((s) => s.file === loc.fileName && loc.textSpan.start >= s.start && loc.textSpan.start < s.end)) {
        return keep(next, 'a use reaches JSON, fetch or an api function (' + lineOf(lsf, loc.textSpan.start) + ')');
      }
      // An import or export that resolves to another declaration of the same name (a local value merged with an
      // imported type) would be renamed for one of them only; measured on a real tree: "declares X locally, but
      // it is not exported" after the type moved and the function stayed.
      const at = nodeAt(lsf, loc.textSpan.start);
      if (at.parent && (ts.isImportSpecifier(at.parent) || ts.isExportSpecifier(at.parent) || ts.isImportClause(at.parent))) {
        let s = checker.getSymbolAtLocation(at);
        if (s && s.flags & ts.SymbolFlags.Alias) s = checker.getAliasedSymbol(s);
        if (s && s !== sym) return keep(next, 'an import or export of it also carries another declaration (' + lineOf(lsf, loc.textSpan.start) + ')');
      }
      // Two declarations at one position (a type and a value of the same name, merged by an import) must move
      // together or not at all; renaming one of them leaves the other half behind, so both keep their names.
      const o = occupied.get(loc.fileName + ':' + loc.textSpan.start);
      if (o && o !== key) {
        if (!dropped.has(o)) dropped.set(o, key);
        return keep(next, 'shares a position with the rename of ' + o);
      }
    }
    if (prop) {
      for (const loc of locs) {
        const at = nodeAt(sources.get(loc), loc.textSpan.start);
        const decl = at.parent;
        if (!decl || !(isProperty(decl) || ts.isShorthandPropertyAssignment(decl)) || decl.name !== at) continue;
        const c = containerOf(decl);
        if (memberNames(c).has(next) || (plannedMembers.get(c) || new Set()).has(next)) {
          return keep(next, 'the new name ' + next + ' is already a member (' + lineOf(sources.get(loc), loc.textSpan.start) + ')');
        }
      }
    } else {
      const globals = new Set();
      for (const loc of locs) {
        const at = nodeAt(sources.get(loc), loc.textSpan.start);
        const other = checker.resolveName ? checker.resolveName(next, at, meaning, false) :
          checker.getSymbolsInScope(at, meaning).find((s) => s.name === next);
        if (!other) continue;
        // A global from a library (lib.dom declares name, status, event, ...) may be shadowed by a local, as long as
        // nothing in the scope of the renamed declaration uses that global; a name from the project itself may not.
        const global = (other.declarations || []).length > 0 && other.declarations.every((d) => !inScope(d.getSourceFile().fileName));
        if (!global) return keep(next, 'the new name ' + next + ' is already visible at ' + lineOf(sources.get(loc), loc.textSpan.start));
        globals.add(other);
      }
      const declFile = sf.fileName, scope = scopeOf(node);
      const mine = { ranges: [], locs: locs.map((l) => ({ file: l.fileName, pos: l.textSpan.start })) };
      mine.ranges.push({ file: declFile, start: scope.pos, end: scope.end });
      for (const l of locs) if (l.fileName !== declFile) mine.ranges.push({ file: l.fileName, start: 0, end: Infinity });
      if (globals.size > 0) {
        const used = usesOf(next, mine.ranges, globals);
        if (used) return keep(next, 'the new name ' + next + ' would hide a global used at ' + used);
      }
      const inside = (ls2, ranges) => ls2.some((l) => ranges.some((r) => r.file === l.file && l.pos >= r.start && l.pos < r.end));
      for (const other of planned.get(next) || []) {
        if (inside(mine.locs, other.ranges) || inside(other.locs, mine.ranges)) {
          return keep(next, 'another rename to ' + next + ' (' + other.key + ') shares its scope');
        }
      }
      mine.key = key;
      if (!planned.has(next)) planned.set(next, []);
      planned.get(next).push(mine);
    }
    if (prop) {
      for (const loc of locs) {
        const at = nodeAt(sources.get(loc), loc.textSpan.start);
        if (at.parent && at.parent.name === at) {
          const c = containerOf(at.parent);
          if (!plannedMembers.has(c)) plannedMembers.set(c, new Set());
          plannedMembers.get(c).add(next);
        }
      }
    }
    const replacements = [];
    for (const loc of locs) {
      const lsf = sources.get(loc);
      const at = nodeAt(lsf, loc.textSpan.start);
      const p = at.parent;
      const shorthand = p && p.name === at && ((ts.isBindingElement(p) && !p.propertyName && ts.isObjectBindingPattern(p.parent)) ||
        ts.isShorthandPropertyAssignment(p));
      if (shorthand) {
        // { x } is both a property and a local. The prefix the language service offers is wrong for a binding from
        // a module namespace (const { X } = await import("./m") got "X: New", which loses both), so the form is
        // decided here: the local renamed gives "x: new", the property renamed gives "new: x".
        // An imported local ({ setX } with setX imported) is the import alias; its target is what the rename moves.
        let local = ts.isShorthandPropertyAssignment(p) ? checker.getShorthandAssignmentValueSymbol(p) : checker.getSymbolAtLocation(at);
        if (local && local.flags & ts.SymbolFlags.Alias) local = checker.getAliasedSymbol(local);
        replacements.push(local === sym ? `${name}: ${next}` : `${next}: ${name}`);
      } else if (loc.prefixText || loc.suffixText) {
        return keep(next, 'the language service asks for an alias (' + lineOf(lsf, loc.textSpan.start) + ')');
      } else {
        replacements.push(next);
      }
    }
    locs.forEach((loc, i) => {
      occupied.set(loc.fileName + ':' + loc.textSpan.start, key);
      if (!edits.has(loc.fileName)) edits.set(loc.fileName, []);
      edits.get(loc.fileName).push({ start: loc.textSpan.start, length: loc.textSpan.length, text: replacements[i], key });
    });
    accepted.set(key, { row: plan.length, locs });
    plan.push({ key, old: name, next, state: 'renamed', reason: '', uses: locs.length, cat });
  };

  for (const sf of files) {
    if (!SOURCE_EXT.test(sf.fileName)) continue;
    const walk = (n) => {
      if ((DECL.has(n.kind) || PROP.has(n.kind)) && n.name && ts.isIdentifier(n.name)) consider(sf, n);
      ts.forEachChild(n, walk);
    };
    walk(sf);
  }
  const dropRow = (k, reason) => {
    const a = accepted.get(k);
    if (!a || plan[a.row].state !== 'renamed') return;
    Object.assign(plan[a.row], { state: 'kept', reason });
    for (const loc of a.locs) {
      edits.set(loc.fileName, (edits.get(loc.fileName) || []).filter((e) => e.key !== k));
      if (edits.get(loc.fileName).length === 0) edits.delete(loc.fileName);
    }
  };
  for (const [k, by] of dropped) dropRow(k, 'shares a position with the rename of ' + by);

  // Tests that read source files look for code fragments in literals ("zetMelding(", /\.titel/), and scripts in
  // plain JavaScript reach modules through values of type any (mod.alleWoorden()). Neither is a reference the
  // language service can see, so such a mention keeps the declaration, or with -testtext rewrite moves along.
  const textOf = new Map();
  const mentions = new Map();
  const searched = new Map();
  const otherNames = new Map();
  const noteOther = (n) => {
    if (!n.name || !ts.isIdentifier(n.name) || !(DECL.has(n.kind) || PROP.has(n.kind))) return;
    const c = isProperty(n) ? 'prop' : isTopLevel(n) ? 'top' : 'local';
    if (!otherNames.has(n.name.text)) otherNames.set(n.name.text, new Set());
    otherNames.get(n.name.text).add(c);
  };
  const note = (map, name, where) => {
    if (!map.has(name)) map.set(name, []);
    map.get(name).push(where);
  };
  for (const rel of matchingFiles(absRoot, opts.tests)) {
    if (!/\.(ts|tsx|mts|cts|js|jsx|mjs|cjs)$/i.test(rel) || /\.d\.[mc]?ts$/i.test(rel)) continue;
    if (opts.exclude.some((ex) => rel === ex || rel.startsWith(ex + '/'))) continue;
    const abs = path.resolve(absRoot, ...rel.split('/'));
    const outside = rel.startsWith('../');
    let sf = program.getSourceFile(abs);
    const inProgram = !!sf;
    if (!sf) {
      const kind = /\.tsx$/i.test(rel) ? ts.ScriptKind.TSX : /\.jsx$/i.test(rel) ? ts.ScriptKind.JSX : JS_EXT.test(rel) ? ts.ScriptKind.JS : ts.ScriptKind.TS;
      sf = ts.createSourceFile(abs, fs.readFileSync(abs, 'utf8'), ts.ScriptTarget.Latest, true, kind);
    }
    textOf.set(sf.fileName, sf.text);
    const candidateFile = inProgram && SOURCE_EXT.test(rel);
    const decls = new Map();
    const collect = (n) => {
      if ((ts.isVariableDeclaration(n) || ts.isFunctionDeclaration(n) || ts.isParameter(n) || ts.isImportSpecifier(n) ||
           ts.isImportClause(n) || ts.isNamespaceImport(n) || ts.isBindingElement(n)) && n.name && ts.isIdentifier(n.name)) {
        if (!decls.has(n.name.text)) decls.set(n.name.text, []);
        decls.get(n.name.text).push(n);
      }
      ts.forEachChild(n, collect);
    };
    collect(sf);
    const walk = (n) => {
      let raw = null, value = null;
      const isRegex = n.kind === ts.SyntaxKind.RegularExpressionLiteral;
      if (ts.isStringLiteral(n) || ts.isNoSubstitutionTemplateLiteral(n)) { raw = sf.text.slice(n.getStart(sf), n.end); value = n.text; }
      else if (ts.isTemplateHead(n) || ts.isTemplateMiddle(n) || ts.isTemplateTail(n)) { raw = sf.text.slice(n.getStart(sf), n.end); value = n.text; }
      else if (n.kind === ts.SyntaxKind.RegularExpressionLiteral) {
        const all = sf.text.slice(n.getStart(sf), n.end);
        raw = all.slice(0, all.lastIndexOf('/') + 1);
        value = raw.slice(1, -1);
      }
      if (raw !== null) {
        // Only a literal searched for in source text names code; prose ("totaal: gemiddelde over de antwoorden") is
        // never rewritten and names no code either.
        if (!literalSearchesSource(ts, sf, n, decls)) return;
        const base = n.getStart(sf);
        for (const m of codeMentions(raw, value, isRegex)) {
          if (m.prose) continue;
          note(mentions, m.name, { file: sf.fileName, pos: base + m.start, sf, kind: m.kind, outside });
          if (!searched.has(m.name)) searched.set(m.name, new Set());
          searched.get(m.name).add(m.kind);
        }
        return;
      }
      const untyped = (e) => !inProgram || (checker.getTypeAtLocation(e).flags & ts.TypeFlags.Any) !== 0;
      if (ts.isPropertyAccessExpression(n) && ts.isIdentifier(n.name) && !(inProgram && checker.getSymbolAtLocation(n.name))) {
        note(mentions, n.name.text, { file: sf.fileName, pos: n.name.getStart(sf), sf, kind: 'member', outside });
      }
      // const { laatsteWeken } = await laad(...) on a value of type any: the property cannot be followed and the
      // binding cannot be rewritten as text, so the declaration it names keeps its name.
      if (ts.isBindingElement(n) && ts.isObjectBindingPattern(n.parent) && n.parent.parent && ts.isVariableDeclaration(n.parent.parent) &&
          n.parent.parent.initializer && untyped(n.parent.parent.initializer)) {
        const key = n.propertyName || n.name;
        if (ts.isIdentifier(key)) note(mentions, key.text, { file: sf.fileName, pos: key.getStart(sf), sf, kind: 'bind', outside });
      }
      // A declaration the run does not consider (in a JavaScript file) shares its name with what a test may mean;
      // so does one in a declaration file of the project, collected below.
      if (!candidateFile) noteOther(n);
      ts.forEachChild(n, walk);
    };
    walk(sf);
  }
  for (const sf of program.getSourceFiles()) {
    const rel = relOf(sf.fileName);
    if (!(sf.isDeclarationFile || JS_EXT.test(sf.fileName)) || rel === null || rel.split('/').includes('node_modules')) continue;
    const walk = (n) => {
      noteOther(n);
      ts.forEachChild(n, walk);
    };
    walk(sf);
  }
  // A class name in a stylesheet and a name declared in a script outside the program (public/sw.js) can be what a
  // test means by the same word: grootte("stapTekst") reads the stylesheet, /u\.origin !== oorsprong/ the worker.
  for (const rel of sourceFiles(absRoot)) {
    const abs = path.join(absRoot, ...rel.split('/'));
    if (/\.css$/i.test(rel)) {
      for (const m of fs.readFileSync(abs, 'utf8').matchAll(/\.([A-Za-z_][\w-]*)/g)) {
        if (!otherNames.has(m[1])) otherNames.set(m[1], new Set());
        for (const c of ['prop', 'top', 'local']) otherNames.get(m[1]).add(c);
      }
    } else if (JS_EXT.test(rel) && !program.getSourceFile(abs) && fs.statSync(abs).size < 2_000_000) {
      const walk = (n) => {
        noteOther(n);
        ts.forEachChild(n, walk);
      };
      walk(ts.createSourceFile(abs, fs.readFileSync(abs, 'utf8'), ts.ScriptTarget.Latest, true, ts.ScriptKind.JS));
    }
  }
  const testEdits = [];
  // A new name that a test already searches for in source text while the project declares no such name ("fetch("
  // in a check that forbids direct calls, /skipLabel/ in a check that a step cannot be skipped) would make that
  // test find what it did not find before; measured on a real tree: haal -> fetch, overslaanLabel -> skipLabel.
  // A call ("fetch(") counts even when the project has a declaration of that name: the test may mean the global.
  const at0 = (w) => lineOf(w.sf, w.pos);
  for (const r of plan) {
    const kinds = searched.get(r.next);
    if (r.state === 'renamed' && kinds && (kinds.has('call') || (!declNames.has(r.next) && !otherNames.has(r.next)))) {
      dropRow(r.key, 'a test searches source text for the new name ' + r.next + ' (' + at0(mentions.get(r.next)[0]) + ')');
    }
  }
  if (mentions.size) {
    const byName = new Map();
    for (const r of plan) {
      if (!byName.has(r.old)) byName.set(r.old, []);
      byName.get(r.old).push(r);
    }
    const at = (w) => lineOf(w.sf, w.pos);
    for (const [name, rows] of byName) {
      if (!rows.some((r) => r.state === 'renamed')) continue;
      const all = mentions.get(name);
      if (!all) continue;
      // Only declarations a mention can mean count: ".naam" in a test is a property read, not the local naam.
      const reach = new Set(all.flatMap((w) => [...MENTION_REACHES[w.kind]]));
      const meant = rows.filter((r) => reach.has(r.cat));
      if (!meant.some((r) => r.state === 'renamed')) continue;
      const code = all.filter((w) => meant.some((r) => MENTION_REACHES[w.kind].has(r.cat)));
      const others = otherNames.get(name) || new Set();
      const nexts = new Set(meant.filter((r) => r.state === 'renamed').map((r) => r.next));
      let why = '';
      const bound = code.find((w) => w.kind === 'bind');
      if (!opts.testRewrite) why = 'a test names it as code (' + at(code[0]) + '); -testtext rewrite renames it';
      else if (bound) why = 'a script destructures it from a value the language service cannot follow (' + at(bound) + ')';
      else if (code.some((w) => w.outside)) why = 'a file outside the folder names it as code (' + at(code.find((w) => w.outside)) + '); that file is not changed';
      else if (meant.some((r) => r.state !== 'renamed') || [...others].some((c) => reach.has(c)) || nexts.size > 1) {
        why = 'a test names it as code and not every declaration of that name gets the same new name (' + at(code[0]) + ')';
      }
      if (why) {
        for (const r of meant) if (r.state === 'renamed') dropRow(r.key, why);
        continue;
      }
      const next = [...nexts][0];
      for (const w of code) {
        testEdits.push({ key: `${relOf(w.file)}:${byteLen(w.sf.text.slice(0, w.pos))}`, old: name, next, state: 'test-literal', reason: '' });
        if (!edits.has(w.file)) edits.set(w.file, []);
        edits.get(w.file).push({ start: w.pos, length: name.length, text: next, key: 'test:' + name });
      }
    }
  }
  plan.push(...testEdits);

  const changes = new Map();
  for (const [file, list] of edits) {
    const sf = program.getSourceFile(file) || { text: textOf.get(file) };
    list.sort((a, b) => a.start - b.start);
    for (let i = 1; i < list.length; i++) {
      if (list[i].start < list[i - 1].start + list[i - 1].length) throw new Error(`overlapping edits in ${file} at ${list[i].start}`);
    }
    let out = sf.text;
    for (let i = list.length - 1; i >= 0; i--) out = out.slice(0, list[i].start) + list[i].text + out.slice(list[i].start + list[i].length);
    changes.set(relOf(file), { before: fs.readFileSync(file), after: Buffer.from(out, 'utf8'), positions: list.length });
  }
  return { plan, changes };
}

// ---- command line ----

function writePlan(file, plan) {
  const rows = [...plan].sort((a, b) => (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
  let out = 'position\told\tnew\tstate\treason\n';
  for (const r of rows) out += `${r.key}\t${r.old}\t${r.next}\t${r.state}\t${r.reason}\n`;
  fs.writeFileSync(file, out);
}

// run carries out one command line and returns the exit code: 0 done, 1 refused or restored, 2 usage.
export function run(argv, log = console.log, warn = console.error) {
  if (argv.length < 1 || (argv.length - 1) % 2 !== 0) {
    warn(USAGE);
    return 2;
  }
  const opt = {};
  for (let i = 1; i < argv.length; i += 2) opt[argv[i]] = argv[i + 1];
  const known = new Set(['-words', '-known', '-skip', '-exclude', '-p', '-props', '-n', '-o', '-include', '-tests', '-testtext']);
  for (const k of Object.keys(opt)) {
    if (!known.has(k)) {
      warn(`ts-rename: unknown option ${k}\n${USAGE}`);
      return 2;
    }
  }
  try {
    if (!opt['-words']) throw new Error('rename needs -words file (word<TAB>translation per line)');
    if (opt['-props'] && !['yes', 'no'].includes(opt['-props'])) throw new Error('-props takes yes or no');
    if (opt['-testtext'] && !['rewrite', 'keep'].includes(opt['-testtext'])) throw new Error('-testtext takes rewrite or keep');
    const root = path.resolve(argv[0]);
    const include = splitGlobs(opt['-include']);
    const opts = {
      include,
      tests: opt['-tests'] !== undefined ? splitGlobs(opt['-tests']) : [...include, '**/*.test.*'],
      testRewrite: opt['-testtext'] === 'rewrite',
      words: readWordFile(opt['-words']),
      known: readNameSet(opt['-known']),
      skip: readNameSet(opt['-skip']),
      props: opt['-props'] === 'yes',
      exclude: (opt['-exclude'] || '').split(';').map((s) => s.trim().replaceAll('\\', '/').replace(/^\/+|\/+$/g, '')).filter(Boolean),
    };
    const dryRun = !!opt['-n'];
    const ts = loadTypeScript(root);
    const project = addIncludes(loadProject(ts, root, opt['-p']), root, include);
    const { plan, changes } = analyze(ts, project, root, opts);
    if (opt['-o']) writePlan(opt['-o'], plan);
    const renamed = plan.filter((r) => r.state === 'renamed').length;
    const kept = plan.filter((r) => r.state === 'kept').length;
    const literals = plan.length - renamed - kept;
    let positions = 0;
    for (const c of changes.values()) positions += c.positions;
    log(`rename: ${renamed} declarations renamed, ${kept} kept with a reason, ${positions} positions in ${changes.size} files`);
    if (literals > 0) log(`rename: ${literals} mentions in test literals rewritten (state test-literal in the plan)`);
    const reasons = new Map();
    for (const r of plan) {
      if (r.state !== 'kept') continue;
      const group = r.reason.replace(/ \([^)]*\)/g, '').replace(/^(no translation for|upper-case word|the new name|another rename to|would become the reserved name|shares a position with the rename of|a test searches source text for the new name) .*/, '$1 ...');
      reasons.set(group, (reasons.get(group) || 0) + 1);
    }
    for (const [g, n] of [...reasons].sort((a, b) => b[1] - a[1])) log(`  kept ${n}\t${g}`);
    if (dryRun || changes.size === 0) return 0;
    const before = countDiagnostics(ts, project);
    return applyAndCheck(ts, project, root, changes, before, log).code;
  } catch (e) {
    warn('ts-rename: ' + (e && e.message ? e.message : e));
    return 1;
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = run(process.argv.slice(2));
}
