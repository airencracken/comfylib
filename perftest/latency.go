// SPDX-License-Identifier: AGPL-3.0-or-later

package perftest

import (
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// now is the clock the latency helper reads; tests replace it.
var now = time.Now

// Budget is a latency budget for one handler. Set Limit and Percentile; the
// rest have defaults.
//
// Requests run one at a time, in process, through ServeHTTP, so the numbers
// measure the handler and its database, not the network. Keep the budget
// generous: it should catch an accidental full scan or N+1 query that turns
// milliseconds into seconds, not a 10% regression.
type Budget struct {
	// Limit is the time the chosen percentile must stay under, locally.
	Limit time.Duration
	// Percentile is the nearest-rank percentile checked, above 0 and at
	// most 100, such as 95. 100 checks the slowest request.
	Percentile float64
	// Requests is how many requests are measured. Zero means 100.
	Requests int
	// Warmup is how many requests run first without being measured, to
	// fill caches and prepare statements. Zero means none.
	Warmup int
	// CISlack multiplies Limit when the CI environment variable is set to
	// anything but "" or "false", as GitHub Actions and most CI services
	// do. Shared runners are slower and noisier than a workstation, and
	// writing the allowance here keeps it visible in the test instead of
	// hidden in a flaky retry. Zero means 1 (no slack); otherwise it must
	// be at least 1.
	CISlack float64
	// Status is the status every response must have. Zero means 200.
	Status int
}

// Report is what Check measured.
type Report struct {
	// Observed is the measured value at Budget.Percentile.
	Observed time.Duration
	// Allowed is Limit, multiplied by CISlack when running in CI.
	Allowed time.Duration
	// Median and Slowest describe the measured requests.
	Median, Slowest time.Duration
	// Requests is the number of measured requests.
	Requests int
	// CI reports whether CISlack applied.
	CI bool
}

func (r Report) String() string {
	return fmt.Sprintf("observed %s (median %s, slowest %s over %d requests), allowed %s",
		r.Observed, r.Median, r.Slowest, r.Requests, r.Allowed)
}

// InCI reports whether the CI environment variable marks a CI run.
func InCI() bool {
	value := strings.TrimSpace(os.Getenv("CI"))
	return value != "" && !strings.EqualFold(value, "false") && value != "0"
}

// Check sends Warmup and then Requests requests to h, building request i with
// request(i), and fails t if a response has the wrong status or the chosen
// percentile of the measured durations exceeds the allowed time. It returns
// the report either way, so a test can log it.
func (b Budget) Check(t testing.TB, h http.Handler, request func(i int) *http.Request) Report {
	t.Helper()
	b, problem := b.withDefaults()
	if problem != "" {
		t.Errorf("perftest: %s", problem)
		return Report{}
	}
	report := Report{Allowed: b.Limit, Requests: b.Requests, CI: InCI()}
	if report.CI && b.CISlack > 1 {
		report.Allowed = time.Duration(float64(b.Limit) * b.CISlack)
	}
	samples := make([]time.Duration, 0, b.Requests)
	for i := range b.Warmup + b.Requests {
		r := request(i)
		w := httptest.NewRecorder()
		started := now()
		h.ServeHTTP(w, r)
		elapsed := now().Sub(started)
		if w.Code != b.Status {
			t.Errorf("perftest: request %d (%s %s) answered %d, want %d", i, r.Method, r.URL, w.Code, b.Status)
			return report
		}
		if i >= b.Warmup {
			samples = append(samples, elapsed)
		}
	}
	slices.Sort(samples)
	report.Observed = Percentile(samples, b.Percentile)
	report.Median = Percentile(samples, 50)
	report.Slowest = samples[len(samples)-1]
	if report.Observed > report.Allowed {
		slack := ""
		if report.CI && b.CISlack > 1 {
			slack = fmt.Sprintf(" (%s with CI slack %g)", b.Limit, b.CISlack)
		}
		t.Errorf("perftest: p%g latency %s is over the budget of %s%s; median %s, slowest %s over %d requests",
			b.Percentile, report.Observed, report.Allowed, slack, report.Median, report.Slowest, report.Requests)
	}
	return report
}

func (b Budget) withDefaults() (Budget, string) {
	switch {
	case b.Limit <= 0:
		return b, "set Budget.Limit to the latency allowed"
	case math.IsNaN(b.Percentile) || b.Percentile <= 0 || b.Percentile > 100:
		return b, "set Budget.Percentile above 0 and at most 100"
	case b.Requests < 0 || b.Warmup < 0:
		return b, "Budget.Requests and Budget.Warmup cannot be negative"
	case b.CISlack != 0 && (math.IsNaN(b.CISlack) || b.CISlack < 1 || math.IsInf(b.CISlack, 0)):
		return b, "Budget.CISlack must be 0 or a finite number of at least 1"
	}
	if b.Requests == 0 {
		b.Requests = 100
	}
	if b.CISlack == 0 {
		b.CISlack = 1
	}
	if b.Status == 0 {
		b.Status = http.StatusOK
	}
	return b, ""
}

// Percentile returns the nearest-rank percentile p (above 0, at most 100) of
// sorted, which must be sorted ascending. It returns 0 for no samples.
func Percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p * float64(len(sorted)) / 100))
	return sorted[min(max(rank, 1), len(sorted))-1]
}
