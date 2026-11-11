package claude

import (
	"context"
	"strings"
)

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
