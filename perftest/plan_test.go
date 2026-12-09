// SPDX-License-Identifier: AGPL-3.0-or-later

package perftest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// recorder is a testing.TB that records failures instead of failing.
type recorder struct {
	testing.TB
	mu       sync.Mutex
	failures []string
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}
func (r *recorder) failed() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.failures, "\n")
}

func record(t *testing.T) *recorder { return &recorder{TB: t} }

func TestFullScansReadsEverySQLitePlanForm(t *testing.T) {
	for _, tc := range []struct {
		plan []string
		want []string
	}{
		{[]string{"SCAN photos"}, []string{"photos"}},
		{[]string{"SCAN p"}, []string{"p"}},
		{[]string{"SCAN TABLE photos"}, []string{"photos"}},           // before SQLite 3.36
		{[]string{"SCAN TABLE photos AS p"}, []string{"photos", "p"}}, // before SQLite 3.36
		{[]string{"SCAN photos USING COVERING INDEX photos_owner"}, []string{"photos"}},
		{[]string{"SCAN TABLE photos USING INDEX photos_owner"}, []string{"photos"}},
		{[]string{"SEARCH photos USING INDEX photos_owner (owner=?)"}, nil},
		{[]string{"SEARCH TABLE photos USING INTEGER PRIMARY KEY (rowid=?)"}, nil},
		{[]string{"SCAN CONSTANT ROW"}, nil},
		{[]string{"SCAN (subquery-1)"}, nil},
		{[]string{"SCAN SUBQUERY 1"}, nil},
		{[]string{"SCAN notes VIRTUAL TABLE INDEX 0:M1"}, nil},
		{[]string{"SCAN TABLE notes VIRTUAL TABLE INDEX 0:"}, nil},
		{[]string{"USE TEMP B-TREE FOR ORDER BY", "LIST SUBQUERY 1", "CO-ROUTINE (subquery-1)", "MULTI-INDEX OR"}, nil},
		{[]string{"SEARCH photos USING INTEGER PRIMARY KEY (rowid=?)", "LIST SUBQUERY 1", "SCAN tags"}, []string{"tags"}},
		{[]string{"", "SCAN", "scan photos", " SCAN  photos "}, []string{"photos"}},
	} {
		if got := FullScans(tc.plan); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("FullScans(%q) = %q, want %q", tc.plan, got, tc.want)
		}
	}
}

// planDriver answers EXPLAIN QUERY PLAN with fixed rows per query.
type planDriver struct {
	plans   map[string][][]driver.Value
	columns []string
}

func (d *planDriver) Open(string) (driver.Conn, error)             { return nil, errors.New("use the connector") }
func (d *planDriver) Connect(context.Context) (driver.Conn, error) { return planConn{d}, nil }
func (d *planDriver) Driver() driver.Driver                        { return d }

type planConn struct{ d *planDriver }

func (planConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("no prepared statements")
}
func (planConn) Close() error              { return nil }
func (planConn) Begin() (driver.Tx, error) { return nil, errors.New("no transactions") }
func (c planConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	query, ok := strings.CutPrefix(query, "EXPLAIN QUERY PLAN ")
	if !ok {
		return nil, errors.New("only plans are supported")
	}
	rows, ok := c.d.plans[query]
	if !ok {
		return nil, errors.New("no such table: missing")
	}
	columns := c.d.columns
	if columns == nil {
		columns = []string{"id", "parent", "notused", "detail"}
	}
	return &planRows{columns: columns, rows: rows}, nil
}

type planRows struct {
	columns []string
	rows    [][]driver.Value
}

func (r *planRows) Columns() []string { return r.columns }
func (r *planRows) Close() error      { return nil }
func (r *planRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

func planDB(t *testing.T, d *planDriver) *sql.DB {
	t.Helper()
	db := sql.OpenDB(d)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func row(detail any) []driver.Value { return []driver.Value{int64(2), int64(0), int64(0), detail} }

func TestNoFullScanFailsOnlyForTheNamedTable(t *testing.T) {
	db := planDB(t, &planDriver{plans: map[string][][]driver.Value{
		"SELECT * FROM photos WHERE title=?":         {row("SCAN photos")},
		"SELECT * FROM photos WHERE owner=?":         {row("SEARCH photos USING INDEX photos_owner (owner=?)")},
		"SELECT * FROM photos p JOIN tags t ON 1":    {row("SEARCH p USING INDEX photos_owner (owner=?)"), row([]byte("SCAN t"))},
		"SELECT * FROM photos WHERE title LIKE ?":    {row("SCAN PHOTOS")},
		"SELECT * FROM notes WHERE notes MATCH ?":    {row("SCAN notes VIRTUAL TABLE INDEX 0:M1")},
		"SELECT * FROM photos ORDER BY title":        {row("SCAN photos USING COVERING INDEX photos_title")},
		"SELECT * FROM photos WHERE weird":           {{int64(1), int64(0), int64(0), int64(7)}},
		"SELECT * FROM photos WHERE owner=? OR id=?": {row("MULTI-INDEX OR"), row("INDEX 1"), row("SEARCH photos USING INDEX photos_owner (owner=?)")},
	}})
	for _, tc := range []struct {
		table, query string
		fails        string
	}{
		{"photos", "SELECT * FROM photos WHERE title=?", "reads every row of photos"},
		{"photos", "SELECT * FROM photos WHERE owner=?", ""},
		{"photos", "SELECT * FROM photos WHERE owner=? OR id=?", ""},
		{"p", "SELECT * FROM photos p JOIN tags t ON 1", ""},
		{"t", "SELECT * FROM photos p JOIN tags t ON 1", "SCAN t"},
		{"photos", "SELECT * FROM photos WHERE title LIKE ?", "reads every row of photos"},
		{"notes", "SELECT * FROM notes WHERE notes MATCH ?", ""},
		{"photos", "SELECT * FROM photos ORDER BY title", "USING COVERING INDEX"},
		{"photos", "SELECT * FROM missing", "EXPLAIN QUERY PLAN failed"},
		{"photos", "SELECT * FROM photos WHERE weird", "unexpected plan detail int64"},
	} {
		rec := record(t)
		NoFullScan(rec, db, tc.table, tc.query, 1)
		got := rec.failed()
		if tc.fails == "" && got != "" || tc.fails != "" && !strings.Contains(got, tc.fails) {
			t.Errorf("NoFullScan(%s, %q): failures %q, want %q", tc.table, tc.query, got, tc.fails)
		}
		if tc.fails != "" && !strings.Contains(got, tc.query) {
			t.Errorf("the failure must show the query: %q", got)
		}
	}
	empty := planDB(t, &planDriver{columns: []string{}, plans: map[string][][]driver.Value{"SELECT 1": nil}})
	if _, err := Plan(t.Context(), empty, "SELECT 1"); err == nil {
		t.Fatal("a plan with no columns must fail")
	}
	older := planDB(t, &planDriver{columns: []string{"selectid", "order", "from", "detail"},
		plans: map[string][][]driver.Value{"SELECT * FROM photos": {row("SCAN TABLE photos")}}})
	rec := record(t)
	NoFullScan(rec, older, "photos", "SELECT * FROM photos")
	if !strings.Contains(rec.failed(), "SCAN TABLE photos") {
		t.Fatal("pre-3.24 plan columns were not read", rec.failed())
	}
}

// Real plans from the SQLite library on this machine, through Python, so the
// parser is checked against what SQLite actually prints today.
func TestFullScansAgainstRealSQLitePlans(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	script := `
import json, sqlite3, sys
c = sqlite3.connect(":memory:")
c.executescript("""
create table photos(id integer primary key, owner int, taken int, title text);
create index photos_owner_taken on photos(owner, taken);
create table tags(photo int, tag text);
""")
out = {}
for q in json.load(sys.stdin):
    out[q] = [r[-1] for r in c.execute("explain query plan " + q, (1,) * q.count("?"))]
json.dump(out, sys.stdout)
`
	queries := map[string][]string{
		"select * from photos where title=?":                                    {"photos"},
		"select * from photos p where p.title=?":                                {"p"},
		"select * from photos where owner=? order by taken desc limit 20":       nil,
		"select * from photos where id=?":                                       nil,
		"select count(*) from photos":                                           {"photos"},
		"select 1":                                                              nil,
		"select * from photos where id in (select photo from tags where tag=?)": {"tags"},
		"select * from photos p join tags t on t.photo=p.id where p.owner=?":    {"t"},
	}
	var list []string
	for q := range queries {
		list = append(list, q)
	}
	input, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), python, "-I", "-c", script)
	cmd.Stdin = strings.NewReader(string(input))
	output, err := cmd.Output()
	if err != nil {
		t.Fatal("python sqlite3:", err)
	}
	var plans map[string][]string
	if err := json.Unmarshal(output, &plans); err != nil {
		t.Fatal(err)
	}
	for query, want := range queries {
		if got := FullScans(plans[query]); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: plan %q gives %q, want %q", query, plans[query], got, want)
		}
	}
}

func FuzzFullScans(f *testing.F) {
	for _, seed := range []string{"SCAN photos", "SCAN TABLE photos AS p", "SEARCH x USING INDEX y", "SCAN", "SCAN TABLE"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, detail string) {
		for _, name := range FullScans([]string{detail}) {
			if name == "" || strings.ContainsAny(name, " \t\n") || !strings.Contains(detail, name) {
				t.Fatalf("FullScans(%q) named %q", detail, name)
			}
		}
	})
}
