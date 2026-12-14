package usage

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ParseFinish pulls the terminal reason out of a client-face JSON document.
// Chat faces report choices[0].finish_reason ("stop", "length",
// "tool_calls", ...), the responses face reports response.status plus
// incomplete_details.reason, the Anthropic face stop_reason. Empty string
// when the document carries none.
func ParseFinish(raw []byte) string {
	if !bytes.Contains(raw, []byte("finish")) {
		// the responses face says status:"incomplete"; the anthropic face
		// says stop_reason — neither carries the word "finish"
		if !bytes.Contains(raw, []byte(`"status"`)) && !bytes.Contains(raw, []byte("stop_reason")) {
			return ""
		}
	}
	var shapes struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Response *struct {
			Status            string `json:"status"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
		StopReason string `json:"stop_reason"`
		Delta      *struct {
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
	}
	if err := json.Unmarshal(raw, &shapes); err != nil {
		return ""
	}
	if len(shapes.Choices) > 0 && shapes.Choices[0].FinishReason != "" {
		return shapes.Choices[0].FinishReason
	}
	if shapes.Response != nil && shapes.Response.Status == "incomplete" {
		if shapes.Response.IncompleteDetails != nil && shapes.Response.IncompleteDetails.Reason != "" {
			return shapes.Response.IncompleteDetails.Reason
		}
		return shapes.Response.Status
	}
	if shapes.StopReason != "" && shapes.StopReason != "end_turn" {
		return shapes.StopReason
	}
	if shapes.Delta != nil && shapes.Delta.StopReason != "" && shapes.Delta.StopReason != "end_turn" {
		return shapes.Delta.StopReason
	}
	return ""
}

// TerminalKind classifies one SSE event's completion evidence.
type TerminalKind int

const (
	// TerminalNone is a frame that says nothing about completion.
	TerminalNone TerminalKind = iota
	// TerminalComplete is protocol evidence that the reply ended normally
	// (chat finish_reason or [DONE], responses completed/incomplete,
	// anthropic message_stop).
	TerminalComplete
	// TerminalFailure is an explicit provider failure frame.
	TerminalFailure
)

// TerminalEvidence is the completion evidence carried by one SSE event.
type TerminalEvidence struct {
	Kind   TerminalKind
	Reason string // bounded terminal reason, empty when the frame names none
}

// ParseTerminal reads one SSE data payload (the bytes after "data:", already
// trimmed) for terminal evidence in the given dialect. done reports the SSE
// sentinel payload "[DONE]". Unknown dialects never report terminal evidence:
// an opaque native protocol cannot be judged by another dialect's grammar.
func ParseTerminal(dialect Dialect, payload []byte, done bool) TerminalEvidence {
	if done {
		if dialect == DialectChat {
			return TerminalEvidence{Kind: TerminalComplete}
		}
		return TerminalEvidence{}
	}
	if len(payload) == 0 || payload[0] != '{' {
		return TerminalEvidence{}
	}
	var ev struct {
		Type    string          `json:"type"`
		Error   json.RawMessage `json:"error"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Response *struct {
			Status            string `json:"status"`
			IncompleteDetails *struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
		StopReason string `json:"stop_reason"`
		Delta      *struct {
			StopReason string `json:"stop_reason"`
		} `json:"delta"`
	}
	if err := json.Unmarshal(payload, &ev); err != nil {
		return TerminalEvidence{}
	}
	if hasJSONError(ev.Error) || ev.Type == "error" {
		return TerminalEvidence{Kind: TerminalFailure, Reason: NormalizeFinishReason(ev.Type)}
	}
	switch dialect {
	case DialectChat:
		for _, c := range ev.Choices {
			if c.FinishReason != "" {
				return TerminalEvidence{Kind: TerminalComplete, Reason: NormalizeFinishReason(c.FinishReason)}
			}
		}
	case DialectResponses:
		switch ev.Type {
		case "response.failed":
			return TerminalEvidence{Kind: TerminalFailure, Reason: "failed"}
		case "response.incomplete":
			reason := "incomplete"
			if ev.Response != nil && ev.Response.IncompleteDetails != nil &&
				ev.Response.IncompleteDetails.Reason != "" {
				reason = ev.Response.IncompleteDetails.Reason
			}
			return TerminalEvidence{Kind: TerminalComplete, Reason: NormalizeFinishReason(reason)}
		case "response.completed":
			return TerminalEvidence{Kind: TerminalComplete}
		}
	case DialectAnthropic:
		if ev.Type == "message_stop" {
			return TerminalEvidence{Kind: TerminalComplete, Reason: NormalizeFinishReason(ev.StopReason)}
		}
	}
	return TerminalEvidence{}
}

// hasJSONError reports whether a decoded "error" member is a real payload
// rather than absent or JSON null.
func hasJSONError(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

// NormalizeFinishReason bounds a provider-supplied terminal reason to a safe,
// short identifier: trimmed, control-free and at most 64 bytes of UTF-8.
func NormalizeFinishReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range reason {
		if r < 0x20 || r == 0x7f {
			continue
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '_', r == '-', r == '.', r == ':':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	for len(out) > 64 {
		_, size := utf8.DecodeLastRuneInString(out)
		out = out[:len(out)-size]
	}
	return out
}

// Error codes for v7 events. Every stored error is one of these codes plus
// its fixed message; no raw upstream text is ever persisted.
const (
	CodeInvalidKey          = "invalid_key"
	CodeKeyRateLimited      = "key_rate_limited"
	CodeModelHidden         = "model_hidden"
	CodeModelOutOfScope     = "model_out_of_scope"
	CodeInvalidRequest      = "invalid_request"
	CodeNoAccounts          = "no_accounts"
	CodeUpstreamRejected    = "upstream_rejected"
	CodeUpstreamUnavailable = "upstream_unavailable"
	CodeUpstreamStreamFail  = "upstream_stream_failed"
	CodeMissingTerminal     = "missing_terminal"
	CodeClientCancelled     = "client_cancelled"
	CodeServerShutdown      = "server_shutdown"
	CodeInternalError       = "internal_error"
)

// errorMessages is the fixed, privacy-safe text for every allowed code.
var errorMessages = map[string]string{
	CodeInvalidKey:          "Invalid or missing API key",
	CodeKeyRateLimited:      "API key rate limit exceeded",
	CodeModelHidden:         "Model is hidden",
	CodeModelOutOfScope:     "Model is outside this key's scope",
	CodeInvalidRequest:      "Invalid request",
	CodeNoAccounts:          "No eligible accounts",
	CodeUpstreamRejected:    "Upstream rejected the request",
	CodeUpstreamUnavailable: "Upstream unavailable",
	CodeUpstreamStreamFail:  "Upstream stream interrupted",
	CodeMissingTerminal:     "Stream ended before completion",
	CodeClientCancelled:     "Client cancelled",
	CodeServerShutdown:      "Server stopped during request",
	CodeInternalError:       "Internal error",
}

// ErrorMessage returns the fixed text for an error code.
func ErrorMessage(code string) string { return errorMessages[code] }

// IsErrorCode reports whether code is one of the allowed v7 codes.
func IsErrorCode(code string) bool { return errorMessages[code] != "" }

// NormalizeErrorCode maps an unknown code to internal_error so a stored code
// can never carry caller text. Empty stays empty (no error).
func NormalizeErrorCode(code string) string {
	if code == "" {
		return ""
	}
	if IsErrorCode(code) {
		return code
	}
	return CodeInternalError
}

// LocalRejectCode returns the code for a pre-pool rejection. Callers pass the
// most specific code they have; an unrecognized one becomes invalid_request,
// never caller-supplied text.
func LocalRejectCode(code string) string {
	switch code {
	case CodeInvalidKey, CodeKeyRateLimited, CodeModelHidden,
		CodeModelOutOfScope, CodeInvalidRequest, CodeNoAccounts:
		return code
	}
	return CodeInvalidRequest
}

// FixedErrorCode maps a recorded status and error class to one v7 error code.
// It is the one deterministic mapping used both when recording a new event and
// when converting legacy rows during the v7 migration.
func FixedErrorCode(status int, kind string) string {
	switch kind {
	case "cancel":
		return CodeClientCancelled
	case "shutdown":
		return CodeServerShutdown
	case "incomplete":
		return CodeMissingTerminal
	case "stream":
		return CodeUpstreamStreamFail
	case "quota":
		return CodeUpstreamRejected
	case "auth":
		if status == 401 || status == 403 {
			return CodeInvalidKey
		}
		return CodeUpstreamRejected
	case "client":
		return CodeInvalidRequest
	case "transient":
		return CodeUpstreamUnavailable
	}
	if status == 0 && kind == "" {
		return ""
	}
	switch {
	case status == 499:
		return CodeClientCancelled
	case status == 401 || status == 403:
		return CodeInvalidKey
	case status == 429:
		return CodeUpstreamRejected
	case status >= 500:
		return CodeUpstreamUnavailable
	case status >= 400:
		return CodeInvalidRequest
	}
	if kind != "" {
		return CodeInternalError
	}
	return ""
}

// Outcome is one v7 request outcome.
type Outcome string

const (
	OutcomeOK          Outcome = "ok"
	OutcomeError       Outcome = "error"
	OutcomeCancelled   Outcome = "cancelled"
	OutcomeRejected    Outcome = "rejected"
	OutcomeInterrupted Outcome = "interrupted"
)

// UsageState is the v7 token-evidence classification.
type UsageState string

const (
	UsageStateReported      UsageState = "reported"
	UsageStateUnknown       UsageState = "unknown"
	UsageStateNotApplicable UsageState = "not_applicable"
)

// Classification is the evidence the proxy worker holds when one inference
// request finishes. Zero values are safe: an unremarkable 200 with no other
// evidence classifies as ok/unknown.
type Classification struct {
	// Rejected marks a request refused before any pool execution.
	Rejected bool
	// RejectCode is the local rejection code (invalid_key, key_rate_limited,
	// model_hidden, model_out_of_scope, invalid_request, no_accounts).
	RejectCode string
	// Cancelled marks a client hang-up and Shutdown a server drain. A hang-up
	// after a delivered terminal frame is not an abort (see Classify).
	Cancelled bool
	Shutdown  bool
	// WS marks an accepted WebSocket connection event.
	WS bool
	// Status is the recorded status (the relay's mid-stream 200 included).
	Status int
	// HTTPStatus is the committed response head; 0 when none was written.
	HTTPStatus int
	// ErrorKind is the observed pool/relay class (transient|quota|auth|
	// client|unknown|stream|cancel|shutdown).
	ErrorKind string
	// Streamed reports an SSE reply in a known Dialect.
	Streamed bool
	Dialect  Dialect
	// Observed reports at least one recognized dialect data event.
	Observed bool
	// Terminal reports protocol completion evidence; TerminalFailed reports
	// an explicit provider failure frame.
	Terminal       bool
	TerminalFailed bool
	// UsageReported reports a recognized usage object with at least one
	// numeric token count.
	UsageReported bool
}

// deliveredTerminal reports a stream whose complete terminal frame reached
// the client under a 2xx head: the answer was delivered in full, so what the
// client does with the connection afterwards does not change the outcome.
func (c Classification) deliveredTerminal() bool {
	return c.Terminal && !c.TerminalFailed && c.HTTPStatus >= 200 && c.HTTPStatus < 300
}

// Telemetry is the derived v7 classification of one finished request.
type Telemetry struct {
	Status     int
	Outcome    string
	UsageState string
	ErrorKind  string
	ErrorCode  string
	Error      string
}

// Classify derives outcome, usage state, error class and code from the
// evidence the worker observed. Precedence: server drain, client cancel
// before the terminal frame, local rejection, explicit stream failure,
// missing terminal, other errors, ok. A client hang-up after the complete
// terminal frame was written to it changes nothing: the answer was delivered.
func Classify(c Classification) Telemetry {
	t := Telemetry{Status: c.Status, Outcome: string(OutcomeOK)}
	switch {
	case c.Rejected:
		t.UsageState = string(UsageStateNotApplicable)
	case c.WS:
		t.UsageState = string(UsageStateUnknown)
	case c.UsageReported:
		t.UsageState = string(UsageStateReported)
	default:
		t.UsageState = string(UsageStateUnknown)
	}
	fixedStatus := c.Status
	if fixedStatus == 0 {
		fixedStatus = c.HTTPStatus
	}
	switch {
	case c.Shutdown:
		t.Outcome = string(OutcomeInterrupted)
		t.ErrorKind = "shutdown"
		t.ErrorCode = CodeServerShutdown
	case c.Cancelled && !c.deliveredTerminal():
		t.Outcome = string(OutcomeCancelled)
		t.Status = 499
		t.ErrorKind = "cancel"
		t.ErrorCode = CodeClientCancelled
	case c.Cancelled:
		// The client dropped the connection only after the complete terminal
		// frame had been written to it. Codex and similar clients close the
		// stream the moment they read response.completed instead of waiting
		// for the upstream EOF, so this is how a successful request normally
		// ends for them, not an abort: keep the committed head and record the
		// delivered answer.
		t.Status = c.HTTPStatus
	case c.Rejected:
		t.Outcome = string(OutcomeRejected)
		t.ErrorKind = "client"
		t.ErrorCode = LocalRejectCode(c.RejectCode)
	case c.TerminalFailed || c.ErrorKind == "stream":
		t.Outcome = string(OutcomeError)
		t.ErrorKind = "stream"
		t.ErrorCode = CodeUpstreamStreamFail
	case c.Streamed && c.Dialect.Known() && c.Observed && !c.Terminal &&
		c.HTTPStatus >= 200 && c.HTTPStatus < 300:
		t.Outcome = string(OutcomeError)
		t.ErrorKind = "incomplete"
		t.ErrorCode = CodeMissingTerminal
	case c.ErrorKind != "" || fixedStatus >= 400:
		t.Outcome = string(OutcomeError)
		t.ErrorKind = c.ErrorKind
		t.ErrorCode = FixedErrorCode(fixedStatus, c.ErrorKind)
	}
	if t.ErrorCode != "" {
		t.Error = ErrorMessage(t.ErrorCode)
	}
	return t
}

// ClassifyLegacyOutcome maps a pre-v7 row to the outcome vocabulary without
// rewriting it in place. 499 or kind cancel is cancelled; a 2xx/3xx with no
// error class is ok; everything else is error.
func ClassifyLegacyOutcome(status int, kind string) string {
	if status == 499 || kind == "cancel" {
		return string(OutcomeCancelled)
	}
	if status >= 200 && status < 400 && kind == "" {
		return string(OutcomeOK)
	}
	return string(OutcomeError)
}
