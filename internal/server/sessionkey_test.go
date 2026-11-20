package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestSessionKeyFor(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		body    string
		want    string
		wantPre string // prefix match when want is empty
	}{
		{
			name:    "explicit header first",
			headers: map[string]string{"X-Session-Id": "hdr-1"},
			body:    `{"prompt_cache_key":"pck-1","session_id":"sid-1"}`,
			want:    "hdr-1",
		},
		{
			name:    "conversation header also wins",
			headers: map[string]string{"Conversation-Id": "conv-9"},
			body:    `{"prompt_cache_key":"pck-1"}`,
			want:    "conv-9",
		},
		{
			name: "prompt_cache_key beats session_id",
			body: `{"prompt_cache_key":"pck-1","session_id":"sid-1"}`,
			want: "pck-1",
		},
		{
			name: "session_id beats metadata",
			body: `{"session_id":"sid-1","metadata":{"user_id":"u-1"}}`,
			want: "sid-1",
		},
		{
			name: "metadata user id",
			body: `{"metadata":{"user_id":"u-1"}}`,
			want: "u-1",
		},
		{
			name:    "derived from first user message",
			body:    `{"model":"gpt-5.5","messages":[{"role":"system","content":"sys"},{"role":"user","content":"tell me about planes"}]}`,
			wantPre: "derived:",
		},
		{
			name: "derived stable across history growth",
			body: `{"model":"gpt-5.5","messages":[{"role":"user","content":"tell me about planes"},{"role":"assistant","content":"..."},{"role":"user","content":"more"}]}`,
			// same first user message + model -> same key as above
			wantPre: "derived:",
		},
		{
			name:    "content parts array",
			body:    `{"model":"gpt-5.5","messages":[{"role":"user","content":[{"type":"text","text":"part text"}]}]}`,
			wantPre: "derived:",
		},
		{
			name:    "responses input fallback",
			body:    `{"model":"gpt-5.5","input":"responses input text"}`,
			wantPre: "derived:",
		},
		{
			name: "nothing derivable",
			body: `{"model":"gpt-5.5","input":42}`,
			want: "",
		},
	}
	derived := map[string]string{}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest("POST", "/v1/chat/completions", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			got := sessionKeyFor(req, []byte(tc.body))
			if tc.want != "" && got != tc.want {
				t.Errorf("sessionKeyFor = %q, want %q", got, tc.want)
			}
			if tc.wantPre != "" {
				if len(got) < len(tc.wantPre) || got[:len(tc.wantPre)] != tc.wantPre {
					t.Errorf("sessionKeyFor = %q, want prefix %q", got, tc.wantPre)
				}
				if tc.name == "derived from first user message" || tc.name == "derived stable across history growth" {
					derived[tc.name] = got
				}
			}
		})
	}
	if a, b := derived["derived from first user message"], derived["derived stable across history growth"]; a != "" && a != b {
		t.Errorf("derived key changed with history growth: %q vs %q", a, b)
	}
}

// TestProbeBodyOneDecode pins the shared decode: mistyped scalar fields fall
// back tolerantly (a "stream":"true" client keeps its model), and effort is
// normalized before it reaches the DB.
func TestProbeBodyOneDecode(t *testing.T) {
	p := probeBody([]byte(`{"model":"m","stream":"TRUE","messages":[{"role":"user","content":"hi"}]}`))
	if p.Model != "m" || !p.Stream {
		t.Fatalf("mistyped body = model %q stream %v", p.Model, p.Stream)
	}
	if key := p.sessionKey(&http.Request{Header: http.Header{}}); key == "" {
		t.Fatal("derived session key empty for a chat body")
	}
	for body, want := range map[string]string{
		`{"reasoning_effort":" HIGH "}`:                            "high",
		`{"reasoning":{"effort":"XHigh"}}`:                         "xhigh",
		`{"reasoning_effort":"high","reasoning":{"effort":"low"}}`: "high",
	} {
		if got := probeBody([]byte(body)).requestEffort(); got != want {
			t.Errorf("requestEffort(%s) = %q, want %q", body, got, want)
		}
	}
	long := strings.Repeat("A", 100)
	if got := probeBody([]byte(`{"reasoning_effort":"` + long + `"}`)).requestEffort(); got != strings.Repeat("a", maxEffortLen) {
		t.Errorf("long effort = %q, want %d lowercased chars", got, maxEffortLen)
	}
	if got := probeBody([]byte(`{"thinking":true}`)).requestEffort(); got != "" {
		t.Errorf("effort without a field = %q", got)
	}
}
