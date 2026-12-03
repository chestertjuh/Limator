package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// sqlClause is a clause with its object (UPDATE t SET, FROM t, JOIN t ON), not a keyword alone, so
// a message that mentions "an UPDATE" is not SQL.
var sqlClause = regexp.MustCompile(`\b(SELECT\s+(DISTINCT\s+)?[\w*("\x27]|INSERT INTO\s+\w|UPDATE\s+\w+(\s+\w+)?\s+SET\b|DELETE FROM\s+\w|CREATE (TABLE|INDEX|UNIQUE INDEX|OR REPLACE|VIEW|TRIGGER)\b|ALTER TABLE\s+\w|DROP (TABLE|INDEX|VIEW|TRIGGER|COLUMN)\b|FROM\s+[a-z_][\w.]*(\s|$|,|\))|WHERE\s+[\w.]+\s*(=|<|>|!|IN\b|IS\b|LIKE|ILIKE|NOT\b|@>)|JOIN\s+[a-z_][\w.]*(\s+(AS\s+)?\w+)?\s+(ON|USING)\b|ON CONFLICT\b|RETURNING\s+\w|ORDER BY\s+\w|GROUP BY\s+\w|VALUES\s*\(|ADD COLUMN\b|RENAME (TO|COLUMN)\b|SET\s+[a-z_]\w*\s*=|LOCK TABLE\s+\w|TRUNCATE\s+\w)`)

// sqlPlaceholder is $1, $2 ... on its own; a bcrypt hash ($2a$10$...) is not one.
// A comparison with a placeholder that is filled in later ("x = ?", "x = $%d", "x = $" + n) counts too.
var sqlPlaceholder = regexp.MustCompile(`(^|[^\w$])\$[0-9]+([^\w$]|$)|(\b[a-z]\w*\.[a-z_]\w*|\))\s*(=|<>|>=|<=|<|>|\bI?LIKE\b)\s*(\?|\$%d|\$$)|\b[a-z_]\w*\s+(=|<>|>=|<=|<|>|I?LIKE)\s+(\?|\$%d|\$$)|\b[a-z_]\w*\s*=\s*\$$`)

// sqlExpression marks SQL without a clause, such as COALESCE(evidence,”) or OLD.state <> 'draft'.
// The same operators appear in scripts and templates, so it only counts without their marks.
var sqlExpression = regexp.MustCompile(`COALESCE\(|\bIS (NOT )?NULL\b|\b(NOT )?IN \(|\b(OLD|NEW)\.[a-z_]|to_tsvector\(|::[a-z]+\b|\|\||\bnow\(\)|\binterval \x27|\b(GREATEST|LEAST|SUM|COUNT|MAX|MIN|AVG)\(|\bEXCLUDED\.|\bjsonb?_[a-z]+\(|\b(NOT )?I?LIKE \x27`)

var notSQL = regexp.MustCompile(`<[a-zA-Z/!]|\{\{|\$[A-Za-z_]|\bfunction\b|=>|\bparam\s*\(|\|\|\s*(stop|exit|echo|return|true|false)\b|\bfi\b|\bthen\s*$`)

// proseWords are words that sentences have and SQL does not. A text with two of them is a message
// that happens to mention a query ("a query that FROM app_users ..."), not a query.
var proseWords = map[string]bool{"de": true, "het": true, "een": true, "wordt": true, "worden": true, "zijn": true,
	"niet": true, "zo'n": true, "dus": true, "maar": true, "omdat": true, "deze": true, "dit": true, "ook": true,
	"the": true, "that": true, "which": true, "this": true, "must": true, "should": true, "does": true, "would": true}

var proseWord = regexp.MustCompile(`[a-z]+(?:'n)?`)

var sqlComment = regexp.MustCompile(`--[^\n]*`)

func isProse(s string) bool {
	seen := map[string]bool{}
	// SQL comments are prose by nature; a query with a Dutch comment is still a query.
	s = sqlComment.ReplaceAllString(s, "")
	for _, w := range proseWord.FindAllString(stripQuoted(s), -1) {
		if proseWords[w] {
			seen[w] = true
			if len(seen) >= 2 {
				return true
			}
		}
	}
	return false
}

// stripQuoted drops '...' values, so Dutch words inside a stored text do not make a query prose.
func stripQuoted(s string) string {
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		// An apostrophe between letters (query's, zo'n) is part of a word, not a quote.
		if s[i] == '\'' && !(i > 0 && i+1 < len(s) && isIdentStart(s[i-1]) && isIdentStart(s[i+1])) {
			in = !in
			continue
		}
		if !in {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// sqlLikeText decides whether a literal holds SQL. A fragment glued to a query later
// ("AND name = $2") counts through its placeholder.
func sqlLikeText(s string) bool {
	// A pipe stage (" | ernst >= 3") is the rule language of the SIEM, not SQL.
	if strings.HasPrefix(strings.TrimSpace(s), "|") {
		return false
	}
	if isProse(s) {
		return false
	}
	return sqlClause.MatchString(s) || sqlPlaceholder.MatchString(s) || sqlExpression.MatchString(s) && !notSQL.MatchString(s)
}

// nameLike is a literal that is only names, such as "name", "s.name" or "id, name".
// A list or a qualified name is a column list for a query and is changed. A single word may as
// well be a JSON key or a stored value, so it is reported, unless -names yes or it is a table
// prefixed with -prefix.
var nameLike = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?(\s*,\s*[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?)*\s*,?$`)

// isColumnList says whether a name-only literal is a column list for a query: a list with commas,
// or table.column where column is a known column. "f.risk" may be a GUI key, and "company.nl" and
// "license.go" have a dot too, but nl and go are no columns.
func isColumnList(s string, names map[string]string, tables map[string]bool) bool {
	if strings.Contains(s, ",") {
		return true
	}
	if !strings.Contains(s, ".") {
		return false
	}
	for _, part := range strings.Fields(s) {
		i := strings.LastIndexByte(part, '.')
		if i < 0 {
			continue
		}
		alias, col := part[:i], part[i+1:]
		if _, ok := names[col]; !ok {
			return false
		}
		if !tables[alias] {
			return false
		}
	}
	return true
}

func isIdentStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isIdentPart(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' }

// quoteEnd returns the index just after the quote that closes a SQL value starting at from,
// and whether the value closes inside s at all.
func quoteEnd(s string, from int) (int, bool) {
	for j := from; j < len(s); j++ {
		if s[j] != '\'' {
			continue
		}
		if j+1 < len(s) && s[j+1] == '\'' {
			j++
			continue
		}
		return j + 1, true
	}
	return len(s), false
}

// renameSQL renames identifiers in SQL text. Text in single quotes is a value and stays as it is,
// so a JSON key in json_build_object('name', ...) and a status such as 'open' are not touched.
// A name directly followed by "(" is a function and stays, unless it is a table. Comments stay.
func renameSQL(s string, names map[string]string, tables map[string]bool) (string, int) {
	out, n, _ := renameSQLFrom(s, names, tables, false)
	return out, n
}

// renameSQLFrom is renameSQL for one piece of a query glued together with +: inQuote says the
// piece starts inside a quoted value left open by the piece before, and the result says whether
// this piece leaves one open for the next.
func renameSQLFrom(s string, names map[string]string, tables map[string]bool, inQuote bool) (string, int, bool) {
	var b strings.Builder
	n, i := 0, 0
	if inQuote {
		j, closed := quoteEnd(s, 0)
		b.WriteString(s[:j])
		if !closed {
			return b.String(), 0, true
		}
		i = j
	}
	for i < len(s) {
		c := s[i]
		switch {
		case c == '\'':
			j, closed := quoteEnd(s, i+1)
			b.WriteString(s[i:j])
			if !closed {
				return b.String(), n, true
			}
			i = j
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				j = len(s) - i
			}
			b.WriteString(s[i : i+j])
			i += j
		case c == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				b.WriteString(s[i:])
				i = len(s)
				continue
			}
			id := s[i+1 : i+1+j]
			if to, ok := names[id]; ok {
				b.WriteString(`"` + to + `"`)
				n++
			} else {
				b.WriteString(s[i : i+2+j])
			}
			i += j + 2
		case isIdentStart(c) && (i == 0 || !isIdentPart(s[i-1]) && s[i-1] != '%' && s[i-1] != '$'):
			j := i
			for j < len(s) && isIdentPart(s[j]) {
				j++
			}
			id := s[i:j]
			to, ok := names[id]
			// "name(" is a function call; "CREATE TABLE name (" and "INSERT INTO name (" are not,
			// and a known table is never a function.
			if ok && (tables[id] || !(j < len(s) && s[j] == '(')) {
				b.WriteString(to)
				n++
			} else {
				b.WriteString(id)
			}
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), n, false
}

// nameValue matches quoted values that are names, not data: the right side of column_name = '...'
// (also table_name, attname, relname, tablename, with IN lists), the argument of to_regclass(...)
// and a value cast to ::regclass.
var nameValue = regexp.MustCompile(`(?i)\b(column_name|table_name|attname|relname|tablename)\s*(=|IN)\s*\(?\s*'[^']*'(\s*,\s*'[^']*')*|to_regclass\(\s*'[^']*'|'[^']*'::regclass`)

var quotedName = regexp.MustCompile(`'([A-Za-z_][A-Za-z0-9_.]*)'`)

func renameNameValues(s string, names map[string]string) (string, int) {
	n := 0
	out := nameValue.ReplaceAllStringFunc(s, func(m string) string {
		return quotedName.ReplaceAllStringFunc(m, func(q string) string {
			v := q[1 : len(q)-1]
			prefix := ""
			if i := strings.LastIndexByte(v, '.'); i >= 0 {
				prefix, v = v[:i+1], v[i+1:]
			}
			if to, ok := names[v]; ok {
				n++
				return "'" + prefix + to + "'"
			}
			return q
		})
	})
	return out, n
}

// tableCallArgs finds calls such as columnExists(db, "app_x", "name"), and composite literals that
// name a table: a single-name argument next
// to a known table is renamed only when that table has a column of that name (-schema), so a status
// value passed next to the table ("approved") stays.
var schemaField = regexp.MustCompile(`(?i)(table|column|col|kolom|tabel)`)

func tableCallArgs(f *ast.File, tables map[string]bool, names map[string]string, columns map[string]map[string]bool) map[*ast.BasicLit]bool {
	out := map[*ast.BasicLit]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		var args []ast.Expr
		switch x := n.(type) {
		case *ast.CallExpr:
			args = x.Args
		case *ast.CompositeLit:
			// A registry row such as {Table: "app_x", Column: "key_enc"} names a table and its column.
			for _, el := range x.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					// Only a field named for a table or a column; a field such as Key or Path holds a
					// word that is no schema name, even when a column happens to be spelled the same.
					if id, ok := kv.Key.(*ast.Ident); ok && schemaField.MatchString(id.Name) {
						args = append(args, kv.Value)
					}
				} else {
					args = append(args, el)
				}
			}
		default:
			return true
		}
		var lits []*ast.BasicLit
		var vals []string
		var named []string
		for _, a := range args {
			b, ok := ast.Unparen(a).(*ast.BasicLit)
			if !ok || b.Kind != token.STRING {
				continue
			}
			v, err := strconv.Unquote(b.Value)
			if err != nil {
				continue
			}
			if tables[v] || isNewTable(v, names, tables) {
				named = append(named, v)
			}
			lits = append(lits, b)
			vals = append(vals, v)
		}
		for i, b := range lits {
			for _, t := range named {
				if columns[t][vals[i]] {
					out[b] = true
				}
			}
		}
		return true
	})
	return out
}

func isNewTable(v string, names map[string]string, tables map[string]bool) bool {
	for old := range tables {
		if names[old] == v {
			return true
		}
	}
	return false
}

// gluedPieces finds the string literals that are pieces of one query glued with +, in order,
// and returns for each whether it starts inside a quoted value, and whether its query is SQL.
func gluedPieces(f *ast.File, names map[string]string, tables map[string]bool) (map[*ast.BasicLit]bool, map[*ast.BasicLit]bool) {
	inner := map[*ast.BinaryExpr]bool{}
	var tops []*ast.BinaryExpr
	ast.Inspect(f, func(n ast.Node) bool {
		if be, ok := n.(*ast.BinaryExpr); ok && be.Op == token.ADD {
			for _, side := range []ast.Expr{be.X, be.Y} {
				if c, ok := ast.Unparen(side).(*ast.BinaryExpr); ok && c.Op == token.ADD {
					inner[c] = true
				}
			}
			tops = append(tops, be)
		}
		return true
	})
	start, sqlChain := map[*ast.BasicLit]bool{}, map[*ast.BasicLit]bool{}
	var flatten func(e ast.Expr, out *[]ast.Expr)
	flatten = func(e ast.Expr, out *[]ast.Expr) {
		if be, ok := ast.Unparen(e).(*ast.BinaryExpr); ok && be.Op == token.ADD {
			flatten(be.X, out)
			flatten(be.Y, out)
			return
		}
		*out = append(*out, ast.Unparen(e))
	}
	for _, top := range tops {
		if inner[top] {
			continue
		}
		var parts []ast.Expr
		flatten(top, &parts)
		var lits []*ast.BasicLit
		isSQL, state := false, false
		for _, p := range parts {
			lit, ok := p.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			v, err := strconv.Unquote(lit.Value)
			if err != nil {
				continue
			}
			lits = append(lits, lit)
			start[lit] = state
			_, _, state = renameSQLFrom(v, names, tables, state)
			if sqlLikeText(v) {
				isSQL = true
			}
		}
		if isSQL {
			for _, l := range lits {
				sqlChain[l] = true
			}
		}
	}
	return start, sqlChain
}

func readNameMap(path string) (map[string]string, error) {
	if path == "" {
		return nil, errors.New("sql needs -map names.tsv (old<TAB>new per line)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for i, line := range strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p := strings.Split(line, "\t")
		if len(p) != 2 || p[0] == "" || p[1] == "" {
			return nil, fmt.Errorf("%s:%d: want old<TAB>new", path, i+1)
		}
		if prev, ok := m[p[0]]; ok && prev != p[1] {
			return nil, fmt.Errorf("%s:%d: %s maps to both %s and %s", path, i+1, p[0], prev, p[1])
		}
		m[p[0]] = p[1]
	}
	return m, nil
}

// sqlCommand renames tables and columns inside the SQL of every Go file under root.
// Literals that only hold names are listed in -review, because whether they reach SQL
// is something the code shows and a pattern does not.
func sqlCommand(root string, cfg Config, opt map[string]string) error {
	names, err := readNameMap(opt["-map"])
	if err != nil {
		return err
	}
	dry, loose, prefix := opt["-n"] != "", opt["-names"] != "", opt["-prefix"]
	tables := map[string]bool{}
	if p := opt["-tables"]; p != "" {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, t := range strings.Fields(string(data)) {
			tables[t] = true
		}
	}
	columns := map[string]map[string]bool{}
	if p := opt["-schema"]; p != "" {
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(data), "\n") {
			parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
			if len(parts) != 2 {
				continue
			}
			for _, t := range []string{parts[0], names[parts[0]]} {
				if t == "" {
					continue
				}
				if columns[t] == nil {
					columns[t] = map[string]bool{}
				}
				columns[t][parts[1]] = true
			}
		}
	}
	entries, err := goEntries(root, cfg)
	if err != nil {
		return err
	}
	type change struct {
		rel, abs  string
		old, next []byte
		n         int
		review    []string
		err       error
	}
	results, err := mapFiles(entries, func(_ int, e entry, src []byte) change {
		c := change{rel: e.rel, abs: e.abs, old: src}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, e.abs, src, parser.SkipObjectResolution)
		if err != nil {
			return c
		}
		type edit struct {
			from, to int
			text     string
		}
		var edits []edit
		startQuote, inSQL := gluedPieces(f, names, tables)
		withTable := tableCallArgs(f, tables, names, columns)
		for _, s := range stringLiterals(f) {
			sqlText := sqlLikeText(s.value) || inSQL[s.lit]
			names1 := !sqlText && nameLike.MatchString(strings.TrimSpace(s.value))
			if !sqlText && !names1 {
				continue
			}
			next, k, _ := renameSQLFrom(s.value, names, tables, startQuote[s.lit])
			if sqlText {
				var k2 int
				next, k2 = renameNameValues(next, names)
				k += k2
			}
			if k == 0 {
				continue
			}
			v := strings.TrimSpace(s.value)
			sure := isColumnList(v, names, tables) || tables[v] || withTable[s.lit] || prefix != "" && strings.HasPrefix(v, prefix)
			// A table name is never input from outside, so it follows the rename even as a map key or a case.
			compared := s.match && !tables[v]
			if names1 && (compared || !loose && !sure) {
				c.review = append(c.review, fmt.Sprintf("%s:%d\t%s\t%s", e.rel, fset.Position(s.lit.Pos()).Line, s.value, next))
				continue
			}
			a, b := fset.Position(s.lit.Pos()).Offset, fset.Position(s.lit.End()).Offset
			edits = append(edits, edit{a, b, quoteLike(s.lit.Value, next)})
			c.n += k
		}
		if len(edits) == 0 {
			return c
		}
		sort.Slice(edits, func(i, j int) bool { return edits[i].from > edits[j].from })
		next := append([]byte{}, src...)
		for _, ed := range edits {
			next = append(next[:ed.from], append([]byte(ed.text), next[ed.to:]...)...)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), e.abs, next, parser.SkipObjectResolution); err != nil {
			c.err = fmt.Errorf("%s would not parse after the change: %w", e.rel, err)
			return c
		}
		c.next = next
		return c
	})
	if err != nil {
		return err
	}
	var bad, review []string
	files, total := 0, 0
	for _, c := range results {
		if c.err != nil {
			bad = append(bad, c.err.Error())
		}
		review = append(review, c.review...)
		if c.next != nil {
			files++
			total += c.n
		}
	}
	fmt.Printf("sql: %d names in %d files, %d name-only literals to review\n", total, files, len(review))
	if out := opt["-review"]; out != "" {
		if err := os.WriteFile(out, []byte(strings.Join(review, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("nothing written:\n  %s", strings.Join(bad, "\n  "))
	}
	if dry {
		return nil
	}
	u, err := newUndo(root)
	if err != nil {
		return err
	}
	for _, c := range results {
		if c.next == nil {
			continue
		}
		if err := u.replace(c.rel, c.abs, c.old, c.next); err != nil {
			return err
		}
	}
	return u.save()
}
