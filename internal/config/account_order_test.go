package config

import (
	"strings"
	"testing"
)

// routing.account_order names configured accounts, once each.
func TestValidateAccountOrder(t *testing.T) {
	cfg := &Config{}
	cfg.ApplyDefaults()
	cfg.Accounts = []Account{{ID: "a", Provider: "codex", Label: "A", AuthFile: "data/a.json"}, {ID: "b", Provider: "codex", Label: "B", AuthFile: "data/b.json"}}
	for _, order := range [][]string{nil, {}, {"a"}, {"b", "a"}} {
		cfg.Routing.AccountOrder = order
		if err := cfg.Validate(); err != nil {
			t.Errorf("account_order %v rejected: %v", order, err)
		}
	}
	for _, tc := range []struct {
		order []string
		want  string
	}{
		{[]string{"a", "ghost"}, `routing.account_order[1]: unknown account id "ghost"`},
		{[]string{"a", "a"}, `routing.account_order[1]: duplicate account id "a"`},
	} {
		cfg.Routing.AccountOrder = tc.order
		err := cfg.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("account_order %v: err = %v, want %q", tc.order, err, tc.want)
		}
	}
	// The round trip through YAML keeps the order and omits it when empty.
	cfg.Routing.AccountOrder = []string{"b", "a"}
	raw, err := Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(back.Routing.AccountOrder, ",") != "b,a" {
		t.Errorf("account_order after round trip = %v", back.Routing.AccountOrder)
	}
	cfg.Routing.AccountOrder = nil
	raw, _ = Marshal(cfg)
	if strings.Contains(string(raw), "account_order") {
		t.Errorf("empty account_order written to yaml:\n%s", raw)
	}
}
