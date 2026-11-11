package provider

import (
	"net/http"
	"reflect"
	"testing"
)

func TestRelayHeadersPreserveVendorValuesAndExcludeConnectionFields(t *testing.T) {
	source := http.Header{"Connection": {"keep-alive, X-Private-Hop"}, "X-Private-Hop": {"secret"}, "Retry-After": {"60"}, "X-Request-Id": {"native-request"}, "X-Oai-Request-Id": {"native-oai"}, "X-Model-Version": {"version-2"}, "X-Watermark": {"watermark"}, "X-Codex-Active-Limit": {"premium"}, "X-Premium-Primary-Used-Percent": {"100"}, "X-Vendor-Future": {"first", "second"}, "Content-Length": {"20"}}
	out := http.Header{}
	CopyHeaders(out, source)
	for _, name := range []string{"Connection", "X-Private-Hop", "Content-Length"} {
		if out.Get(name) != "" {
			t.Errorf("hop header leaked: %s", name)
		}
	}
	for _, name := range []string{"Retry-After", "X-Request-Id", "X-Oai-Request-Id", "X-Model-Version", "X-Watermark", "X-Codex-Active-Limit", "X-Premium-Primary-Used-Percent", "X-Vendor-Future"} {
		if !reflect.DeepEqual(out.Values(name), source.Values(name)) {
			t.Errorf("vendor header changed: %s", name)
		}
	}
	out.Set("X-Request-Id", "changed")
	if source.Get("X-Request-Id") != "native-request" {
		t.Fatal("relay mutated source header")
	}
}

func TestRequestRelayReplacesGatewayIdentity(t *testing.T) {
	source := http.Header{"Authorization": {"private-key"}, "X-Api-Key": {"private-key"}, "Cookie": {"private-cookie"}, "X-Hangar-Trust": {"private-trust"}, "Chatgpt-Account-Id": {"client-account"}, "Openai-Beta": {"client-beta"}, "Anthropic-Version": {"client-version"}, "Conversation-Id": {"conversation"}, "X-Codex-Routing-Hint": {"routing"}, "Sec-Websocket-Key": {"new-handshake-required"}}
	out := http.Header{}
	CopyRequestHeaders(out, source)
	for _, name := range []string{"Authorization", "X-Api-Key", "Cookie", "X-Hangar-Trust", "Chatgpt-Account-Id", "Sec-Websocket-Key"} {
		if out.Get(name) != "" {
			t.Errorf("gateway identity leaked: %s", name)
		}
	}
	for _, name := range []string{"Openai-Beta", "Anthropic-Version", "Conversation-Id", "X-Codex-Routing-Hint"} {
		if out.Get(name) != source.Get(name) {
			t.Errorf("protocol header lost: %s", name)
		}
	}
}
