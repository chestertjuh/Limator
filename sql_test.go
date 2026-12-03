package main

import (
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestRenameSQL(t *testing.T) {
	names := map[string]string{"naam": "name", "app_regels": "app_rules", "bron": "source", "open": "opened"}
	cases := []struct{ in, want string }{
		{"SELECT naam, bron FROM app_regels WHERE id = $1", "SELECT name, source FROM app_rules WHERE id = $1"},
		{"SELECT r.naam FROM app_regels r", "SELECT r.name FROM app_rules r"},
		{"SELECT json_build_object('naam', naam) FROM app_regels WHERE status = 'open'", "SELECT json_build_object('naam', name) FROM app_rules WHERE status = 'open'"},
		{`SELECT "naam" FROM app_regels`, `SELECT "name" FROM app_rules`},
		{"SELECT bron(naam) -- naam blijft\nFROM app_regels", "SELECT bron(name) -- naam blijft\nFROM app_rules"},
		{"SELECT 'it''s naam' , naam", "SELECT 'it''s naam' , name"},
		{"SELECT naam_extra, xnaam FROM app_regels_oud", "SELECT naam_extra, xnaam FROM app_regels_oud"},
		{"CREATE TABLE IF NOT EXISTS app_regels (naam TEXT)", "CREATE TABLE IF NOT EXISTS app_rules (name TEXT)"},
		{"INSERT INTO app_regels(naam) VALUES ($1)", "INSERT INTO app_rules(name) VALUES ($1)"},
		{"CREATE INDEX i ON app_regels (naam)", "CREATE INDEX i ON app_rules (name)"},
		{"SELECT %s FROM app_regels WHERE naam = $1", "SELECT %s FROM app_rules WHERE name = $1"},
		{"SELECT data->>'bron' FROM app_regels", "SELECT data->>'bron' FROM app_rules"},
	}
	for _, c := range cases {
		got, _ := renameSQL(c.in, names, map[string]bool{"app_regels": true})
		if got != c.want {
			t.Errorf("renameSQL(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestSQLLikeAndNameLike(t *testing.T) {
	for _, s := range []string{"SELECT 1", " AND naam = $2", "ALTER TABLE x ADD COLUMN y TEXT", "DELETE FROM t"} {
		if !sqlLikeText(s) {
			t.Errorf("sqlLike missed %q", s)
		}
	}
	for _, s := range []string{"Select a file", "the rules are open", "naam", "verwacht een UPDATE die de rij zet", "filter een JOIN met de hand op tenant_id"} {
		if sqlLikeText(s) {
			t.Errorf("sqlLike took %q", s)
		}
	}
	for _, s := range []string{"naam", "id, naam", "aangemaakt_op"} {
		if !nameLike.MatchString(s) {
			t.Errorf("nameLike missed %q", s)
		}
	}
	if nameLike.MatchString("Naam van de regel") {
		t.Error("nameLike took prose")
	}
}

func TestRenameSQLAcrossGluedPieces(t *testing.T) {
	names := map[string]string{"app_regels": "app_rules", "ernst": "severity", "vervallen": "expired"}
	tables := map[string]bool{"app_regels": true}
	first, _, open := renameSQLFrom("SELECT 1 FROM app_regels WHERE at < now() - interval '", names, tables, false)
	if !open || first != "SELECT 1 FROM app_rules WHERE at < now() - interval '" {
		t.Fatalf("first piece: %q open=%v", first, open)
	}
	second, _, open := renameSQLFrom(" hours' OR (app_regels.ernst = 'vervallen')", names, tables, true)
	if open || second != " hours' OR (app_rules.severity = 'vervallen')" {
		t.Errorf("second piece: %q open=%v", second, open)
	}
	// Counter-check: without the carried state the quoted value and the names swap places.
	wrong, _, _ := renameSQLFrom(" hours' OR (app_regels.ernst = 'vervallen')", names, tables, false)
	if wrong == second {
		t.Error("the carried state makes no difference, so this test proves nothing")
	}
}

func TestRenameNameValues(t *testing.T) {
	names := map[string]string{"naam": "name", "app_regels": "app_rules"}
	cases := map[string]string{
		"SELECT 1 FROM information_schema.columns WHERE table_name = 'app_regels' AND column_name = 'naam'": "SELECT 1 FROM information_schema.columns WHERE table_name = 'app_rules' AND column_name = 'name'",
		"SELECT to_regclass('public.app_regels')":                                                           "SELECT to_regclass('public.app_rules')",
		"SELECT 'app_regels'::regclass":                                                                     "SELECT 'app_rules'::regclass",
		"SELECT * FROM t WHERE status = 'naam'":                                                             "SELECT * FROM t WHERE status = 'naam'",
	}
	for in, want := range cases {
		if got, _ := renameNameValues(in, names); got != want {
			t.Errorf("renameNameValues(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestSQLLikeSeesExpressions(t *testing.T) {
	for _, s := range []string{"COALESCE(bewijs,'')", "OLD.stand <> 'concept'", "'::regconfig, soort || ' ' || beschrijving", "LOCK TABLE app_x IN EXCLUSIVE MODE", "laatste_ontvangst > now() - interval '1 hour'", "GREATEST(minuten, 10) * interval '1 minute'"} {
		if !sqlLikeText(s) {
			t.Errorf("sqlLike missed %q", s)
		}
	}
}

func TestSQLLikeLeavesScriptsAndHashesAlone(t *testing.T) {
	for _, s := range []string{
		"$ErrorActionPreference = 'Stop'; if ($a -or $b) { $lijst || $x }",
		`<div class="header">{{if .Icoon}}x{{end}}</div><script>if (a || b) {}</script>`,
		"$2a$10$nieuw",
		"function f(a) { return a || b }",
		`pg -c "$q" || stop "terugdraaien mislukt"`,
	} {
		if sqlLikeText(s) {
			t.Errorf("sqlLikeText took %q", s)
		}
	}
}

func TestProseIsNotSQL(t *testing.T) {
	if sqlLikeText("deze ratel telt query's die FROM app_users lezen maar het filter niet noemen") {
		t.Error("a Dutch sentence that mentions FROM was taken for SQL")
	}
	if !sqlLikeText("CREATE TABLE IF NOT EXISTS app_regels (\n id BIGINT -- dit is niet de sleutel, maar een teller\n)") {
		t.Error("a Dutch SQL comment made a query prose")
	}
	if !sqlLikeText("SELECT naam FROM app_regels WHERE notitie = 'dit is niet de bedoeling'") {
		t.Error("Dutch words inside a quoted value made a query prose")
	}
}

func TestColumnListLeavesFileAndDomainNamesAlone(t *testing.T) {
	names := map[string]string{"naam": "name", "bedrijf": "company", "licentie": "license"}
	tables := map[string]bool{"app_regels": true}
	for s, want := range map[string]bool{"s.naam": false, "app_regels.naam": true, "id, naam": true,
		"bedrijf.nl": false, "licentie.go": false, "naam": false} {
		if got := isColumnList(s, names, tables); got != want {
			t.Errorf("isColumnList(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestTableCallArgsReadsRegistryRows(t *testing.T) {
	src := "package x\n\ntype col struct{ Table, Column string }\n\nvar reg = []col{{Table: \"app_kluis\", Column: \"sleutel_enc\"}, {\"app_kluis\", \"goedgekeurd\"}}\n"
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"app_kluis": "app_vault", "sleutel_enc": "key_enc", "goedgekeurd": "approved"}
	tables := map[string]bool{"app_kluis": true}
	columns := map[string]map[string]bool{"app_kluis": {"sleutel_enc": true}}
	got := tableCallArgs(f, tables, names, columns)
	var vals []string
	for b := range got {
		v, _ := strconv.Unquote(b.Value)
		vals = append(vals, v)
	}
	if len(vals) != 1 || vals[0] != "sleutel_enc" {
		t.Errorf("registry row: got %v, want only the column sleutel_enc (goedgekeurd is no column of app_kluis)", vals)
	}
}

func TestSQLLikeSeesLike(t *testing.T) {
	if !sqlLikeText("bind_wachtwoord LIKE 'enc:v1:%'") {
		t.Error("a LIKE filter is SQL")
	}
	if sqlLikeText("I like it") {
		t.Error("the English verb is not SQL")
	}
}

func TestTableCallArgsSkipsKeyFields(t *testing.T) {
	src := "package x\n\ntype f struct{ Key, Table string }\n\nvar reg = []f{{Key: \"ingeschakeld\", Table: \"app_miniatuur\"}}\n"
	file, err := parser.ParseFile(token.NewFileSet(), "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"app_miniatuur": "app_thumbnail", "ingeschakeld": "enabled"}
	tables := map[string]bool{"app_miniatuur": true}
	columns := map[string]map[string]bool{"app_miniatuur": {"ingeschakeld": true}}
	if got := tableCallArgs(file, tables, names, columns); len(got) != 0 {
		t.Errorf("a Key field is a dictionary key, not a column: got %d literals", len(got))
	}
}

func TestSQLLikeSeesLaterPlaceholders(t *testing.T) {
	for _, s := range []string{"lower(o.doel) LIKE ?", "t.toegewezen_aan = ?", "lower(proces)=$%d", " AND bron = $"} {
		if !sqlLikeText(s) {
			t.Errorf("%q compares with a placeholder: SQL", s)
		}
	}
	for _, s := range []string{"is it done?", "rol=?", "/dashboard?tab=x&f.risico=crit"} {
		if sqlLikeText(s) {
			t.Errorf("%q is no SQL", s)
		}
	}
}

func TestPipeStageIsNoSQL(t *testing.T) {
	if sqlLikeText(" | ernst >= ?") {
		t.Error("a pipe stage of the SIEM rule language is no SQL")
	}
	if !sqlLikeText("ernst >= ?") {
		t.Error("without the pipe it compares a column with a placeholder")
	}
}
