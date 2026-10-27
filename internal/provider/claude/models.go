package claude

import (
	"context"
	"sort"
	"strings"
)

// modelEntry is one catalog entry in the static per-plan lists.
type modelEntry struct {
	ID              string
	DisplayName     string
	ContextWindow   int
	MaxOutputTokens int
}

// proModels is the catalog a Claude Pro subscription can reach.
var proModels = []modelEntry{
	{ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5", ContextWindow: 200000, MaxOutputTokens: 64000},
	{ID: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5", ContextWindow: 200000, MaxOutputTokens: 64000},
}

// maxModels is the catalog a Claude Max subscription adds on top of Pro.
var maxModels = append([]modelEntry{
	{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", ContextWindow: 1000000, MaxOutputTokens: 128000},
	{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6", ContextWindow: 200000, MaxOutputTokens: 64000},
	{ID: "claude-opus-5", DisplayName: "Claude Opus 5", ContextWindow: 1000000, MaxOutputTokens: 128000},
	{ID: "claude-sonnet-5", DisplayName: "Claude Sonnet 5", ContextWindow: 1000000, MaxOutputTokens: 128000},
	{ID: "claude-fable-5-1", DisplayName: "Claude Fable 5.1", ContextWindow: 1000000, MaxOutputTokens: 128000},
	{ID: "claude-opus-5-5", DisplayName: "Claude Opus 5.5", ContextWindow: 1000000, MaxOutputTokens: 128000},
	{ID: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5", ContextWindow: 1000000, MaxOutputTokens: 128000},
	{ID: "claude-haiku-5-5", DisplayName: "Claude Haiku 5.5", ContextWindow: 1000000, MaxOutputTokens: 128000},
}, proModels...)

// staticModels returns the full static catalog (Pro ∪ Max), sorted by id.
// The live per-account list (Models) is preferred; this is the fallback and
// the plan-inference source.
func staticModels() []modelEntry {
	out := append([]modelEntry(nil), maxModels...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// modelRawJSON renders one entry as an Anthropic-style /v1/models item.
func modelRawJSON(m modelEntry) []byte {
	return []byte(`{"id":"` + m.ID +
		`","type":"model","display_name":"` + m.DisplayName +
		`","context_window":` + itoa(m.ContextWindow) +
		`,"max_output_tokens":` + itoa(m.MaxOutputTokens) + `}`)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// planFromModels infers the subscription tier from a live model list:
// Pro plans top out at Sonnet/Haiku; Opus/Fable families need Max.
func planFromModels(ids []string) string {
	for _, id := range ids {
		l := strings.ToLower(id)
		if strings.Contains(l, "opus") || strings.Contains(l, "fable") {
			return "max"
		}
	}
	for _, id := range ids {
		if strings.HasPrefix(strings.ToLower(id), "claude-") {
			return "pro"
		}
	}
	return ""
}

// probePlan runs a cheap live model list to label the account's tier.
func (c *Client) probePlan(ctx context.Context, accessToken string) string {
	ids, err := c.liveModelIDs(ctx, accessToken)
	if err != nil {
		return ""
	}
	return planFromModels(ids)
}
