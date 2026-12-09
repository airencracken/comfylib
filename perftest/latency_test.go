// SPDX-License-Identifier: AGPL-3.0-or-later

package perftest

import (
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeClock makes each handler call take a scripted duration.
type fakeClock struct {
	at    time.Time
	costs []time.Duration
	calls int
}

func (c *fakeClock) install(t *testing.T) {
	t.Helper()
	previous := now
	now = func() time.Time { return c.at }
	t.Cleanup(func() { now = previous })
}

func (c *fakeClock) handler(status int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.at = c.at.Add(c.costs[c.calls%len(c.costs)])
		c.calls++
		w.WriteHeader(status)
	})
}

func get(int) *http.Request { return httptest.NewRequest(http.MethodGet, "/timeline", nil) }

func ms(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func TestBudgetPassesUnderAndFailsOverThePercentile(t *testing.T) {
	t.Setenv("CI", "")
	// 100 requests: 94 take 1ms, then 6 take 50ms. p94 is 1ms, p95 is 50ms.
	costs := append(slices.Repeat([]time.Duration{ms(1)}, 94), slices.Repeat([]time.Duration{ms(50)}, 6)...)
	for _, tc := range []struct {
		percentile float64
		limit      time.Duration
		fails      bool
	}{
		{94, ms(2), false},
		{95, ms(2), true},
		{95, ms(50), false}, // the limit is inclusive
		{100, ms(49), true},
		{50, ms(1), false},
	} {
		clock := &fakeClock{costs: costs}
		clock.install(t)
		rec := record(t)
		report := Budget{Limit: tc.limit, Percentile: tc.percentile}.Check(rec, clock.handler(http.StatusOK), get)
		if failed := rec.failed() != ""; failed != tc.fails {
			t.Errorf("p%g under %s: failed=%t (%s), report %s", tc.percentile, tc.limit, failed, rec.failed(), report)
		}
		if clock.calls != 100 || report.Requests != 100 || report.Slowest != ms(50) || report.Median != ms(1) {
			t.Errorf("report %+v after %d calls", report, clock.calls)
		}
		if tc.fails && !strings.Contains(rec.failed(), "over the budget") {
			t.Errorf("unclear failure %q", rec.failed())
		}
	}
}

func TestBudgetWarmupIsNotMeasured(t *testing.T) {
	t.Setenv("CI", "")
	clock := &fakeClock{costs: append([]time.Duration{ms(500), ms(500)}, slices.Repeat([]time.Duration{ms(1)}, 10)...)}
	clock.install(t)
	rec := record(t)
	report := Budget{Limit: ms(5), Percentile: 100, Requests: 10, Warmup: 2}.Check(rec, clock.handler(http.StatusOK), get)
	if rec.failed() != "" || clock.calls != 12 || report.Slowest != ms(1) {
		t.Fatal(rec.failed(), clock.calls, report)
	}
}

func TestBudgetCISlackIsExplicit(t *testing.T) {
	costs := []time.Duration{ms(15)}
	for _, tc := range []struct {
		ci    string
		slack float64
		fails bool
	}{
		{"", 2, true},       // a workstation gets no slack
		{"true", 2, false},  // CI doubles 10ms to 20ms
		{"1", 2, false},     // any non-false value marks CI
		{"false", 2, true},  // CI=false is not CI
		{"0", 2, true},      // nor is CI=0
		{"true", 0, true},   // no slack unless the test asks for it
		{"true", 1.2, true}, // 12ms is still too little
	} {
		t.Setenv("CI", tc.ci)
		clock := &fakeClock{costs: costs}
		clock.install(t)
		rec := record(t)
		report := Budget{Limit: ms(10), Percentile: 95, Requests: 5, CISlack: tc.slack}.Check(rec, clock.handler(http.StatusOK), get)
		if failed := rec.failed() != ""; failed != tc.fails {
			t.Errorf("CI=%q slack %g: failed=%t %s", tc.ci, tc.slack, failed, report)
		}
		if tc.fails && tc.ci == "true" && tc.slack > 1 && !strings.Contains(rec.failed(), "CI slack") {
			t.Errorf("the failure must name the CI slack: %q", rec.failed())
		}
	}
}

func TestBudgetRejectsBadSettingsAndWrongStatus(t *testing.T) {
	t.Setenv("CI", "")
	for _, b := range []Budget{
		{Percentile: 95},
		{Limit: ms(1)},
		{Limit: ms(1), Percentile: 0},
		{Limit: ms(1), Percentile: 101},
		{Limit: ms(1), Percentile: math.NaN()},
		{Limit: ms(1), Percentile: 95, Requests: -1},
		{Limit: ms(1), Percentile: 95, Warmup: -1},
		{Limit: ms(1), Percentile: 95, CISlack: 0.5},
		{Limit: ms(1), Percentile: 95, CISlack: math.Inf(1)},
		{Limit: ms(1), Percentile: 95, CISlack: math.NaN()},
	} {
		clock := &fakeClock{costs: []time.Duration{0}}
		clock.install(t)
		rec := record(t)
		b.Check(rec, clock.handler(http.StatusOK), get)
		if rec.failed() == "" || clock.calls != 0 {
			t.Errorf("%+v was accepted", b)
		}
	}
	clock := &fakeClock{costs: []time.Duration{0}}
	clock.install(t)
	rec := record(t)
	Budget{Limit: ms(1), Percentile: 95}.Check(rec, clock.handler(http.StatusInternalServerError), get)
	if !strings.Contains(rec.failed(), "answered 500, want 200") || clock.calls != 1 {
		t.Fatal(rec.failed(), clock.calls)
	}
	rec = record(t)
	Budget{Limit: ms(1), Percentile: 95, Status: http.StatusNoContent, Requests: 3}.
		Check(rec, (&fakeClock{costs: []time.Duration{0}}).handler(http.StatusNoContent), get)
	if rec.failed() != "" {
		t.Fatal(rec.failed())
	}
}

// A real handler on the real clock, with a budget no machine should miss.
func TestBudgetMeasuresARealHandler(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("timeline"))
	})
	seen := map[string]bool{}
	report := Budget{Limit: time.Second, Percentile: 99, Requests: 50, CISlack: 3}.Check(t, handler, func(i int) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/?n="+string(rune('a'+i%26)), nil)
		seen[r.URL.RawQuery] = true
		return r
	})
	if report.Requests != 50 || report.Observed <= 0 || report.Observed > report.Slowest || len(seen) != 26 {
		t.Fatal(report, len(seen))
	}
}

func TestPercentileIsNearestRank(t *testing.T) {
	samples := []time.Duration{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	for p, want := range map[float64]time.Duration{10: 1, 10.1: 2, 50: 5, 90: 9, 95: 10, 99.9: 10, 100: 10, 0.0001: 1} {
		if got := Percentile(samples, p); got != want {
			t.Errorf("p%g = %d, want %d", p, got, want)
		}
	}
	if Percentile(nil, 50) != 0 {
		t.Fatal("no samples")
	}
	hundred := make([]time.Duration, 100)
	for i := range hundred {
		hundred[i] = time.Duration(i + 1)
	}
	if Percentile(hundred, 95) != 95 || Percentile(hundred, 99) != 99 {
		t.Fatal("p95 of 1..100 must be 95, without floating point drift")
	}
}

// The percentile is a sample, never falls outside the samples, and does not
// decrease as p grows.
func TestPercentileProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(31, 32))
	for range 5000 {
		samples := make([]time.Duration, 1+r.IntN(200))
		for i := range samples {
			samples[i] = time.Duration(r.IntN(1000))
		}
		slices.Sort(samples)
		previous := time.Duration(-1)
		for p := 1.0; p <= 100; p += 0.5 + r.Float64()*5 {
			got := Percentile(samples, p)
			if got < samples[0] || got > samples[len(samples)-1] || got < previous || !slices.Contains(samples, got) {
				t.Fatalf("p%g of %v = %d", p, samples, got)
			}
			// At least p percent of the samples are at or below it.
			at := 0
			for _, s := range samples {
				if s <= got {
					at++
				}
			}
			if float64(at)*100 < p*float64(len(samples)) {
				t.Fatalf("p%g = %d covers only %d of %d", p, got, at, len(samples))
			}
			previous = got
		}
	}
}
