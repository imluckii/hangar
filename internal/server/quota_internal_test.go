package server

import (
	"math"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

var qT0 = time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)

func qRow(min int, account string, primary, secondary float64) usage.QuotaSnapshot {
	return usage.QuotaSnapshot{
		TS:        qT0.Add(time.Duration(min) * time.Minute),
		AccountID: account, PrimaryUsed: primary, SecondaryUsed: secondary,
	}
}

// TestQuotaFoldPoolsAndExcludes covers the series math: pooled remaining is
// Σ(100 − primary_used) over accounts whose latest row HAS a primary
// window; accounts without one are excluded, never zero.
func TestQuotaFoldPoolsAndExcludes(t *testing.T) {
	rows := []usage.QuotaSnapshot{
		qRow(0, "a", 40, 5),     // a: 60 remaining
		qRow(60, "b", -1, -1),   // b has no window yet: pool stays 60
		qRow(120, "c", 100, 50), // c: 0 remaining
		qRow(180, "a", 80, 5),   // a drains to 20
	}
	pts, latest := quotaFold(rows, nil, 100)

	want := []float64{60, 60, 60, 20}
	if len(pts) != len(want) {
		t.Fatalf("points = %d, want %d (%+v)", len(pts), len(want), pts)
	}
	for i, w := range want {
		if pts[i].Remaining != w {
			t.Errorf("pts[%d].Remaining = %v, want %v", i, pts[i].Remaining, w)
		}
	}

	// Drain: 60 -> 20 over one hour = 40%/h.
	if pts[1].DrainPerHour == nil {
		t.Fatalf("pts[1].DrainPerHour = nil, want a value (60 -> 60 in 1h is 0)")
	}
	if got := *pts[3].DrainPerHour; math.Abs(got-40) > 0.01 {
		t.Errorf("pts[3].DrainPerHour = %v, want 40", got)
	}
	// First point carries no slope.
	if pts[0].DrainPerHour != nil {
		t.Errorf("pts[0].DrainPerHour = %v, want nil", *pts[0].DrainPerHour)
	}

	// Latest per account for the aggregate; b kept with absent windows.
	if latest["a"].PrimaryUsed != 80 || latest["c"].PrimaryUsed != 100 {
		t.Errorf("latest = %+v", latest)
	}
	if _, ok := latest["b"]; !ok {
		t.Errorf("latest missing b (absent windows stay visible, excluded later)")
	}
	if len(latest) != 3 {
		t.Errorf("latest = %d accounts, want 3", len(latest))
	}
}

// TestQuotaFoldAccountFilter proves removed accounts (rows kept until the
// 30d prune) drop out of the pool.
func TestQuotaFoldAccountFilter(t *testing.T) {
	rows := []usage.QuotaSnapshot{
		qRow(0, "a", 40, -1),
		qRow(1, "ghost", 100, -1),
	}
	pts, latest := quotaFold(rows, map[string]bool{"a": true}, 100)
	if len(pts) != 1 || pts[0].Remaining != 60 {
		t.Fatalf("points = %+v, want one at 60", pts)
	}
	if _, ok := latest["ghost"]; ok {
		t.Errorf("ghost account leaked into latest")
	}
}

// TestQuotaFoldDownsamples keeps the endpoints and the count.
func TestQuotaFoldDownsamples(t *testing.T) {
	var rows []usage.QuotaSnapshot
	for i := 0; i < 1000; i++ {
		rows = append(rows, qRow(i, "a", float64(i)/10, -1))
	}
	pts, _ := quotaFold(rows, nil, 100)
	if len(pts) != 100 {
		t.Fatalf("points = %d, want 100", len(pts))
	}
	if !pts[0].TS.Equal(rows[0].TS) || !pts[len(pts)-1].TS.Equal(rows[len(rows)-1].TS) {
		t.Errorf("downsample dropped the endpoints")
	}
}

// TestQuotaAggregateFrom is the pooled math incl. accounts without the
// window: they are excluded from both remaining and total, never counted
// as zero.
func TestQuotaAggregateFrom(t *testing.T) {
	latest := map[string]usage.QuotaSnapshot{
		"a": {PrimaryUsed: 40, SecondaryUsed: -1},  // weekly absent
		"b": {PrimaryUsed: -1, SecondaryUsed: 10},  // primary absent
		"c": {PrimaryUsed: 100, SecondaryUsed: 90}, // fully drained
	}
	agg := quotaAggregateFrom(latest, false)
	if agg.Remaining != 60 { // (100-40) + (100-100); b excluded
		t.Errorf("pooled remaining = %v, want 60", agg.Remaining)
	}
	if agg.Total != 200 || agg.Accounts != 2 {
		t.Errorf("pooled total/accounts = %v/%d, want 200/2", agg.Total, agg.Accounts)
	}
	weekly := quotaAggregateFrom(latest, true)
	if weekly.Remaining != 100 { // (100-10) + (100-90); a excluded
		t.Errorf("weekly remaining = %v, want 100", weekly.Remaining)
	}
	if weekly.Total != 200 || weekly.Accounts != 2 {
		t.Errorf("weekly total/accounts = %v/%d, want 200/2", weekly.Total, weekly.Accounts)
	}
}

// TestQuotaSlope fits %/hour: a line draining 10%/h must read as +10,
// refilling as negative drain.
func TestQuotaSlope(t *testing.T) {
	drain := make([]quotaPoint, 7)
	for i := range drain {
		drain[i] = quotaPoint{TS: qT0.Add(time.Duration(i) * time.Hour), Remaining: float64(100 - 10*i)}
	}
	if got := quotaSlope(drain); math.Abs(got-10) > 1e-6 {
		t.Errorf("slope = %v, want 10", got)
	}
	fill := make([]quotaPoint, 7)
	for i := range fill {
		fill[i] = quotaPoint{TS: qT0.Add(time.Duration(i) * time.Hour), Remaining: float64(10 * i)}
	}
	if got := quotaSlope(fill); got >= 0 {
		t.Errorf("slope on refill = %v, want negative", got)
	}
	if got := quotaSlope(drain[:1]); got != 0 {
		t.Errorf("slope on one point = %v, want 0", got)
	}
}

func TestQuotaSeriesTracksReportingCapacity(t *testing.T) {
	rows := []usage.QuotaSnapshot{{AccountID: "a", PrimaryUsed: 20}, {AccountID: "b", PrimaryUsed: 40}, {AccountID: "a", PrimaryUsed: -1}}
	points, _ := quotaFold(rows, nil, 100)
	for i, want := range []float64{100, 200, 100} {
		if points[i].Total != want {
			t.Errorf("point %d capacity %v, want %v", i, points[i].Total, want)
		}
	}
}
