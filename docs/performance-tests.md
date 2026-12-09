# Performance test helpers

`perftest` supports the scale tests each app is adding: one helper proves a
query uses an index, the other keeps a handler inside a latency budget. Both
take a `testing.TB` and report through `t.Errorf`, so a test can check many
queries and see every failure at once.

## Query plans

```go
perftest.NoFullScan(t, store.DB(), "photos",
	`SELECT id FROM photos WHERE owner = ? ORDER BY taken DESC LIMIT 50`, ownerID)
```

`NoFullScan` runs `EXPLAIN QUERY PLAN` on the app's own `*sql.DB` (comfylib
has no SQLite driver) and fails when the plan reads every row of the named
table. The failure shows the query and the whole plan:

```text
perftest: the query reads every row of photos; add or use an index
query: SELECT id FROM photos WHERE title = ?
plan:
  SCAN photos
```

- Name the table as the plan does. A query that aliases it (`FROM photos p`)
  plans as `SCAN p`, so pass `"p"`.
- `SCAN photos USING COVERING INDEX ...` counts as a full scan: walking a
  whole index still reads every row. `SEARCH` steps, constant rows, subquery
  results and virtual tables (FTS5, whose module decides how to search) do not.
- Both the current plan format and the one before SQLite 3.36
  (`SCAN TABLE photos AS p`) are understood, and the tests run the parser
  against plans from the SQLite on the test machine.
- Run it on a database built by the app's real migrations. SQLite may choose
  differently with very few rows; if a plan looks wrong, load representative
  data or run `ANALYZE` first.

`Plan` returns the plan detail lines and `FullScans` the scanned names, for
tests that want to assert something else.

## Latency budgets

```go
report := perftest.Budget{
	Limit:      50 * time.Millisecond,
	Percentile: 95,
	Requests:   200,
	Warmup:     10,
	CISlack:    3,
}.Check(t, handler, func(i int) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/timeline", nil)
	return withSession(r, member)
})
t.Log(report)
```

`Check` sends `Warmup` unmeasured requests, then `Requests` measured ones (100
by default), one at a time through `ServeHTTP`, and fails if any response has
the wrong status (200 unless `Status` is set) or if the nearest-rank
`Percentile` of the measured durations is over the allowed time.

**Slow CI is allowed for in the test, not hidden.** `CISlack` multiplies
`Limit` when the `CI` environment variable is set to anything but empty,
`false` or `0`, as GitHub Actions and most CI services do. It defaults to 1,
no slack; a test that needs room on shared runners says how much, and the
failure message names it:

```text
perftest: p95 latency 162ms is over the budget of 150ms (50ms with CI slack 3); median 31ms, slowest 410ms over 200 requests
```

Keep budgets generous. They are meant to catch a missing index or an N+1
query that turns milliseconds into seconds, not a 10% regression; timing in a
shared test process is too noisy for that. The requests run in process, so
the numbers cover the handler and its database, not the network or TLS.

`Percentile` is exported for tests that collect their own samples.

## Adoption

Every app's scale tests should use both.

- Songstead's `queryPlan` helper in `internal/store/scale_test.go` formats a
  plan as a tree for snapshot comparison; the full-scan assertions can move
  to `NoFullScan`, and the tree printer can stay if the snapshots are wanted.
- Imvault's tag constraint test in `internal/store/constraints_test.go` reads
  `EXPLAIN QUERY PLAN` by hand; it can call `perftest.Plan` or `NoFullScan`.
- Folkweave, Tidings, Witmoot and Overlook have no plan checks yet; their
  scale tests should start with these helpers rather than adding their own.
