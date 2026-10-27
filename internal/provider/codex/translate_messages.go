package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/claude"
)

// The messages face on codex: an Anthropic /v1/messages request is chained
// through the OpenAI chat dialect into the codex responses wire, and the
// reply is chained back. The anthropic dialect translation itself lives in
// the claude package (it owns that dialect); this file only wires the two
// hops together so the pool can route /v1/messages traffic to codex
// accounts when no claude account is available.

// translateMessagesRequest: anthropic messages → openai chat → codex
// responses.
func translateMessagesRequest(model string, anthropicBody []byte) ([]byte, error) {
	chatBody, err := claude.MessagesToChatRequest(model, anthropicBody)
	if err != nil {
		return nil, err
	}
	return translateChatRequest(model, chatBody)
}

// chatCompletionDoc folds the aggregate into a chat.completion document.
// Shared by the plain chat face and the anthropic face (which retranslates
// it downstream).
func chatCompletionDoc(agg *chatAggregate) (map[string]any, error) {
	out := map[string]any{
		"id":      agg.id,
		"object":  "chat.completion",
		"created": agg.created,
		"model":   agg.model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       agg.aggregatedMessage(),
			"finish_reason": agg.finishReason(),
		}},
	}
	if agg.usage != nil {
		out["usage"] = agg.usage
	}
	return out, nil
}

// messagesJSON builds the non-stream anthropic messages reply from a folded
// codex stream: chat completion → anthropic message.
func messagesJSON(agg *chatAggregate, model string) (*provider.Response, error) {
	doc, err := chatCompletionDoc(agg)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	translated, err := claude.ChatCompletionToMessages(body, model)
	if err != nil {
		return nil, fmt.Errorf("codex: messages face: %w", err)
	}
	return &provider.Response{
		StatusCode:  http.StatusOK,
		ContentType: "application/json",
		Body:        io.NopCloser(bytes.NewReader(translated)),
	}, nil
}

// streamMessages reads a codex SSE stream and writes the anthropic messages
// SSE stream: codex events → chat chunks (existing streamChat) →
// anthropic events (claude.StreamChatToMessages), piped.
func streamMessages(src io.Reader, dst io.Writer, model string) error {
	pr, pw := io.Pipe()
	copyErr := make(chan error, 1)
	go func() {
		err := streamChat(src, pw, model)
		pw.CloseWithError(err) // nil error → clean EOF for the reader
		copyErr <- err
	}()
	translateErr := claude.StreamChatToMessages(pr, dst, model)
	pr.Close()
	if err := <-copyErr; err != nil {
		return err
	}
	return translateErr
}
