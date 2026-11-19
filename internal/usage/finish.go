package usage

import (
	"bytes"
	"encoding/json"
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
	}
	if err := json.Unmarshal(raw, &shapes); err != nil {
		return ""
	}
	if len(shapes.Choices) > 0 && shapes.Choices[0].FinishReason != "" {
		return shapes.Choices[0].FinishReason
	}
	if shapes.Response != nil && shapes.Response.Status != "" && shapes.Response.Status != "completed" {
		if shapes.Response.IncompleteDetails != nil && shapes.Response.IncompleteDetails.Reason != "" {
			return shapes.Response.IncompleteDetails.Reason
		}
		return shapes.Response.Status
	}
	if shapes.StopReason != "" && shapes.StopReason != "end_turn" {
		return shapes.StopReason
	}
	return ""
}
