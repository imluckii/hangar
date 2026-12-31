package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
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
		Name  string         `json:"name"`
		Limit *opencodeLimit `json:"limit"`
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
	// Only a chat row is ever offered to a picker; the admin projection
	// reads the same kind.
	if catalogKind(model.Raw) != modelKindChat {
		return opencodeModel{}, false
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
	if caps != nil {
		out.ToolCall, out.Temperature = caps.Tools.Supported, caps.Temperature
	}
	if gateCapabilities {
		out.ToolCall, out.Reasoning = ptr(false), ptr(false)
		out.Variants = &map[string]opencodeVariant{}
		return out, true
	}
	// Reasoning variants come from the entry itself in whichever dialect it
	// publishes them. Only an entry that says nothing about reasoning may
	// let OpenCode inherit the models.dev variants by model ID (a
	// models.dev-backed block); for such an entry models.dev carries the row.
	// An OpenRouter-style entry (Neon AI Gateway) states its efforts under
	// reasoning.supported_efforts / reasoning_options with no capabilities
	// block at all, and models.dev has no row for its ids, so inheriting
	// there would leave OpenCode's generic efforts in place of the real ones.
	facts := catalogReasoning(model.Raw)
	switch {
	case facts.Stated:
		on := facts.Supported != nil && *facts.Supported || len(facts.Efforts) > 0
		out.Reasoning = ptr(on)
		if on {
			variants := make(map[string]opencodeVariant, len(facts.Efforts))
			for _, effort := range facts.Efforts {
				variants[effort] = opencodeVariant{ReasoningEffort: effort}
			}
			out.Variants = &variants
		}
	case caps == nil && !modelsDevBacked:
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
	definition, ok := cfg.EffectiveCustomProvider(providerName)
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
		// a pin, custom per-model pin or learned window wins, then the
		// figure the catalog itself publishes under any of its names; a
		// catalog that publishes no window still gets one when any of
		// those knows it.
		if window := s.contextWindowFor(cfg, catalog.provider, m.ID, nativeContextWindow(m.Raw)); window > 0 {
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

// pickerSync is what the picker syncs remember between runs: the outcome of
// the last relay-block attempt per block, the t3 mirror's last write and
// the unmanaged hides it last logged. The worker writes it and the admin API
// reads it. It lives on the Server, in memory only, and starts clean on
// every restart.
type pickerSync struct {
	mu       sync.Mutex
	blocks   map[string]blockSyncRecord
	t3Hidden map[string]int
	t3Write  time.Time
	warned   map[string]bool
}

// blockSyncRecord is the last relay-block attempt's outcome for one block.
type blockSyncRecord struct {
	status      string
	cause       string
	lastAttempt time.Time
	lastWrite   time.Time
}

func (s *Server) pickerSync() *pickerSync {
	s.pickerStateOnce.Do(func() { s.pickerState = &pickerSync{} })
	return s.pickerState
}

// recordBlock stores one block's outcome; an attempt without a write keeps
// the previous write time.
func (p *pickerSync) recordBlock(block string, rec blockSyncRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.blocks == nil {
		p.blocks = map[string]blockSyncRecord{}
	}
	if rec.lastWrite.IsZero() {
		rec.lastWrite = p.blocks[block].lastWrite
	}
	p.blocks[block] = rec
}

func (p *pickerSync) blockRecords() map[string]blockSyncRecord {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]blockSyncRecord, len(p.blocks))
	for block, rec := range p.blocks {
		out[block] = rec
	}
	return out
}

// recordT3Hidden remembers how many slugs the opencode mirror hides outside
// hangar's blocks, per block, and returns the blocks whose count changed
// since the last sync and is not zero: the ones to log.
func (p *pickerSync) recordT3Hidden(next []string, want t3InstancePreferences) map[string]int {
	counts := map[string]int{}
	for _, slug := range next {
		if _, fronted := want.blockFor(slug); fronted {
			continue
		}
		if prefix := strings.TrimSuffix(prefixOf(slug), "/"); prefix != "" {
			counts[prefix]++
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var changed map[string]int
	for block, n := range counts {
		if n > 0 && n != p.t3Hidden[block] {
			if changed == nil {
				changed = map[string]int{}
			}
			changed[block] = n
		}
	}
	p.t3Hidden = counts
	return changed
}

func (p *pickerSync) recordT3Write(at time.Time) {
	p.mu.Lock()
	p.t3Write = at
	p.mu.Unlock()
}

func (p *pickerSync) t3Written() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.t3Write
}

// warnOnce reports whether the provider is named for the first time.
func (p *pickerSync) warnOnce(provider string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.warned == nil {
		p.warned = map[string]bool{}
	}
	if p.warned[provider] {
		return false
	}
	p.warned[provider] = true
	return true
}

func (s *Server) queueOpencodeSync(reason string) {
	select {
	case s.opencodeWake <- reason:
	default:
	}
}

// opencodeRetryDelays is the backoff a sync retried on behalf of an edit
// waits between attempts while a block's catalog is stale: 5, 15, then 30
// seconds. Three retries per edit; after that the catalog cadence (the
// modelsCatalogTTL tick) keeps trying.
var opencodeRetryDelays = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}

func (s *Server) watchOpencodeCatalog(ctx context.Context) {
	// Cache updates wake the worker immediately. Refresh on the same cadence
	// as the cache TTL so idle machines also pick up upstream additions; a
	// block skipped on that tick waits for the next one, which is its own
	// retry.
	tick := time.NewTicker(modelsCatalogTTL)
	defer tick.Stop()
	var retry *time.Timer
	var retryC <-chan time.Time
	stopRetry := func() {
		if retry != nil {
			retry.Stop()
			retry, retryC = nil, nil
		}
	}
	defer stopRetry()
	step := 0
	// Boot is an edit like any other: whatever is out of step after a
	// restart is retried on the backoff, not left for the first tick.
	if s.syncOpencodeModels(ctx, "startup") {
		retry, retryC = s.scheduleOpencodeRetry(step)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-s.opencodeWake:
			// Every new edit starts its own bounded retry sequence.
			stopRetry()
			step = 0
			if s.syncOpencodeModels(ctx, reason) {
				retry, retryC = s.scheduleOpencodeRetry(step)
			}
		case <-tick.C:
			if !s.syncOpencodeModels(ctx, "catalog refresh") {
				stopRetry() // the cadence caught up; the edit's retries are spent
			}
		case <-retryC:
			retry, retryC = nil, nil
			step++
			if s.syncOpencodeModels(ctx, "retry") && step < len(opencodeRetryDelays) {
				retry, retryC = s.scheduleOpencodeRetry(step)
			}
		}
	}
}

// scheduleOpencodeRetry arms the next retry of the sequence.
func (s *Server) scheduleOpencodeRetry(step int) (*time.Timer, <-chan time.Time) {
	delay := opencodeRetryDelays[step]
	s.logger.Info("opencode models sync retry scheduled", "in", delay.String())
	retry := time.NewTimer(delay)
	return retry, retry.C
}

// syncOpencodeModels reconciles hangar's blocks in the OpenCode config with
// the panel: every visible chat row present and sized, every hidden row
// gone, and every entry the catalog no longer serves removed (or marked
// deprecated under a models.dev-backed block). A block whose listing is not
// fresh is left as written and reported, never edited on last-good data. The
// return value says whether any block was left waiting for a fresh catalog.
func (s *Server) syncOpencodeModels(ctx context.Context, reason string) bool {
	cfg := s.cfg.Current()
	path := cfg.T3.OpencodeConfig
	if path == "" {
		return false
	}
	s.warnUnfrontedProviders(cfg)
	catalogs := s.fetchModelCatalogs(ctx, cfg, nil, func(name string) bool {
		return opencodeBlockFor(cfg, name) != ""
	})
	if ctx.Err() != nil || s.cfg.Current() != cfg {
		return false
	}
	want := s.t3ModelPreferences(cfg, catalogs)["opencode"]
	raw, err := os.ReadFile(path)
	if err != nil {
		s.logger.Warn("opencode models sync skipped", "reason", reason, "path", path, "error", err)
		return false
	}
	updated, results, err := editOpencodeModels(raw, want.Blocks)
	if err != nil {
		s.logger.Warn("opencode models sync skipped", "reason", reason, "path", path, "error", err)
		return false
	}
	now := time.Now()
	state := s.pickerSync()
	deferred := false
	for _, res := range results {
		switch res.status {
		case opencodeMissingBlock:
			s.logger.Info("opencode models sync skipped: provider block missing",
				"reason", reason, "block", res.block, "cause", res.cause)
		case opencodePendingCatalog, opencodeCatalogStale:
			// Said out loud, with its cause: a silent skip here is how the
			// picker and the panel drifted apart with nothing to see.
			deferred = true
			s.logger.Info("opencode models sync deferred",
				"reason", reason, "block", res.block, "cause", "catalog_stale",
				"pending", res.status == opencodePendingCatalog)
		}
		state.recordBlock(res.block, blockSyncRecord{status: res.status, cause: res.cause, lastAttempt: now})
	}
	if bytes.Equal(raw, updated) || ctx.Err() != nil || s.cfg.Current() != cfg {
		return deferred
	}
	if err := t3WriteAtomic(path, updated); err != nil {
		s.logger.Warn("opencode models sync failed", "reason", reason, "path", path, "error", err)
		return deferred
	}
	for _, res := range results {
		if !res.changed() {
			continue
		}
		attrs := []any{
			"reason", reason, "block", res.block, "added", idsOrEmpty(res.added), "removed", idsOrEmpty(res.removed),
		}
		if len(res.notInCatalog) > 0 {
			attrs = append(attrs, "removed_not_in_catalog", res.notInCatalog)
		}
		if len(res.deprecated) > 0 {
			attrs = append(attrs, "deprecated", res.deprecated)
		}
		if len(res.sized) > 0 {
			attrs = append(attrs, "sized", res.sized)
		}
		if len(res.efforts) > 0 {
			attrs = append(attrs, "efforts", res.efforts)
		}
		s.logger.Info("opencode models synced", attrs...)
		state.recordBlock(res.block, blockSyncRecord{status: res.status, cause: res.cause, lastAttempt: now, lastWrite: now})
	}
	return deferred
}

func idsOrEmpty(ids []string) []string {
	if ids == nil {
		return []string{}
	}
	return ids
}

// warnUnfrontedProviders names, once each, the custom providers that have
// enabled accounts but no OpenCode block mapping while a relay config is
// set: their rows can never reach the OpenCode picker until
// t3.opencode_blocks names the block.
func (s *Server) warnUnfrontedProviders(cfg *config.Config) {
	enabled := map[string]bool{}
	for _, a := range cfg.EnabledAccounts() {
		enabled[a.Provider] = true
	}
	var ids []string
	for id := range cfg.EffectiveCustomProviders() {
		if enabled[id] && opencodeBlockFor(cfg, id) == "" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		if s.pickerSync().warnOnce(id) {
			s.logger.Warn("relay block not fronted; set t3.opencode_blocks."+id, "provider", id)
		}
	}
}

// The sync states the admin API projects for one relay block.
const (
	opencodeSynced         = "synced"
	opencodePendingCatalog = "pending_catalog" // edits wait for a fresh catalog
	opencodeCatalogStale   = "catalog_stale"   // skipped on a stale catalog, nothing known to wait for
	opencodeMissingBlock   = "missing_block"   // absent or malformed in the OpenCode config
)

// opencodeBlockEdit is what one sync attempt did, or could not do, to one
// hangar-fronted block.
type opencodeBlockEdit struct {
	block string
	// status is one of the opencode* states above.
	status string
	// cause says why a block was skipped, when it was.
	cause string
	// Lists of ids: rows added, hidden entries removed, stray entries
	// removed as unknown to the catalog, strays marked deprecated,
	// existing entries whose limit was written, and existing entries whose
	// stated reasoning efforts were written. strays lists every stray
	// found, whatever the block's outcome for it.
	added, removed, notInCatalog, deprecated, sized, efforts, strays []string
}

// changed reports whether this attempt wrote to the block. A deferred
// block lists the edits it is waiting to make; it made none.
func (e *opencodeBlockEdit) changed() bool {
	return e.status == opencodeSynced && len(e.added)+len(e.removed)+len(e.notInCatalog)+len(e.deprecated)+len(e.sized)+len(e.efforts) > 0
}

// plainRelayEntry reports whether hangar may edit the entry: an object
// carrying neither a status nor a disabled marker. Those markers are the
// operator's curation (often hiding a models.dev model), so such an entry
// is never removed, deprecated or resized.
func plainRelayEntry(entry *jsoncValue) bool {
	return entry != nil && entry.kind == '{' && entry.field("status") == nil && entry.field("disabled") == nil
}

// limitEdits brings an entry's limit up to the one hangar resolved for its
// row: context always, output when the row publishes one. A limit the entry
// carries under another name, or an output it alone publishes, stays.
func limitEdits(raw []byte, entry *jsoncValue, want *opencodeLimit) ([]jsoncEdit, error) {
	limit := entry.field("limit")
	if limit == nil {
		return entry.insert(raw, map[string]any{"limit": want})
	}
	wanted := map[string]int64{"context": *want.Context}
	if want.Output != nil {
		wanted["output"] = *want.Output
	}
	var edits []jsoncEdit
	missing := map[string]any{}
	for _, key := range []string{"context", "output"} {
		n, ok := wanted[key]
		if !ok {
			continue
		}
		field := limit.field(key)
		if field == nil {
			missing[key] = n
			continue
		}
		var current int64
		if json.Unmarshal(raw[field.start:field.end], &current) == nil && current == n {
			continue
		}
		edits = append(edits, jsoncEdit{start: field.start, end: field.end, text: []byte(strconv.FormatInt(n, 10))})
	}
	if len(missing) > 0 {
		// One insert for every missing field keeps the object's commas right.
		insert, err := limit.insert(raw, missing)
		if err != nil {
			return nil, err
		}
		edits = append(edits, insert...)
	}
	return edits, nil
}

// reasoningEdits brings a plain entry's reasoning metadata up to what its
// catalog row states: the reasoning flag, and one variant per published
// effort. Only a row that states its efforts is managed here; a row that
// says nothing leaves the entry to the models.dev inheritance (or to the
// operator). The operator's additions survive: a variant under a name the
// catalog does not list stays whole, and a listed variant keeps its extra
// fields, only its reasoningEffort is ensured. An entry that already
// matches yields no edit.
func reasoningEdits(raw []byte, entry *jsoncValue, want opencodeModel) ([]jsoncEdit, error) {
	if want.Reasoning == nil {
		return nil, nil
	}
	var edits []jsoncEdit
	// Fields the entry lacks are added in one insert, so the object's
	// commas stay right; fields it carries are corrected in place.
	added := map[string]any{}
	if field := entry.field("reasoning"); field == nil {
		added["reasoning"] = *want.Reasoning
	} else {
		var current bool
		if json.Unmarshal(raw[field.start:field.end], &current) != nil || current != *want.Reasoning {
			edits = append(edits, jsoncEdit{start: field.start, end: field.end, text: []byte(strconv.FormatBool(*want.Reasoning))})
		}
	}
	if want.Variants == nil || len(*want.Variants) == 0 {
		if len(added) > 0 {
			insert, err := entry.insert(raw, added)
			if err != nil {
				return nil, err
			}
			edits = append(edits, insert...)
		}
		return edits, nil
	}
	wanted := *want.Variants
	variants := entry.field("variants")
	if variants == nil {
		added["variants"] = wanted
		insert, err := entry.insert(raw, added)
		if err != nil {
			return nil, err
		}
		return append(edits, insert...), nil
	}
	if len(added) > 0 {
		insert, err := entry.insert(raw, added)
		if err != nil {
			return nil, err
		}
		edits = append(edits, insert...)
	}
	if variants.kind != '{' {
		return edits, nil // a non-object variants value belongs to the operator
	}
	keys := make([]string, 0, len(wanted))
	for effort := range wanted {
		keys = append(keys, effort)
	}
	slices.Sort(keys)
	missing := map[string]any{}
	for _, effort := range keys {
		field := variants.field(effort)
		if field == nil {
			missing[effort] = wanted[effort]
			continue
		}
		if field.kind != '{' {
			continue // a non-object variant belongs to the operator
		}
		current := field.field("reasoningEffort")
		if current == nil {
			insert, err := field.insert(raw, map[string]any{"reasoningEffort": effort})
			if err != nil {
				return nil, err
			}
			edits = append(edits, insert...)
			continue
		}
		var value string
		if json.Unmarshal(raw[current.start:current.end], &value) != nil || value != effort {
			text, err := json.Marshal(effort)
			if err != nil {
				return nil, err
			}
			edits = append(edits, jsoncEdit{start: current.start, end: current.end, text: text})
		}
	}
	if len(missing) > 0 {
		// One insert for every missing variant keeps the object's commas right.
		insert, err := variants.insert(raw, missing)
		if err != nil {
			return nil, err
		}
		edits = append(edits, insert...)
	}
	return edits, nil
}

// editOpencodeModels brings each hangar-fronted block in line with want:
// adds every visible chat row missing from it, removes the hidden rows and
// the entries the fresh catalog no longer serves, marks the latter
// deprecated under a models.dev-backed block instead, gives an entry
// with no context limit the window hangar resolved for its row, and states
// on an existing entry the reasoning efforts its catalog row publishes.
// Existing bytes, other blocks and marked entries are never touched. A
// block whose listing is not fresh is reported and skipped.
func editOpencodeModels(raw []byte, blocks []t3Block) ([]byte, []opencodeBlockEdit, error) {
	doc, err := parseJSONC(raw)
	if err != nil {
		return nil, nil, err
	}
	var results []opencodeBlockEdit
	reparse := func(what, name string) (*jsoncValue, *jsoncValue, error) {
		doc, err = parseJSONC(raw)
		if err != nil {
			return nil, nil, fmt.Errorf("%s %s: %w", what, name, err)
		}
		block := doc.field("provider").field(name)
		return block, block.field("models"), nil
	}
	for _, want := range blocks {
		name := strings.TrimSuffix(want.Prefix, "/")
		results = append(results, opencodeBlockEdit{block: name, status: opencodeSynced})
		res := &results[len(results)-1]
		block := doc.field("provider").field(name)
		if block == nil || block.kind != '{' {
			res.status, res.cause = opencodeMissingBlock, "absent from the opencode config"
			if block != nil {
				res.cause = "not an object in the opencode config"
			}
			continue
		}
		models := block.field("models")
		if models != nil && models.kind != '{' {
			// A malformed models value belongs to the operator.
			res.status, res.cause = opencodeMissingBlock, "models is not an object"
			continue
		}
		hidden := make(map[string]bool, len(want.Hidden))
		for _, id := range want.Hidden {
			hidden[id] = true
		}
		add := make(map[string]opencodeModel)
		var toAdd []string
		for _, m := range want.Models {
			if !hidden[m.ID] && models.field(m.ID) == nil {
				add[m.ID] = m.opencodeModel
				toAdd = append(toAdd, m.ID)
			}
		}
		var hiddenPlain []string
		if models != nil {
			for _, m := range models.members {
				if hidden[m.key] && plainRelayEntry(m.value) {
					hiddenPlain = append(hiddenPlain, m.key)
				}
			}
		}
		if want.CatalogUnavailable || len(want.Catalog) == 0 {
			// Last-good rows may be displayed; they cannot authorize an
			// edit to the static model map, and neither can a listing with
			// no ids (or a payload from a hangar that carries none). The
			// edits the block would need are what "pending" means.
			res.status = opencodeCatalogStale
			if len(toAdd) > 0 || len(hiddenPlain) > 0 {
				res.status, res.added, res.removed = opencodePendingCatalog, toAdd, hiddenPlain
				slices.Sort(res.added)
			}
			continue
		}

		// A stray is a plain entry that is neither in the fresh catalog nor
		// hidden: a hand-placed row, or one the upstream rotated out. It is
		// advertised but cannot be routed.
		inCatalog := make(map[string]bool, len(want.Catalog))
		for _, id := range want.Catalog {
			inCatalog[id] = true
		}
		remove := make(map[string]bool, len(hiddenPlain))
		res.added = toAdd
		for _, id := range hiddenPlain {
			remove[id] = true
			res.removed = append(res.removed, id)
		}
		// A listing that is one account's view among several cannot say a
		// model is gone (another account may still serve it): no entry is
		// judged a stray on it.
		if models != nil && !want.CatalogPartial {
			for _, m := range models.members {
				if inCatalog[m.key] || hidden[m.key] || !plainRelayEntry(m.value) {
					continue
				}
				res.strays = append(res.strays, m.key)
				if want.ModelsDevBacked {
					continue // deprecated in place below: deleting would un-hide the models.dev model
				}
				remove[m.key] = true
				res.notInCatalog = append(res.notInCatalog, m.key)
			}
		}
		if len(remove) > 0 {
			raw = applyJSONCEdits(raw, models.remove(raw, remove))
			if block, models, err = reparse("pruning", name); err != nil {
				return nil, nil, err
			}
		}
		if len(res.strays) > 0 && want.ModelsDevBacked {
			var edits []jsoncEdit
			for _, id := range res.strays {
				insert, err := models.field(id).insert(raw, map[string]any{"status": "deprecated"})
				if err != nil {
					return nil, nil, fmt.Errorf("deprecating %s/%s: %w", name, id, err)
				}
				edits = append(edits, insert...)
				res.deprecated = append(res.deprecated, id)
			}
			raw = applyJSONCEdits(raw, edits)
			if block, models, err = reparse("deprecating", name); err != nil {
				return nil, nil, err
			}
		}
		// The block's map is hangar's, so an entry's limit follows the
		// window hangar resolved for its row: an entry written before a
		// window was known gains one, and one that drifted from the catalog,
		// a pin or a learned window is brought back. A row with no known
		// window leaves its entry alone.
		var sizeEdits []jsoncEdit
		for _, m := range want.Models {
			entry := models.field(m.ID)
			if hidden[m.ID] || m.Limit == nil || m.Limit.Context == nil || !plainRelayEntry(entry) {
				continue
			}
			limit := entry.field("limit")
			if limit != nil && limit.kind != '{' {
				continue // a non-object limit belongs to the operator
			}
			insert, err := limitEdits(raw, entry, m.Limit)
			if err != nil {
				return nil, nil, fmt.Errorf("sizing %s/%s: %w", name, m.ID, err)
			}
			if len(insert) > 0 {
				sizeEdits = append(sizeEdits, insert...)
				res.sized = append(res.sized, m.ID)
			}
		}
		if len(sizeEdits) > 0 {
			raw = applyJSONCEdits(raw, sizeEdits)
			if block, models, err = reparse("sizing", name); err != nil {
				return nil, nil, err
			}
		}
		// The same ownership holds for the reasoning a row states: an entry
		// written before its catalog published efforts (or by an older sync)
		// gains them, and one that drifted from the catalog is brought back.
		// A row that states nothing is left to the models.dev inheritance.
		var effortEdits []jsoncEdit
		for _, m := range want.Models {
			entry := models.field(m.ID)
			if hidden[m.ID] || !plainRelayEntry(entry) {
				continue
			}
			insert, err := reasoningEdits(raw, entry, m.opencodeModel)
			if err != nil {
				return nil, nil, fmt.Errorf("stating efforts for %s/%s: %w", name, m.ID, err)
			}
			if len(insert) > 0 {
				effortEdits = append(effortEdits, insert...)
				res.efforts = append(res.efforts, m.ID)
			}
		}
		if len(effortEdits) > 0 {
			raw = applyJSONCEdits(raw, effortEdits)
			if block, models, err = reparse("stating efforts for", name); err != nil {
				return nil, nil, err
			}
		}
		if len(add) > 0 {
			target, fields := models, any(add)
			if models == nil {
				target, fields = block, map[string]any{"models": add}
			}
			edits, err := target.insert(raw, fields)
			if err != nil {
				return nil, nil, err
			}
			raw = applyJSONCEdits(raw, edits)
			if _, _, err = reparse("adding to", name); err != nil {
				return nil, nil, err
			}
		}
		slices.Sort(res.added)
		slices.Sort(res.removed)
		slices.Sort(res.notInCatalog)
		slices.Sort(res.deprecated)
		slices.Sort(res.sized)
		slices.Sort(res.strays)
	}
	return raw, results, nil
}

// pruneRelayStrays applies the block's stray outcome to the named entries
// only: removed under a plain block, marked deprecated under a
// models.dev-backed one. The caller has already established they are
// strays; an entry that is not a plain object is left alone.
func pruneRelayStrays(raw []byte, name string, ids []string, modelsDevBacked bool) ([]byte, []string, error) {
	doc, err := parseJSONC(raw)
	if err != nil {
		return nil, nil, err
	}
	block := doc.field("provider").field(name)
	models := block.field("models")
	if block == nil || block.kind != '{' || models == nil || models.kind != '{' {
		return nil, nil, fmt.Errorf("provider block %s has no model map", name)
	}
	remove := make(map[string]bool, len(ids))
	var edits []jsoncEdit
	var pruned []string
	for _, id := range ids {
		entry := models.field(id)
		if !plainRelayEntry(entry) {
			continue
		}
		if !modelsDevBacked {
			remove[id] = true
			pruned = append(pruned, id)
			continue
		}
		insert, err := entry.insert(raw, map[string]any{"status": "deprecated"})
		if err != nil {
			return nil, nil, fmt.Errorf("deprecating %s/%s: %w", name, id, err)
		}
		edits = append(edits, insert...)
		pruned = append(pruned, id)
	}
	if len(remove) > 0 {
		edits = append(edits, models.remove(raw, remove)...)
	}
	if len(edits) == 0 {
		return raw, pruned, nil
	}
	return applyJSONCEdits(raw, edits), pruned, nil
}
