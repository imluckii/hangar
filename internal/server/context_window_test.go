package server_test

import (
	"strings"
	"testing"

	"github.com/imluckii/hangar/internal/config"
)

// A catalog whose native /models publishes no context window gets one from
// the operator (models.context_windows) or from the provider's own
// "prompt too long" reply, published as context_length + context_window on
// the merged /v1/models entry and on the admin models projection. An entry
// that names its own window, and a row nobody taught, stay byte-for-byte.

func TestModelsContextWindowFromConfigPin(t *testing.T) {
	h := gatewayMode(t)
	h.cfgMgr.Edit(func(c *config.Config) {
		c.Models = &config.Models{ContextWindows: map[string]int64{"codex/gpt-5.5": 524288}}
	})
	_, body := getModels(t, h.srv.URL)
	for _, want := range []string{`"slug":"gpt-5.5",`, `"context_length":524288`, `"context_window":524288`} {
		if !strings.Contains(body, want) {
			t.Errorf("listing missing %s: %s", want, body)
		}
	}
	code, admin := doAuth(t, h.srv.URL, "GET", "/api/admin/models", "", gatewayTestSecret, "")
	if code != 200 || !strings.Contains(admin, `"context_window":524288`) {
		t.Errorf("admin projection missing the pinned window: %d %s", code, admin)
	}
	// A bare model id pins every provider serving it.
	h2 := gatewayMode(t)
	h2.cfgMgr.Edit(func(c *config.Config) {
		c.Models = &config.Models{ContextWindows: map[string]int64{"gpt-5.5": 262144}}
	})
	if _, body := getModels(t, h2.srv.URL); !strings.Contains(body, `"context_length":262144`) {
		t.Errorf("bare-id pin not applied: %s", body)
	}
}

func TestModelsContextWindowUntaughtRowIsNativeBytes(t *testing.T) {
	h := newHarness(t, nil)
	_, body := getModels(t, h.srv.URL)
	if strings.Contains(body, "context_window") || strings.Contains(body, "context_length") {
		t.Errorf("a row nobody taught gained a window: %s", body)
	}
	if !strings.Contains(body, `{"slug":"gpt-5.5","visibility":"list"}`) {
		t.Errorf("native entry rewritten: %s", body)
	}
}

func TestModelsContextWindowLearnedFromTooLongPrompt(t *testing.T) {
	h := newHarness(t, nil)
	h.fake.setBehavior("tok-main", behaveContextLength)
	if code, resp := h.postChat(t, "", "s1", chatBody); code != 400 {
		t.Fatalf("want the provider's 400 relayed, got %d %s", code, resp)
	}
	_, body := getModels(t, h.srv.URL)
	for _, want := range []string{`"slug":"gpt-5.5",`, `"context_length":524288`, `"context_window":524288`} {
		if !strings.Contains(body, want) {
			t.Errorf("learned window not published (missing %s): %s", want, body)
		}
	}

	// The operator pin outranks what the provider said.
	pinned := newHarness(t, func(c *config.Config) {
		c.Models = &config.Models{ContextWindows: map[string]int64{"codex/gpt-5.5": 262144}}
	})
	pinned.fake.setBehavior("tok-main", behaveContextLength)
	pinned.postChat(t, "", "s1", chatBody)
	_, body = getModels(t, pinned.srv.URL)
	if !strings.Contains(body, `"context_length":262144`) || strings.Contains(body, "524288") {
		t.Errorf("pin should win over the learned window: %s", body)
	}
}
