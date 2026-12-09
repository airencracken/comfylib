// SPDX-License-Identifier: AGPL-3.0-or-later

// Package perftest holds helpers for scale and performance tests: an
// assertion that a SQLite query uses an index instead of reading a whole
// table, and a latency budget for an HTTP handler. comfylib has no SQLite
// driver; pass the app's own *sql.DB.
package perftest

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
)

// Querier runs a query. *sql.DB, *sql.Conn and *sql.Tx satisfy it.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Plan runs EXPLAIN QUERY PLAN for query with args and returns the detail of
// each step, such as "SEARCH users USING INDEX users_name (name=?)".
func Plan(ctx context.Context, db Querier, query string, args ...any) ([]string, error) {
	rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("perftest: EXPLAIN QUERY PLAN returned no columns")
	}
	var details []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		// The detail is the last column in every SQLite version.
		switch detail := values[len(values)-1].(type) {
		case string:
			details = append(details, detail)
		case []byte:
			details = append(details, string(detail))
		default:
			return nil, fmt.Errorf("perftest: unexpected plan detail %T", detail)
		}
	}
	return details, rows.Err()
}

// FullScans returns the tables a plan reads in full, as the plan names them:
// the table name, or its alias when the query gives one. SQLite reports a
// full scan as "SCAN name" (before 3.36, "SCAN TABLE name"), with or without
// "USING INDEX" or "USING COVERING INDEX": walking a whole index still reads
// every row. Lookups ("SEARCH ..."), constant rows, subquery results and
// virtual tables, whose module decides how to search, are not counted.
func FullScans(plan []string) []string {
	var scanned []string
	for _, detail := range plan {
		fields := strings.Fields(detail)
		if len(fields) < 2 || fields[0] != "SCAN" {
			continue
		}
		rest := fields[1:]
		if rest[0] == "TABLE" && len(rest) > 1 {
			rest = rest[1:]
		}
		name := rest[0]
		if name == "CONSTANT" || name == "SUBQUERY" || strings.HasPrefix(name, "(") || contains(rest, "VIRTUAL") {
			continue
		}
		scanned = append(scanned, name)
		if len(rest) >= 3 && rest[1] == "AS" {
			scanned = append(scanned, rest[2])
		}
	}
	return scanned
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// NoFullScan fails t when the plan for query reads every row of table. Name
// the table as the plan does: by its alias if the query gives it one ("FROM
// photos p" plans as "SCAN p"). The failure shows the whole plan.
//
// Run it against a database with the app's real schema and migrations. With
// very few rows SQLite may still choose an index it would use at scale, but
// it can also choose a scan; run ANALYZE or load representative data first
// if a plan looks wrong.
func NoFullScan(t testing.TB, db Querier, table, query string, args ...any) {
	t.Helper()
	plan, err := Plan(t.Context(), db, query, args...)
	if err != nil {
		t.Errorf("perftest: EXPLAIN QUERY PLAN failed: %v\nquery: %s", err, query)
		return
	}
	for _, name := range FullScans(plan) {
		if strings.EqualFold(name, table) {
			t.Errorf("perftest: the query reads every row of %s; add or use an index\nquery: %s\nplan:\n  %s",
				table, query, strings.Join(plan, "\n  "))
			return
		}
	}
}
