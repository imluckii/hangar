package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/imluckii/hangar/internal/usage"
)

type insightsReply struct {
	Window       string `json:"window"`
	From         string `json:"from"`
	To           string `json:"to"`
	DataStart    int64  `json:"data_start"`
	SessionCount int64  `json:"session_count"`
	Models       []struct {
		Provider           string   `json:"provider"`
		Model              string   `json:"model"`
		Requests           int64    `json:"requests"`
		LatencyP50MS       float64  `json:"latency_p50_ms"`
		LatencyP95MS       float64  `json:"latency_p95_ms"`
		OutputTokensPerSec float64  `json:"output_tokens_per_sec"`
		ContextWindow      int64    `json:"context_window"`
		ContextFillPct     *float64 `json:"context_fill_pct"`
	} `json:"models"`
	Sessions []struct {
		Session     string `json:"session"`
		Environment string `json:"environment"`
		Requests    int64  `json:"requests"`
		SpanSeconds int64  `json:"span_seconds"`
	} `json:"sessions"`
	Environments []json.RawMessage `json:"environments"`
	Clients      []struct {
		Client   string `json:"client"`
		Requests int64  `json:"requests"`
		Versions []struct {
			Version string `json:"version"`
		} `json:"versions"`
	} `json:"clients"`
}

// The insight endpoint answers a complete empty shape on a fresh database:
// arrays, not nulls, and a zero data_start (no coverage claimed).
func TestAdminInsightsEmptyDB(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	var out insightsReply
	var raw map[string]json.RawMessage
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/insights?window=24h", "", &raw); code != 200 {
		t.Fatalf("insights: %d %s", code, body)
	}
	for _, key := range []string{"models", "sessions", "environments", "clients", "streams", "tools"} {
		if string(raw[key]) != "[]" {
			t.Errorf("%s = %s, want []", key, raw[key])
		}
	}
	var planLimits struct {
		Windows []json.RawMessage `json:"windows"`
		Cycles  []json.RawMessage `json:"cycles"`
		Events  []json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal(raw["plan_limits"], &planLimits); err != nil {
		t.Fatalf("plan_limits = %s: %v", raw["plan_limits"], err)
	}
	if len(planLimits.Windows)+len(planLimits.Cycles)+len(planLimits.Events) != 0 {
		t.Errorf("plan_limits = %s, want empty arrays", raw["plan_limits"])
	}
	if err := json.Unmarshal(raw["session_count"], &out.SessionCount); err != nil || out.SessionCount != 0 {
		t.Errorf("session_count = %s, want 0", raw["session_count"])
	}
	if err := json.Unmarshal(raw["data_start"], &out.DataStart); err != nil || out.DataStart != 0 {
		t.Errorf("data_start = %s, want 0", raw["data_start"])
	}

	// all is a valid range on an empty store too.
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/insights?window=all", "", &out); code != 200 || out.Window != "all" {
		t.Fatalf("window=all: %d %s %+v", code, body, out)
	}

	// A value that is not a duration is a client error, not a silent 24h.
	if code, _ := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/insights?window=yesterday", "", &out); code != 400 {
		t.Errorf("bad window status = %d, want 400", code)
	}
}

// A custom span is read by its two ends, and an incomplete or inverted one is
// a client error — the panel's calendar filter sends exactly this shape.
func TestAdminInsightsCustomRange(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	now := time.Now().UTC()
	from := now.Add(-49 * time.Hour).Unix()
	to := now.Add(-time.Hour).Unix()

	var out insightsReply
	url := fmt.Sprintf("%s/api/admin/insights?from=%d&to=%d", h.srv.URL, from, to)
	if code, body := doJSON(t, http.DefaultClient, "GET", url, "", &out); code != 200 {
		t.Fatalf("custom range: %d %s", code, body)
	}
	if out.Window != "2d" {
		t.Errorf("window = %q, want 2d", out.Window)
	}
	if out.From == "" {
		t.Error("from is empty, want the custom start")
	}
	if got, err := time.Parse(time.RFC3339, out.To); err != nil || got.Unix() != to {
		t.Errorf("to = %q (%v), want %s", out.To, err, time.Unix(to, 0).UTC().Format(time.RFC3339))
	}

	for _, u := range []string{
		fmt.Sprintf("%s/api/admin/insights?from=%d", h.srv.URL, from),
		fmt.Sprintf("%s/api/admin/insights?to=%d", h.srv.URL, to),
		fmt.Sprintf("%s/api/admin/insights?from=%d&to=%d", h.srv.URL, to, from),
	} {
		if code, body := doJSON(t, http.DefaultClient, "GET", u, "", &out); code != 400 {
			t.Errorf("%s status = %d, want 400 (%s)", u, code, body)
		}
	}
}

// A populated database returns the per-model stats, session aggregates with
// their environment, the client-version matrix and context fill.
func TestAdminInsightsPopulated(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	if _, err := h.store.InsertEnvironment(t.Context(), usage.Environment{
		Name: "laptop", KeyName: "fleet", Mode: "direct", LastSeenAt: base,
	}); err != nil {
		t.Fatal(err)
	}
	h.store.SyncModels([]usage.ModelFact{
		{Provider: "codex", Name: "m1", ContextWindow: 1000, Visible: true},
	}, time.Now())

	events := []usage.Event{
		{Time: base, AccountID: "a", Provider: "codex", Model: "m1", KeyName: "fleet",
			Session: "s1", UserAgent: "opencode/latest/2.4.0/cli", Status: 200,
			Stream: true, LatencyMS: 100, TTFTMS: 20, InputTok: 200, OutputTok: 50},
		{Time: base.Add(2 * time.Minute), AccountID: "a", Provider: "codex", Model: "m1",
			KeyName: "fleet", Session: "s1", UserAgent: "opencode/latest/2.4.0/cli", Status: 200,
			Stream: true, LatencyMS: 300, TTFTMS: 40, InputTok: 200, OutputTok: 50},
		{Time: base.Add(time.Minute), AccountID: "a", Provider: "codex", Model: "m2",
			KeyName: "fleet", Session: "s2", UserAgent: "T3 Code/0.171.0 (Ubuntu 24.4.0; x86_64) unknown (T3 Code; 0.1.12-nightly.20261121.5051)",
			Status: 200, LatencyMS: 400, InputTok: 500, OutputTok: 10},
		{Time: base.Add(3 * time.Minute), AccountID: "a", Provider: "codex", Model: "m2",
			KeyName: "fleet", Status: 200, LatencyMS: 400, InputTok: 10, OutputTok: 10},
	}
	for _, e := range events {
		h.store.Record(e)
	}
	h.store.FlushNow()

	var out insightsReply
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/insights?window=24h", "", &out); code != 200 {
		t.Fatalf("insights: %d %s", code, body)
	}
	if out.Window != "24h" || out.DataStart <= 0 {
		t.Errorf("window/data_start = %q/%d", out.Window, out.DataStart)
	}
	if len(out.Models) != 2 {
		t.Fatalf("models = %+v, want 2", out.Models)
	}
	models := make(map[string]struct {
		requests int64
		p50, p95 float64
		tps      float64
		window   int64
		fill     *float64
	}, len(out.Models))
	for _, m := range out.Models {
		models[m.Model] = struct {
			requests int64
			p50, p95 float64
			tps      float64
			window   int64
			fill     *float64
		}{m.Requests, m.LatencyP50MS, m.LatencyP95MS, m.OutputTokensPerSec, m.ContextWindow, m.ContextFillPct}
	}
	m1 := models["m1"]
	if m1.requests != 2 || m1.p50 != 200 || m1.p95 != 290 {
		t.Errorf("m1 = %+v, want 2 requests p50=200 p95=290", m1)
	}
	// 100 output tokens over 80+260ms of generation.
	if m1.tps < 294 || m1.tps > 295 {
		t.Errorf("m1 tokens/sec = %v, want ~294.12", m1.tps)
	}
	if m1.window != 1000 || m1.fill == nil || *m1.fill != 20 {
		t.Errorf("m1 context = %d/%v, want 1000/20", m1.window, m1.fill)
	}
	// m2 has no catalog entry: no invented context window.
	if m2 := models["m2"]; m2.window != 0 || m2.fill != nil {
		t.Errorf("m2 context = %d/%v, want absent", m2.window, m2.fill)
	}

	if out.SessionCount != 2 {
		t.Errorf("session_count = %d, want 2", out.SessionCount)
	}
	sessions := make(map[string]int64)
	for _, s := range out.Sessions {
		sessions[s.Session] = s.Requests
		if s.Environment != "laptop" {
			t.Errorf("session %q environment = %q, want laptop", s.Session, s.Environment)
		}
	}
	if sessions["s1"] != 2 || sessions["s2"] != 1 {
		t.Errorf("sessions = %+v, want s1=2 s2=1", sessions)
	}
	for _, s := range out.Sessions {
		if s.Session == "s1" && s.SpanSeconds != 120 {
			t.Errorf("s1 span = %d, want 120", s.SpanSeconds)
		}
	}

	clients := make(map[string]string, len(out.Clients))
	for _, c := range out.Clients {
		version := ""
		if len(c.Versions) > 0 {
			version = c.Versions[0].Version
		}
		clients[c.Client] = version
	}
	if clients["opencode"] != "2.4.0" {
		t.Errorf("opencode cell = %q, want 2.4.0", clients["opencode"])
	}
	if clients["T3 Code"] != "0.1.12-nightly.20261121.5051" {
		t.Errorf("T3 Code cell = %q", clients["T3 Code"])
	}
	if clients["unknown"] != "" {
		t.Errorf("empty-UA request missing from matrix: %+v", out.Clients)
	}

	// all covers the same rows and still answers.
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/insights?window=all", "", &out); code != 200 || out.Window != "all" || len(out.Models) != 2 {
		t.Fatalf("window=all: %d %s window=%q models=%d", code, body, out.Window, len(out.Models))
	}
}

type trackingInsightsReply struct {
	Streams []struct {
		Provider      string  `json:"provider"`
		Model         string  `json:"model"`
		Streams       int64   `json:"streams"`
		StallRequests int64   `json:"stall_requests"`
		Stalls        int64   `json:"stalls"`
		GapP50MS      float64 `json:"gap_p50_ms"`
		GapP95MS      float64 `json:"gap_p95_ms"`
		TPSP50        float64 `json:"tps_p50"`
	} `json:"streams"`
	Tools []struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		Requests int64  `json:"requests"`
		Calls    int64  `json:"calls"`
		Tools    []struct {
			Name     string `json:"name"`
			Calls    int64  `json:"calls"`
			Requests int64  `json:"requests"`
		} `json:"tools"`
	} `json:"tools"`
	PlanLimits struct {
		Windows []struct {
			AccountID   string  `json:"account_id"`
			WindowKey   string  `json:"window_key"`
			WindowLabel string  `json:"window_label"`
			PercentUsed float64 `json:"percent_used"`
		} `json:"windows"`
		Cycles []json.RawMessage `json:"cycles"`
		Events []struct {
			WindowKey string `json:"window_key"`
			Kind      string `json:"kind"`
		} `json:"events"`
	} `json:"plan_limits"`
}

// The insights reply carries the tracking-depth sections: streaming quality
// and tool-call counts per model, plus the plan-limit state the pollers saw.
func TestAdminInsightsTrackingDepth(t *testing.T) {
	h := newHarnessN(t, []string{"a"}, nil, true)
	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)

	events := []usage.Event{
		{Time: base, AccountID: "a", Provider: "codex", Model: "m1", Session: "s1",
			Status: 200, Stream: true, LatencyMS: 100, TTFTMS: 20, InputTok: 10, OutputTok: 40,
			GapP50MS: 400, GapMaxMS: 2500, Stalls: 1, TPSP50: 30,
			ToolCalls: 6, Tools: []usage.ToolUse{{Name: "read", Calls: 5}, {Name: "grep", Calls: 1}}},
		{Time: base.Add(time.Minute), AccountID: "a", Provider: "codex", Model: "m1", Session: "s1",
			Status: 200, Stream: true, LatencyMS: 100, TTFTMS: 20, InputTok: 10, OutputTok: 40,
			GapP50MS: 600, GapMaxMS: 600, TPSP50: 50,
			ToolCalls: 2, Tools: []usage.ToolUse{{Name: "read", Calls: 2}}},
		{Time: base.Add(2 * time.Minute), AccountID: "a", Provider: "codex", Model: "m2", Session: "s2",
			Status: 200, LatencyMS: 200, InputTok: 5, OutputTok: 5,
			ToolCalls: 1, Tools: []usage.ToolUse{{Name: "shell", Calls: 1}}},
	}
	for _, e := range events {
		h.store.Record(e)
	}
	h.store.FlushNow()

	reset := time.Now().UTC().Add(3 * time.Hour).Truncate(time.Second)
	h.store.RecordQuotaWindows([]usage.QuotaWindowSnapshot{
		{TS: base, AccountID: "a", Provider: "codex", Key: "weekly", Label: "Weekly",
			PercentUsed: 20, WindowSeconds: 604800, ResetsAt: &reset},
	})
	h.store.FlushNow()
	h.store.RecordQuotaWindows([]usage.QuotaWindowSnapshot{
		{TS: base.Add(time.Hour), AccountID: "a", Provider: "codex", Key: "weekly", Label: "Weekly",
			PercentUsed: 30, WindowSeconds: 604800, ResetsAt: &reset},
	})
	h.store.FlushNow()

	var out trackingInsightsReply
	if code, body := doJSON(t, http.DefaultClient, "GET", h.srv.URL+"/api/admin/insights?window=24h", "", &out); code != 200 {
		t.Fatalf("insights: %d %s", code, body)
	}
	if len(out.Streams) != 1 {
		t.Fatalf("streams = %+v, want one model", out.Streams)
	}
	st := out.Streams[0]
	if st.Model != "m1" || st.Streams != 2 || st.StallRequests != 1 || st.Stalls != 1 {
		t.Errorf("stream row = %+v", st)
	}
	if st.GapP50MS != 500 || st.GapP95MS != 590 || st.TPSP50 != 40 {
		t.Errorf("stream percentiles = %v/%v/%v, want 500/590/40", st.GapP50MS, st.GapP95MS, st.TPSP50)
	}

	type toolCell struct {
		calls, requests int64
	}
	tools := make(map[string]struct {
		requests, calls int64
		names           map[string]toolCell
	}, len(out.Tools))
	for _, row := range out.Tools {
		names := make(map[string]toolCell, len(row.Tools))
		for _, tl := range row.Tools {
			names[tl.Name] = toolCell{calls: tl.Calls, requests: tl.Requests}
		}
		tools[row.Model] = struct {
			requests, calls int64
			names           map[string]toolCell
		}{row.Requests, row.Calls, names}
	}
	// read: 5 calls in one request plus 2 in another; grep once. The real
	// call counts must not collapse to the number of requests.
	if m1 := tools["m1"]; m1.requests != 2 || m1.calls != 8 ||
		m1.names["read"] != (toolCell{7, 2}) || m1.names["grep"] != (toolCell{1, 1}) {
		t.Errorf("m1 tools = %+v", m1)
	}
	if m2 := tools["m2"]; m2.requests != 1 || m2.calls != 1 || m2.names["shell"] != (toolCell{1, 1}) {
		t.Errorf("m2 tools = %+v", m2)
	}

	if len(out.PlanLimits.Windows) != 1 {
		t.Fatalf("plan_limits.windows = %+v, want one window", out.PlanLimits.Windows)
	}
	win := out.PlanLimits.Windows[0]
	if win.WindowKey != "weekly" || win.WindowLabel != "Weekly" || win.PercentUsed != 30 {
		t.Errorf("plan window = %+v", win)
	}
	found := false
	for _, ev := range out.PlanLimits.Events {
		if ev.WindowKey == "weekly" && ev.Kind == "window_added" {
			found = true
		}
	}
	if !found {
		t.Errorf("plan_limits.events = %+v, want a window_added for weekly", out.PlanLimits.Events)
	}
}
