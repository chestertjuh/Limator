# Limator

Offline code hygiene for codebases that grow faster than people can read them.

Limator scans a local folder, counts what is wrong per rule, and refuses changes that make a count go up. It runs on CPU only: no AI, no network, no telemetry. The same input always gives the same report and the same hash.

Status: 0.15.0, early. Go rules, text rules for any file type, rules as data, exceptions with a reason, import of other tools' output, JSON, SARIF and HTML reports. The HTML report is one file that opens in any browser, with no server and nothing loaded from outside. Every rule has a test.

## Use

```
go build -o limator .
limator rules
limator scan   ./myproject
limator report ./myproject -o report.json
limator report ./myproject -o report.sarif -f sarif
limator report ./myproject -o report.html -f html
limator gate   ./myproject -b baseline.json
limator fix    ./myproject -n yes
limator fix    ./myproject
limator inventory ./myproject -o inventory.json
limator inventory ./myproject -o bom.json -f cyclonedx
limator audit  ./myproject -o audit.json
limator readlist ./myproject -n 20
limator read   ./myproject -who alice -f internal/auth/login.go
limator coverage ./myproject
```

`gate` writes the baseline on the first run. After that it exits 1 when any rule count rises, and tightens the baseline when a count drops. Delete the baseline to start over after adding rules.

## Built-in rules

| ID | Name | What it finds |
|---|---|---|
| H001 | tool-health | an imported tool produced no usable output |
| H002 | unused-exception | an exception in the config matches nothing |
| L000 | parse-error | Go file does not parse |
| L001 | comment-pattern | comment matches a forbidden pattern from the config |
| L002 | swallowed-scan | `Scan(...) == nil`, the error is dropped |
| L003 | rows-err | loop over `Next` with `Scan` but `Err` is never checked |
| L004 | blank-call | call result discarded with `_ =` |
| L005 | invisible-char | zero-width or invisible character |
| L006 | file-doc | Go file has no leading comment saying what it is for |
| L007 | file-length | file longer than `max_file_lines` |
| L008 | line-length | line longer than `max_line_length` |

## Config

Optional `limator.json` in the scanned folder, or pass `-c path`.

```json
{
  "comment_patterns": ["TICKET-[0-9]+"],
  "max_file_lines": 1000,
  "max_line_length": 160,
  "skip_dirs": ["vendor", "node_modules", ".git", "tmp-*"],
  "extensions": [".go", ".ts", ".tsx"],
  "rules": [
    {"id": "X001", "name": "inline-style", "pattern": "style=\\{\\{", "files": "*.tsx", "msg": "inline style"}
  ],
  "exceptions": [
    {"rule": "L004", "path": "internal/legacy/", "reason": "scheduled for removal"}
  ],
  "imports": [
    {"id": "S001", "name": "staticcheck", "file": "staticcheck.txt"}
  ]
}
```

- `rules` are your own rules as data: a regular expression checked per line, for files whose name matches `files`.
- `exceptions` need a reason. A path ending in `/` matches a folder; otherwise it is a glob on the path or the file name. An exception that matches nothing is reported as H002.
- `imports` read the saved text output of another tool (`file:line: message` lines, path relative to the config). Limator does not run other programs. If the output is missing or shows a crash, that is reported as H001 and never silently ignored.

## Fix

`fix` changes Go files in place. It removes comments that match `comment_patterns` and strips invisible characters from comments. With `"fix_scope": "group"` it removes the whole comment block that contains a match; the default removes only the matching comment. With `"fix_scope": "smart"` it removes only the reference itself when the line also carries real explanation (a bracketed aside, or a leading `REF:`), drops a line that holds nothing else, and leaves every other match untouched and counts it as left for review; those stay visible as L001 findings. `-n yes` shows what would change without writing, and `-o changes.json` writes every change with its line before and after. Files are replaced through a temporary file (or written in place when another program holds the file open), and a copy of each changed file is kept outside the scanned folder. `limator undo <dir>` puts the copies of the last fix back; a file that changed after the fix is left alone.

Scanning uses every processor core and keeps the findings of unchanged files in the user cache folder, so a second scan only reads and hashes. The report is the same with and without it; `"no_cache": true` turns it off.

Every change is proven before it is written: the code tokens of the file must be identical before and after, so only comments can differ. Directives such as `//go:build` are never touched, and files that import `C` are skipped.

## Web UI

`limator-ui` is a separate small program for doing all of this from the browser.

```
go build -o limator-ui ./cmd/limator-ui
limator-ui -dir /full/path/to/myproject -who yourname
```

| Tab | What it does |
|---|---|
| Overview | counts per rule, the report hash, scan again, check the gate, fetch vulnerability data |
| Findings | every finding, filtered by rule, level and text; show the code around it; accept one line or the whole file with a reason |
| Security | secrets, risky calls and known vulnerabilities on their own |
| Fix | every change the fix would make, before and after, for Go and for TypeScript and JavaScript line comments; apply it; undo the last fix |
| Review | the matches the fix leaves alone, for rewriting by hand; keep a line as it is (remembered), skip it for now, or accept the whole file |
| Reading list | the functions most worth reading; mark one as read |
| Headers | Go files without a leading comment, with a suggestion; add your own line |
| Audit | the audit summary |
| Inventory | dependencies with their licenses |
| Reports and folder | download the HTML, SARIF and JSON reports, the audit, the inventory and the CycloneDX file; open another folder |

Flags: `-c config`, `-who name` (recorded with a read mark), `-lang en|nl`, `-b baseline.json` (default `limator-baseline.json` beside the config), `-vulndb folder` (default the `vuln_db` of the config; the update button sets one up when there is none), `-port`, `-bin`. The overview can also write a pre-commit hook that runs the gate on every commit.

It listens on 127.0.0.1 only and prints a link with a random token. Requests without the token, with another Host or from another origin are refused. The page loads nothing from outside and carries a content security policy. Applying a fix and undoing one ask for confirmation, and a preview never writes. It starts the scanner as a separate process, so the scanner itself still contains no network code.
The reading list can weigh how often a file changes. Write the changed paths to a file, for example with `git log --since=90.days --name-only --format= > churn.txt`, and name it as `"churn_file"` in the config; a file that changes often moves up the list. Limator reads the file and never starts git itself.

## Keeping it clean

`limator hook <dir>` writes a git pre-commit hook that runs the gate, so a commit that adds findings is stopped. It leaves a hook it did not write alone. For a nightly run, schedule `limator gate <dir> -b baseline.json` with the scheduler of the system.

`limator headers <dir> -o headers.json` lists the Go files without a leading comment, each with a suggestion made from the names in the file. `limator header <dir> -f file.go -text "..."` adds the line you wrote, after proving the code is unchanged, and `limator undo` takes it back.

An exception can cover one line: give it `"line"` with a piece of that source line, next to `rule`, `path` and `reason`. It keeps holding when the line moves.

With `"fix_scope": "smart"` the fix also rewrites `//` comments that stand on their own line in TypeScript and JavaScript files. Block comments, comments behind code and anything the fix cannot prove unchanged are left for review.
## Inventory and audit

`inventory` writes a register of every scanned file (path, line count, SHA-256, and the leading comment of Go files) and of every dependency found in `go.mod` and `package.json` files, with the license where it can be read locally. Go licenses are read from `vendor` or the module cache, npm licenses from `node_modules`. Nothing is downloaded; what cannot be read locally is listed as `unknown`. `-f cyclonedx` writes the dependencies as a CycloneDX 1.5 document.

`audit` writes one document for a revision: tool version, the SHA-256 of the config, the count per rule, every exception with its reason, the inventory totals, the licenses in use, and a hash over all of it. The same input gives the same document. It also lists which ISO/IEC 27001:2022 controls this evidence can support. It is evidence for an audit, not a statement of compliance.

## Security checks

These run as part of every scan.

| ID | Name | What it finds |
|---|---|---|
| SEC001 | secret | private keys, access keys, tokens and hard-coded passwords, in code and in config files such as `.env`, `.json` and `.yml` |
| SEC010 | sql-format | SQL text built with `fmt.Sprintf` or string concatenation and passed to `Query` or `Exec` |
| SEC011 | tls-skip-verify | `InsecureSkipVerify: true` |
| SEC012 | weak-crypto | import of `crypto/md5`, `crypto/sha1`, `crypto/des` or `crypto/rc4` |
| SEC013 | world-writable | files or folders created with a world-writable mode |
| SEC020 | vulnerable-dep | a Go module version listed in a local copy of the Go vulnerability database |

A secret is never written to a report; a finding only names the kind and the line. Files of any size are searched; only binary files are skipped. For SEC020 set `"vuln_db"` to a folder holding an unpacked copy of the Go vulnerability database. Limator reads it from disk and never downloads it. The match is on module and version, not on whether the vulnerable code is reached, so it can over-report. If the folder is missing or empty, that is reported as H001.

This is static analysis of source text. It does not replace a penetration test of a running system.

## Reading list and read coverage

Code can grow faster than anyone can read it. Limator does not ask you to read everything; it tells you what to read first and keeps track of what a person has read.

`readlist` ranks every Go function that nobody has marked as read. The score is `3 x sensitive areas + complexity + 2 x findings`; layout findings (file-doc, file-length, line-length) are not counted. Sensitive areas are detected from the code: SQL calls, cryptography, starting processes, HTTP handlers, writing or deleting files, and names that point at authentication or tenancy. Test files are left out.

`read` records that a person read a file or one function. The record stores a hash of the code tokens of each function, so a mark stays valid when only comments change and expires as soon as the code changes. Marks are kept in `.limator-read.json` in the scanned folder (or `read_file` in the config); commit that file with the code.

`coverage` prints how many functions, and how many sensitive functions, currently carry a valid mark. The same numbers are part of the audit document.

## Rule packs and plug-ins

A rule pack is a JSON file with `rules` and `comment_patterns`, shared between projects. The config names each pack with its SHA-256; a pack whose content does not match the pinned hash is refused, so a pack cannot change unnoticed.

```json
{"packs": [{"file": "packs/go-web.json", "sha256": "..."}]}
```

A plug-in is any program that writes its results to a file. Limator reads that file through `imports`: plain `file:line: message` lines, or a SARIF document when the file name ends in `.sarif`. Limator never starts the program itself.

## Translating names and texts

Code written in one language can be moved to another in two steps, both offline.

**Names.** `limator-rename` renames Go identifiers from a word list, using the Go type checker so every use follows its declaration. It loads each build you list (operating system and build tags) and only renames when nothing can change meaning: a name that would collide with, shadow or capture another name keeps its name, and so does an exported field without a `json` tag, a name that occurs as text (reflection, templates, tests that list names) and a method whose interface partners cannot all follow. Every kept name is in the plan with its reason.

```
go build -o limator-rename ./cmd/limator-rename
limator-rename ./module -words words.tsv -known source-words.txt -builds "linux;linux:tagA;windows" -n yes -o plan.tsv
limator-rename ./module -words words.tsv -known source-words.txt -builds "linux;linux:tagA;windows" -o plan.tsv
```

`words.tsv` holds `word<TAB>translation` per line. A key may be two or three words (`wait for<TAB>...`), and `=name<TAB>...` replaces a whole identifier. A name that contains a word from `-known` without a translation keeps its name rather than ending up half translated. `-scope` sets the folder whose packages may change when a module uses another module next to it through a `replace`. `limator-rename` is the only program besides the updater that starts another program (`go list`); the scanner itself never does.

A field or method is kept for a text mention only when text can reach it: a template action (`{{.Name}}`, `{{$.X.Name}}`) or a literal handed to `FieldByName`/`MethodByName`; a label that happens to say "Name" no longer keeps a field. Types and functions named in a literal stay kept, and `-guard all` restores the old rule for everything. With `-wiretag yes` an exported field without a json name is renamed too: when its struct reaches `encoding/json` (passed to `Marshal`, `Unmarshal`, an `Encoder` or `Decoder`, directly, inside another struct, in a `map[string]any` or `[]any` literal, stored in a field of type `any` of a struct that is encoded, or through any chain of helpers and interface methods with a parameter of interface type, in any package of the module) or a sibling field has a json tag, it gets `json:"OldName"` (and `json:",omitempty"` becomes `json:"OldName,omitempty"`), so the encoded form stays the same; the plan marks it `renamed+tag`. A struct with a json key in any field tag counts as a payload with every struct it carries, anonymous ones included; an anonymous struct literal identical to such a field's type gets the same names and tags, and a line with several names (`A, B int`) is split into one tagged field per name when its type can be copied. `-wiretag anon` also tags every renamed exported field of an anonymous struct, with or without a path. A field renamed without a tag because no such path was found is counted on the console and listed in `plan.untagged.tsv` next to the plan, for review. A struct that reaches `encoding/gob`, `encoding/xml` or yaml keeps its exported field names.

**Values.** `limator-values` renames stored and exchanged values, such as severity levels, across Go, TypeScript, JavaScript, JSON and Python in one pass. A string literal that is exactly an old value changes, every segment of a dotted translation key after the first follows (`sev.old`, `sev.old.title`, `sev.old1`), and so do `'old'` inside SQL and `"old"` inside struct tags and embedded JSON. In TypeScript a property with the old name follows too, and so does a JSX attribute that passes it. In Python only string literals change, the text of f-strings included. Translation tables listed in `-text` and every `.json` file only get their keys renamed, so a translated word that equals a value stays.

```
go build -o limator-values ./cmd/limator-values
limator-values ./repo -map values.tsv -ambiguous "word" -context @context.txt -n yes -o plan.tsv
limator-values ./repo -map values.tsv -ambiguous "word" -context @context.txt -o plan.tsv
```

A word in `-ambiguous` also means something else, so it changes only where another value of the map (or a word from `-companions`, for values a previous run already renamed) stands within `-window` lines, or where `-context` matches the code before it on its line. The rest is held and listed in the plan. `-kinds value;key` leaves properties and struct tags alone when the word is also a field name. `-only` limits a run to some files and `-keep` leaves the texts it matches, for a word that is a value in one module and means something else in another. Afterwards repeated values in Go case lists, slice and map literals and `||`/`&&` chains are removed, because code that accepted both spellings now names the same value twice. In TypeScript, JavaScript and JSON a repeated object key, table row, `||` comparison or union member goes the same way; a key repeated with another value is listed as a conflict instead. `-dedupe yes -kinds none` removes such repeats that an earlier run left behind. `limator undo` takes the run back.

A declaration that a test names as code inside a string literal (`.name`, `name(`, `Name: func`, or a literal that is exactly the name) keeps its name, since tests that read source files look for such fragments. With `-testtext rewrite` such a declaration is renamed anyway when tests are the only text that names it, and those test literals are rewritten to the new name in the same run; the plan lists each rewrite with the state `test-literal`. It is kept instead when another declaration with the same name does not get the same new name, or when a mention reads as prose (`"Probeer: opnieuw"`) or is written with escapes. Literals outside test files, struct tags, imports and comments are never rewritten.

**Texts.** `limator text` lists every string literal written in the source language, once, with how often and where it occurs, and applies a translation table to every literal whose whole value is in it:

```
limator text ./module -words source-words.txt -o texts.json
limator text ./module -apply table.json -n yes
limator text ./module -apply table.json
```

`table.json` is an object from source text to translation. A literal that is compared with something (`==`, a `case`, a map key, `strings.HasPrefix`, a regular expression and the like) may have to match input from outside, such as a message from a Windows in another language, so it keeps its text unless you add `-all yes`. With `-all produced` such a literal follows the translation only when the code itself makes that text elsewhere, so a comparison with your own message moves along while a comparison with outside input stays. Struct tags and import paths are never touched, a file that would not parse afterwards stops the whole run, and both programs keep copies so `limator undo` restores the change.

**Database names.** `limator sql` renames tables and columns inside the SQL of a Go program, from a map of old and new names (`old<TAB>new` per line):

```
limator sql ./module -map names.tsv -tables tables.txt -schema columns.tsv -review review.tsv -n yes
limator sql ./module -map names.tsv -tables tables.txt -schema columns.tsv -review review.tsv
```

It reads a literal as SQL when it has a clause with its object (`UPDATE t SET`, `FROM t`, `JOIN t ON`), a placeholder, or an expression such as `COALESCE(`, `OLD.x` or `x LIKE '...'`, and not when it reads as a sentence, looks like a script or a template, or is a pipeline stage of a query language (`| stats ...`). A placeholder counts in its narrow forms too: `x = ?`, `t.x = $%d` and a literal that ends on `= $` before a number is appended. Pieces glued together with `+` are read as one query, so a piece that starts inside a quoted value stays a value. Quoted values stay as they are, except where they name a column or table (`column_name = 'x'`, `to_regclass('x')`). A name followed directly by `(` is a function, unless it is a table. A literal that is only a name list or a qualified name is changed; a single word may as well be a JSON key or a stored value, so it is listed in `-review`, unless it is a table from `-tables`, or it stands in a call or a struct literal (only in fields named like `Table`, `Column` or `Col`) that also names a table and `-schema` (`table<TAB>column` per line) lists it as a column of that table. A qualified name `t.x` is only changed when `t` is itself a table, so file names (`licence.go`) and domains stay as they are. Run the program's own database tests afterwards: a pattern finds most places, the database finds the rest.

## Translating TypeScript names

`ts/ts-rename.mjs` does for TypeScript and TSX what `limator-rename` does for Go, with the same `words.tsv`, `-known` and `-skip` files and the same word rules, so a name gets the same translation in both. It is a small Node program that uses the `typescript` package of the project itself (`<dir>/node_modules/typescript`, or the folder in `TS_RENAME_TYPESCRIPT`), so Limator adds no dependency and needs no network. It loads `tsconfig.json` (or `-p file`) into the language service and renames each declaration with `findRenameLocations`, so every use in every file follows.

```
node ts/ts-rename.mjs ./web -words words.tsv -known source-words.txt -n yes -o plan.tsv
node ts/ts-rename.mjs ./web -words words.tsv -known source-words.txt -o plan.tsv
```

Locals, parameters, functions, classes, components, type aliases, interface and enum names and exported constants are renamed. Property names (interface and type members, object literal keys, class and enum members) are kept unless you add `-props yes`, and even then a property stays when it is part of a data contract: a member of a type that reaches `JSON.stringify`, `JSON.parse`, `fetch`, `Response.json()`, a `body:` value or a function with a name like fetch, api, request, post, put, get, load or save in a folder called `lib` or `api`, or a key of an object literal that does. String and template literals, JSX text, `t("...")` keys and class names are never changed, and a property or top-level name that also occurs as a string literal (or as part of a dotted key such as `"card.title"`) keeps its name. The default export of a Next.js route file (`page`, `layout`, `route`, `loading`, `error`, `not-found`, `middleware` and the like) and the names Next.js reads by convention (`metadata`, `generateMetadata`, `generateStaticParams`, `GET`, `POST`, `dynamic`, `revalidate`, `runtime`, `config`, ...) stay. Nothing declared in `node_modules` or a declaration file changes, a name that would collide with or shadow a project name visible at any use, or hide a library global (such as `name` or `status` from the DOM) that its scope uses, keeps its name, and a component keeps PascalCase. The plan has the same columns as the Go plan (`position old new state reason`). After writing, the project is type checked through the API (as `tsc --noEmit -p`); when that reports more problems than before, every file is restored and the program exits with 1. Copies are kept in the same place as Limator's own, so `limator undo <dir>` takes a rename back. Reserved words differ per language, so a name that only one language reserves can be kept by one tool and renamed by the other.

Tests and scripts often reach code in ways the language service cannot see. `-include scripts/**/*.mjs;lint-rules/**/*.mjs` adds files outside the tsconfig to the program (JavaScript with `allowJs`, without adding its problems to the type check), so their imports move along. Files matching `-tests` (by default the `-include` globs and `**/*.test.*`; a glob may start with `../` for tools next to the folder, whose files are read but never changed) are read for names written as code: in a string, template or regular expression literal that is searched for in source text (an argument of `includes`, `match`, `test`, `indexOf`, `assert.match` or a helper of the test, where the searched text comes from a file that was read), every name of a code fragment (`/const \[bestand, zetBestand\] = useState\(false\)/`, `"zetMelding("`, `"<KaartKop"`, `"export function msspDoel"`, or a literal that is exactly a name with a capital), and in a property read or a destructuring on a value of type `any` (`mod.alleWoorden()`). Test titles, assertion messages, expected values, addresses and dotted keys are data, and so is a sentence, a single lower-case word and a string of the source inside the fragment (`t("vloot.kol.titel")`). A fragment `.name` can only mean a member or an export, so a local of the same name is not held back by it. Without `-testtext rewrite` a declaration that such a file names keeps its name; with it, the declaration is renamed and the mentions are rewritten (plan state `test-literal`) when every declaration of that name that the mention can mean gets the same new name, and none is a stylesheet class or a name in a script outside the program. A declaration destructured from `any`, or named by a file outside the folder, keeps its name, and so does a rename to a name that a test already searches for while the project does not declare it, or that a test searches for as a call (`fetch(`). Tests: `TS_RENAME_TYPESCRIPT=<folder of a typescript package> node --test ts/`; without that variable the tests that need TypeScript are skipped.

## Updates

`limator-update` is a separate program and the only part that uses the network. The scanner never calls it; you run it yourself or from your own scheduler.

```
go build -o limator-update ./cmd/limator-update
limator-update vulndb -dir ./vulndb
limator-update check -dir ./vulndb
limator-update pack -url https://example.org/pack.json -sha256 <hash> -o packs/pack.json
```

`vulndb` downloads the Go vulnerability database, unpacks it next to the old copy, and only then swaps them; the previous copy is kept as `<folder>.old`. An archive with unsafe paths or no files is refused and the existing copy stays in place. `pack` only writes a pack when its SHA-256 matches the one you give. `check` only compares the date of your copy with the published one and tells you whether an update is available. To update on a schedule, call `limator-update` from Task Scheduler or cron; Limator never does this by itself. On a machine without internet, copy the folder or the pack by hand.

## Origin

`origin` records who wrote a function: `ai`, `human` or `mixed`. Limator does not guess this; you declare it, per function, per file, or for everything at once with `-all yes`. Together with the read marks this answers one question for an audit: how much of the AI-written code has a person read? `coverage` and the audit document report that number.

## Capabilities and laws

`caps` lists per folder what its Go code can reach, judged from its imports: network, exec, sql, crypto, unsafe, cgo, reflect, syscall, plugin. Save that list and name it as `caps_baseline` in the config; from then on a folder that gains a capability is reported as CAP001. Only direct imports are looked at, not what dependencies do.

Laws are project rules about structure, written as data:

```json
{"laws": [{
  "id": "LAW001", "name": "tenant-check", "files": "*.go",
  "handlers_must_call": ["tenantScope"],
  "forbid_imports": ["net/http/pprof"],
  "msg": "every HTTP handler checks the tenant"
}]}
```

`handlers_must_call` reports every function with an `*http.Request` parameter that calls none of the named functions. `forbid_imports` reports the import.

## TypeScript and JavaScript

For `.ts`, `.tsx`, `.js` and `.jsx` files Limator separates code, comments and strings and reports: TS001 checks switched off in a comment (`@ts-ignore`, `eslint-disable`), TS002 the `any` type, TS003 `console.log` left in code, and L001 comments that match `comment_patterns`. This is a text-level split, not a full parser, so it can misjudge unusual syntax. For that reason `fix` does not change these files.

## Limits

Rules L002 to L004 work on syntax, not on types, so they can miss or over-report. A clean scan is not proof of correct or secure code.

## License

Apache-2.0.

See [docs/RULES.md](docs/RULES.md) for every rule, [CONTRIBUTING.md](CONTRIBUTING.md) to take part, and [SECURITY.md](SECURITY.md) to report a problem.
