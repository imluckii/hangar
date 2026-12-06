package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

type t3Model struct {
	ID string `json:"id"`
	opencodeModel
}

type opencodeModel struct {
	Name        string                      `json:"name"`
	Limit       *opencodeLimit              `json:"limit,omitempty"`
	Cost        *opencodeCost               `json:"cost,omitempty"`
	ToolCall    *bool                       `json:"tool_call,omitempty"`
	Temperature *bool                       `json:"temperature,omitempty"`
	Reasoning   *bool                       `json:"reasoning,omitempty"`
	Variants    *map[string]opencodeVariant `json:"variants,omitempty"`
}

type opencodeLimit struct {
	Context *int64 `json:"context,omitempty"`
	Output  *int64 `json:"output,omitempty"`
}

type opencodeCost struct {
	Input     *json.Number `json:"input,omitempty"`
	Output    *json.Number `json:"output,omitempty"`
	CacheRead *json.Number `json:"cache_read,omitempty"`
}

type opencodeVariant struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

// deriveOpencodeModel projects one catalog entry into the static model map.
// gateCapabilities is set for a custom provider whose Responses face is the
// legacy chat translation: that path refuses tools, structured output and
// reasoning controls, so the metadata must not advertise them even when the
// upstream's own catalog does. The native Chat face keeps working; only the
// advertised capability set changes.
func deriveOpencodeModel(model provider.Model, modelsDevBacked, gateCapabilities bool) (opencodeModel, bool) {
	var raw struct {
		Name  string          `json:"name"`
		Type  json.RawMessage `json:"type"`
		Limit *opencodeLimit  `json:"limit"`
		Cost  struct {
			Text struct {
				Input struct {
					Price *json.Number `json:"price"`
					Cache struct {
						Read *json.Number `json:"read"`
					} `json:"cache"`
				} `json:"input"`
				Output struct {
					Price *json.Number `json:"price"`
				} `json:"output"`
			} `json:"text"`
		} `json:"cost"`
		Capabilities *struct {
			Tools struct {
				Supported *bool `json:"supported"`
			} `json:"tools"`
			Temperature *bool `json:"temperature"`
			Reasoning   struct {
				Supported *bool    `json:"supported"`
				Effort    []string `json:"effort"`
			} `json:"reasoning"`
		} `json:"capabilities"`
	}
	if len(model.Raw) != 0 && json.Unmarshal(model.Raw, &raw) != nil {
		return opencodeModel{}, false
	}
	if raw.Type != nil {
		var kind string
		if err := json.Unmarshal(raw.Type, &kind); err != nil || kind != "chat" {
			return opencodeModel{}, false
		}
	}
	out := opencodeModel{Name: raw.Name, Limit: raw.Limit}
	if out.Name == "" {
		out.Name = model.ID
	}
	cost := opencodeCost{
		Input: raw.Cost.Text.Input.Price, Output: raw.Cost.Text.Output.Price,
		CacheRead: raw.Cost.Text.Input.Cache.Read,
	}
	if cost != (opencodeCost{}) {
		out.Cost = &cost
	}
	caps := raw.Capabilities
	if caps == nil {
		// Omission lets OpenCode inherit the models.dev variants by model ID.
		// Other blocks use an empty map to suppress generic effort levels.
		if gateCapabilities {
			out.ToolCall, out.Reasoning = ptr(false), ptr(false)
			out.Variants = &map[string]opencodeVariant{}
		} else if !modelsDevBacked {
			out.Variants = &map[string]opencodeVariant{}
		}
		return out, true
	}
	out.ToolCall = caps.Tools.Supported
	out.Temperature = caps.Temperature
	out.Reasoning = caps.Reasoning.Supported
	if out.Reasoning != nil && *out.Reasoning {
		variants := make(map[string]opencodeVariant, len(caps.Reasoning.Effort))
		for _, effort := range caps.Reasoning.Effort {
			variants[effort] = opencodeVariant{ReasoningEffort: effort}
		}
		out.Variants = &variants
	}
	if gateCapabilities {
		out.ToolCall, out.Reasoning = ptr(false), ptr(false)
		out.Variants = &map[string]opencodeVariant{}
	}
	return out, true
}

// responsesChatPassthru reports whether the provider serves Responses only by
// translating it to Chat. Such a definition refuses tools, structured output
// and reasoning controls on that face, so advertisements must match.
func responsesChatPassthru(cfg *config.Config, providerName string) bool {
	if cfg == nil {
		return false
	}
	definition, ok := cfg.EffectiveCustomProviders()[providerName]
	return ok && definition.ResponsesCompat == config.ResponsesCompatChatPassthru
}

func (s *Server) t3VisibleModels(cfg *config.Config, catalog providerListing, visibility modelVisibility, modelsDevBacked bool) []t3Model {
	out := make([]t3Model, 0, len(catalog.models))
	seen := make(map[string]bool, len(catalog.models))
	for _, m := range catalog.models {
		if m.ID == "" || seen[m.ID] || visibility.rowHidden(catalog.provider, m.ID) {
			continue
		}
		model, ok := deriveOpencodeModel(m, modelsDevBacked, responsesChatPassthru(cfg, catalog.provider))
		if !ok {
			continue
		}
		// The same context precedence the listing and the admin rows use:
		// a pin, custom per-model pin or learned window wins, and a catalog
		// that publishes no limit still gets one.
		if window := s.contextWindowFor(cfg, catalog.provider, m.ID, 0); window > 0 {
			model = withOpencodeContext(model, window)
		}
		out = append(out, t3Model{ID: m.ID, opencodeModel: model})
		seen[m.ID] = true
	}
	slices.SortFunc(out, func(a, b t3Model) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// withOpencodeContext sets the model's own OpenCode context limit from a
// resolved window, keeping any native output limit. An entry the catalog
// already sizes is left alone.
func withOpencodeContext(model opencodeModel, window int64) opencodeModel {
	if window <= 0 {
		return model
	}
	if model.Limit != nil && model.Limit.Context != nil && *model.Limit.Context > 0 {
		return model
	}
	limit := opencodeLimit{}
	if model.Limit != nil {
		limit = *model.Limit
	}
	limit.Context = &window
	model.Limit = &limit
	return model
}

func (s *Server) queueOpencodeSync(reason string) {
	select {
	case s.opencodeWake <- reason:
	default:
	}
}

func (s *Server) watchOpencodeCatalog(ctx context.Context) {
	s.syncOpencodeModels(ctx, "startup")
	// Cache updates wake the worker immediately. Refresh on the same cadence
	// as the cache TTL so idle machines also pick up upstream additions.
	tick := time.NewTicker(modelsCatalogTTL)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-s.opencodeWake:
			s.syncOpencodeModels(ctx, reason)
		case <-tick.C:
			s.syncOpencodeModels(ctx, "catalog refresh")
		}
	}
}

func (s *Server) syncOpencodeModels(ctx context.Context, reason string) {
	cfg := s.cfg.Current()
	path := cfg.T3.OpencodeConfig
	if path == "" {
		return
	}
	catalogs := s.fetchModelCatalogs(ctx, cfg, nil, func(name string) bool {
		return opencodeBlockFor(cfg, name) != ""
	})
	if ctx.Err() != nil || s.cfg.Current() != cfg {
		return
	}
	want := s.t3ModelPreferences(cfg, catalogs)["opencode"]
	raw, err := os.ReadFile(path)
	if err != nil {
		s.logger.Warn("opencode models sync skipped", "reason", reason, "path", path, "error", err)
		return
	}
	updated, changes, missing, err := editOpencodeModels(raw, want.Blocks)
	if err != nil {
		s.logger.Warn("opencode models sync skipped", "reason", reason, "path", path, "error", err)
		return
	}
	for _, block := range missing {
		s.logger.Info("opencode models sync skipped: provider block missing", "reason", reason, "block", block)
	}
	if bytes.Equal(raw, updated) || ctx.Err() != nil || s.cfg.Current() != cfg {
		return
	}
	if err := t3WriteAtomic(path, updated); err != nil {
		s.logger.Warn("opencode models sync failed", "reason", reason, "path", path, "error", err)
		return
	}
	for _, change := range changes {
		s.logger.Info("opencode models synced", "reason", reason, "block", change.block, "added", change.added, "removed", change.removed)
	}
}

type opencodeModelChange struct {
	block          string
	added, removed []string
}

func editOpencodeModels(raw []byte, blocks []t3Block) ([]byte, []opencodeModelChange, []string, error) {
	doc, err := parseJSONC(raw)
	if err != nil {
		return nil, nil, nil, err
	}
	var changes []opencodeModelChange
	var missing []string
	for _, want := range blocks {
		name := strings.TrimSuffix(want.Prefix, "/")
		block := doc.field("provider").field(name)
		if block == nil {
			missing = append(missing, name)
			continue
		}
		if want.CatalogUnavailable || block.kind != '{' {
			continue
		}
		models := block.field("models")
		if models != nil && models.kind != '{' {
			// A malformed models value belongs to the operator.
			continue
		}
		change := opencodeModelChange{block: name, added: []string{}, removed: []string{}}
		hidden := make(map[string]bool, len(want.Hidden))
		for _, id := range want.Hidden {
			hidden[id] = true
		}
		add := make(map[string]opencodeModel)
		for _, m := range want.Models {
			if !hidden[m.ID] && models.field(m.ID) == nil {
				add[m.ID] = m.opencodeModel
				change.added = append(change.added, m.ID)
			}
		}
		var cuts []jsoncEdit
		if models != nil {
			remove := make(map[string]bool)
			for _, m := range models.members {
				if hidden[m.key] && m.value.kind == '{' && m.value.field("status") == nil && m.value.field("disabled") == nil {
					remove[m.key] = true
					change.removed = append(change.removed, m.key)
				}
			}
			cuts = models.remove(raw, remove)
		}
		if len(cuts) == 0 && len(add) == 0 {
			continue
		}
		if len(cuts) > 0 {
			raw = applyJSONCEdits(raw, cuts)
			doc, err = parseJSONC(raw)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("pruning %s: %w", name, err)
			}
			block = doc.field("provider").field(name)
			models = block.field("models")
		}
		if len(add) > 0 {
			target, fields := models, any(add)
			if models == nil {
				target, fields = block, map[string]any{"models": add}
			}
			edits, err := target.insert(raw, fields)
			if err != nil {
				return nil, nil, nil, err
			}
			raw = applyJSONCEdits(raw, edits)
			doc, err = parseJSONC(raw)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("adding to %s: %w", name, err)
			}
		}
		slices.Sort(change.added)
		slices.Sort(change.removed)
		changes = append(changes, change)
	}
	return raw, changes, missing, nil
}
