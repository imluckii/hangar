package codex

import (
	"bytes"
	"errors"
	"github.com/imluckii/hangar/internal/provider"
	"strings"
	"testing"
)

func TestInBandErrorsRetainStatusAndPayload(t *testing.T) {
	for _, payload := range []string{
		`{"type":"error","error":{"code":"usage_limit_reached","message":"quota reached"}}`,
		`{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded","message":"quota reached"}}}`,
	} {
		input := "data: " + payload + "\n\n"
		for name, run := range map[string]func() error{
			"chat":      func() error { return streamChat(strings.NewReader(input), &bytes.Buffer{}, "sample") },
			"responses": func() error { return streamResponses(strings.NewReader(input), &bytes.Buffer{}, "sample") },
			"messages":  func() error { return streamMessages(strings.NewReader(input), &bytes.Buffer{}, "sample") },
			"aggregate": func() error { _, err := aggregateChat(strings.NewReader(input), "sample"); return err },
		} {
			t.Run(name+payload, func(t *testing.T) {
				err := run()
				var status *provider.StatusError
				if !errors.As(err, &status) || status.Code != 429 || status.Body != payload {
					t.Fatalf("lost in-band error: %#v", err)
				}
			})
		}
	}
}
