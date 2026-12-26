// models_admin.go serves the panel's model visibility surface: the
// catalog with per-row visibility and picker state, the state of every
// provider listing, what the picker syncs did, and the hidden-set writes
// that persist through the same atomic config write every admin mutation
// uses (hot reload applies it with no restart).
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
)

// The relay standing of one admin row.
const (
	relayInBlock          = "in_block"
	relayMissingFromBlock = "missing_from_block"
	relayNoBlock          = "no_block"
	relayNotSynced        = "not_synced"
	relayNotApplicable    = "not_applicable"
)

// modelVisibilityRow is one catalog row: the owning provider, the model
// id, whether hangar currently lists and serves it, and whether a picker
// can offer it. The provider metadata mirrors GET /api/admin/providers so
// the panel shows a custom provider's configured label and its real
// activation state.
type modelVisibilityRow struct {
	modelDetails
	Provider      string `json:"provider"`
	ProviderLabel string `json:"provider_label,omitempty"`
	ProviderKind  string `json:"provider_kind"`
	Activation    string `json:"activation"`
	ID            string `json:"id"`
	Visible       bool   `json:"visible"`
	// Kind is the catalog type: chat, embedding, decision or other. Only
	// a chat row is ever offered to a picker.
	Kind string `json:"kind"`
	// Pickable says the OpenCode picker could offer the row: a chat model
	// under a provider whose block the OpenCode config fronts.
	Pickable bool `json:"pickable"`
	// Relay is the row's standing in its block: in_block,
	// missing_from_block, no_block (no block in the OpenCode config fronts
	// the provider), not_synced (nothing is known yet: no sync has run for
	// the block since boot, or the config cannot be read) or
	// not_applicable (not a chat row).
	Relay string `json:"relay"`
	// CatalogStale marks a row served from a last-good listing.
	CatalogStale bool `json:"catalog_stale"`
}

// The state of one provider's listing.
const (
	catalogStateOK    = "ok"
	catalogStateStale = "stale"
	catalogStateError = "error"
	catalogStateNone  = "none"
)

// providerCatalogState says whether the provider's rows can be trusted:
// ok (read fresh), stale (the upstream failed and the last good listing is
// serving), error (no listing at all) or none (nothing was read: no enabled
// account, or the provider is not registered).
type providerCatalogState struct {
	Provider   string     `json:"provider"`
	State      string     `json:"state"`
	FetchedAt  *time.Time `json:"fetched_at"`
	AgeSeconds *int64     `json:"age_s"`
	ModelCount int        `json:"model_count"`
	Error      string     `json:"error,omitempty"`
}

// modelsState is the shared GET/PUT reply: every catalog row plus the
// hidden entries that no longer match any row, split by whether that can
// be verified. Those survive restarts (the upstream catalogs rotate), so
// the panel can surface and un-hide them instead of silently dropping them.
type modelsState struct {
	Models    []modelVisibilityRow   `json:"models"`
	Providers []providerCatalogState `json:"providers"`
	// UnknownHidden holds hidden entries whose provider listed fresh and
	// has no such row: the id is truly gone, and showing it is safe.
	UnknownHidden []string `json:"unknown_hidden"`
	// UnverifiedHidden holds hidden entries whose provider listing is
	// stale, failed or absent: whether the id still exists is not known,
	// so the panel offers no Show for them.
	UnverifiedHidden []string `json:"unverified_hidden"`
	// RelayStrays lists, per hangar-fronted block, the plain entries that
	// are in neither the fresh catalog nor the hidden list. Verified against
	// a fresh, whole listing only: a block whose listing is stale or one
	// account's view among several is absent here.
	RelayStrays map[string][]string `json:"relay_strays"`
	Pickers     opencodePickers     `json:"pickers"`
	Sync        pickerSyncState     `json:"sync"`
	// ConfigRev is the revision a full-replace visibility PUT must carry.
	ConfigRev string `json:"config_rev"`
}

// opencodePickers is how the t3 opencode instance splits every block it
// lists: the ones hangar fronts, the ones passed through, and the rest,
// hidden, with a count per block.
type opencodePickers struct {
	ManagedBlocks       []string       `json:"managed_blocks"`
	Passthrough         []string       `json:"passthrough"`
	PassthroughImplicit []string       `json:"passthrough_implicit"`
	UnmanagedHidden     map[string]int `json:"unmanaged_hidden"`
}

type pickerSyncState struct {
	Blocks map[string]blockSyncState `json:"blocks"`
	T3     t3SyncState               `json:"t3"`
}

// blockSyncState is the last sync attempt's outcome for one relay block.
type blockSyncState struct {
	Status      string     `json:"status"`
	Cause       string     `json:"cause,omitempty"`
	LastAttempt *time.Time `json:"last_attempt"`
	LastWrite   *time.Time `json:"last_write"`
}

type t3SyncState struct {
	PrefsWrittenAt *time.Time `json:"prefs_written_at"`
	CacheCheckedAt *time.Time `json:"cache_checked_at"`
}

// handleAdminModels answers GET /api/admin/models. A provider whose listing
// failed is data here, not a failed request: the reply carries its state
// and error, its hidden entries come back unverified, and the panel can
// show the outage instead of an error toast.
func (s *Server) handleAdminModels(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.modelsState(s.fetchProviderModels(r.Context(), nil)))
}

// catalogRows lists every (provider, id) row the listings carry, in merge
// rank then id order: the admin visibility view.
func catalogRows(listings []providerListing) []mergedModel {
	out := make([]mergedModel, 0, 64)
	for _, l := range listings {
		if l.err != nil {
			continue
		}
		for _, m := range l.models {
			if m.ID == "" {
				continue
			}
			out = append(out, mergedModel{ID: m.ID, Provider: l.provider, Raw: m.Raw})
		}
	}
	return out
}

// catalogFetchedAt reads when the shared catalog cache last stored a fresh
// listing for the provider.
func (s *Server) catalogFetchedAt(name string) time.Time {
	s.modelsCache.mu.Lock()
	defer s.modelsCache.mu.Unlock()
	return s.modelsCache.byProv[name].fetched
}

// catalogStates grades every provider that could list models: the ones in
// the listings plus every registered provider, in merge rank order.
func (s *Server) catalogStates(cfg *config.Config, listings []providerListing) []providerCatalogState {
	byProvider := make(map[string]providerListing, len(listings))
	var order []string
	seen := map[string]bool{}
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			order = append(order, name)
		}
	}
	for _, l := range listings {
		byProvider[l.provider] = l
		add(l.provider)
	}
	for name := range s.providers {
		add(name)
	}
	for _, a := range cfg.EnabledAccounts() {
		add(a.Provider)
	}
	slices.SortStableFunc(order, func(a, b string) int {
		if ra, rb := s.modelsRank(a), s.modelsRank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	now := time.Now()
	out := make([]providerCatalogState, 0, len(order))
	for _, name := range order {
		st := providerCatalogState{Provider: name, State: catalogStateNone}
		if l, ok := byProvider[name]; ok {
			switch {
			case l.err != nil:
				st.State, st.Error = catalogStateError, redactCatalogError(l.err)
			case l.stale:
				st.State, st.ModelCount = catalogStateStale, len(l.models)
			default:
				st.State, st.ModelCount = catalogStateOK, len(l.models)
			}
			if st.State == catalogStateOK || st.State == catalogStateStale {
				if at := s.catalogFetchedAt(name); !at.IsZero() {
					st.FetchedAt = &at
					age := int64(now.Sub(at).Seconds())
					st.AgeSeconds = &age
				}
			}
		}
		out = append(out, st)
	}
	return out
}

// Credential shapes an upstream error may echo back. The panel shows the
// text of a failed listing; a key that leaked into it must not ride along.
var (
	// "Authorization: Bearer x", "Basic x", "token x": the scheme stays.
	schemePattern = regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{8,}`)
	// "api_key=x", "token: x", "key=x" in a query string or a body.
	keyAssignPattern = regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret|password|key)["']?\s*[:=]\s*["']?[^\s,"'}&\[]+`)
	// credentials in a URL's userinfo.
	userinfoPattern = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`)
	// a long opaque run: a base64 or hex token on its own.
	opaquePattern = regexp.MustCompile(`[A-Za-z0-9_\-=]{20,}`)
)

// redactCatalogError renders a listing failure for the admin reply: short,
// and with anything credential-shaped removed.
func redactCatalogError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	var status *provider.StatusError
	if errors.As(err, &status) {
		text = fmt.Sprintf("upstream answered HTTP %d", status.Code)
		var body struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(status.Body), &body) == nil {
			if msg := body.Error.Message; msg != "" {
				text += ": " + msg
			} else if body.Message != "" {
				text += ": " + body.Message
			}
		}
	}
	text = schemePattern.ReplaceAllString(text, "$1 [redacted]")
	text = keyAssignPattern.ReplaceAllString(text, "${1}=[redacted]")
	text = userinfoPattern.ReplaceAllString(text, "[redacted]://")
	text = opaquePattern.ReplaceAllString(text, "[redacted]")
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200]) + "…"
	}
	return text
}

// opencodeRelay is the operator's OpenCode config as the admin projection
// reads it: which hangar-fronted blocks exist and which of their entries
// hangar may edit.
type opencodeRelay struct {
	ok     bool
	blocks map[string]map[string]bool // block -> plain entry ids
}

// readOpencodeRelay reads the fronted blocks out of the OpenCode config.
// ok is false when no path is configured or the file cannot be read.
func readOpencodeRelay(cfg *config.Config, managed []string) opencodeRelay {
	relay := opencodeRelay{blocks: map[string]map[string]bool{}}
	if cfg == nil || cfg.T3.OpencodeConfig == "" {
		return relay
	}
	raw, err := os.ReadFile(cfg.T3.OpencodeConfig)
	if err != nil {
		return relay
	}
	doc, err := parseJSONC(raw)
	if err != nil || doc.kind != '{' {
		return relay
	}
	relay.ok = true
	for _, name := range managed {
		models := doc.field("provider").field(name)
		if models == nil || models.kind != '{' {
			continue
		}
		block := models.field("models")
		ids := map[string]bool{}
		if block != nil && block.kind == '{' {
			for _, m := range block.members {
				ids[m.key] = plainRelayEntry(m.value)
			}
		}
		relay.blocks[name] = ids
	}
	return relay
}

// opencodePickers reads the t3 opencode instance's block split: managed
// (hangar fronts them), passthrough (explicitly configured, plus the blocks
// the operator wired into the OpenCode config) and the rest, with the
// number of slugs hidden under each from the t3 settings file.
func (s *Server) opencodePickers(cfg *config.Config, want t3InstancePreferences) opencodePickers {
	out := opencodePickers{UnmanagedHidden: map[string]int{}}
	if cfg == nil {
		return out
	}
	managed := make([]string, 0, len(want.Blocks))
	for _, b := range want.Blocks {
		managed = append(managed, strings.TrimSuffix(b.Prefix, "/"))
	}
	out.ManagedBlocks = managed
	implicit := t3ImplicitPassthrough(cfg.T3.OpencodeConfig, want)
	out.PassthroughImplicit = t3PassthroughBlocks(implicit)
	out.Passthrough = t3SortedUniq(append(append([]string{}, want.Passthrough...), implicit...))
	if cfg.T3.Settings == "" {
		return out
	}
	raw, err := os.ReadFile(cfg.T3.Settings)
	if err != nil {
		return out
	}
	var settings struct {
		Instances map[string]struct {
			Driver string `json:"driver"`
		} `json:"providerInstances"`
		Prefs map[string]struct {
			HiddenModels []string `json:"hiddenModels"`
		} `json:"providerModelPreferences"`
	}
	if json.Unmarshal(raw, &settings) != nil {
		return out
	}
	for id, inst := range settings.Instances {
		if inst.Driver != "opencode" {
			continue
		}
		for _, slug := range settings.Prefs[id].HiddenModels {
			if slug == "" {
				continue
			}
			if _, fronted := want.blockFor(slug); fronted {
				continue // hangar's own hidden ids
			}
			if containsString(out.Passthrough, prefixOf(slug)) {
				continue
			}
			if block := strings.TrimSuffix(prefixOf(slug), "/"); block != "" {
				out.UnmanagedHidden[block]++
			}
		}
	}
	return out
}

// modelsState joins catalog rows with the live hidden set, the provider
// listing states, the picker split and the sync record. Hidden entries
// that match no row are split rather than dropped: the catalogs rotate, and
// an id hidden today must still be hidden when the upstream lists it again
// tomorrow. An entry is "unknown" only when the listing that would hold it
// was read fresh; otherwise it is "unverified", not gone.
func (s *Server) modelsState(listings []providerListing) modelsState {
	cfg := s.cfg.Current()
	vis := modelVisibilityFromConfig(cfg)
	rows := catalogRows(listings)
	slices.SortStableFunc(rows, func(a, b mergedModel) int {
		if a.Provider != b.Provider {
			return s.modelsRank(a.Provider) - s.modelsRank(b.Provider)
		}
		return strings.Compare(a.ID, b.ID)
	})
	states := s.catalogStates(cfg, listings)
	stateOf := make(map[string]string, len(states))
	fresh := true
	stale := map[string]bool{}
	for _, l := range listings {
		if l.err != nil || l.stale {
			fresh = false
		}
		stale[l.provider] = l.stale
	}
	for _, st := range states {
		stateOf[st.Provider] = st.State
	}

	want := s.t3ModelPreferences(cfg, nil)["opencode"]
	managed := make([]string, 0, len(want.Blocks))
	for _, b := range want.Blocks {
		managed = append(managed, strings.TrimSuffix(b.Prefix, "/"))
	}
	relay := readOpencodeRelay(cfg, managed)
	// Without a relay config nothing is fronted; with one that cannot be
	// read, nothing is known.
	relayConfigured := cfg.T3.OpencodeConfig != ""
	synced := s.pickerSync().blockRecords()

	meta := make(map[string]providerMeta, len(rows))
	state := modelsState{
		Models:           make([]modelVisibilityRow, 0, len(rows)),
		Providers:        states,
		UnknownHidden:    []string{},
		UnverifiedHidden: []string{},
		RelayStrays:      map[string][]string{},
		Pickers:          s.opencodePickers(cfg, want),
		Sync:             s.pickerSyncState(cfg, synced),
		ConfigRev:        config.Revision(cfg),
	}
	for _, row := range rows {
		providerMeta, ok := meta[row.Provider]
		if !ok {
			providerMeta = s.providerMetaFor(cfg, row.Provider)
			meta[row.Provider] = providerMeta
		}
		// The panel's context figure follows the same precedence as the
		// listing (pin, custom pin, learned, native), even where the wire
		// keeps a built-in provider's native bytes untouched.
		details := detailsFromCatalog(row.Raw, responsesChatPassthru(cfg, row.Provider))
		if window := s.contextWindowFor(cfg, row.Provider, row.ID, nativeContextWindow(row.Raw)); window > 0 {
			details.ContextWindow = window
		}
		kind := catalogKind(row.Raw)
		pickable, relayState := false, relayNotApplicable
		if kind == modelKindChat {
			relayState = relayNoBlock
			block := opencodeBlockFor(cfg, row.Provider)
			switch {
			case block == "" || !relayConfigured:
				// Not fronted in opencode at all.
			case !relay.ok:
				relayState = relayNotSynced // the config cannot be read: unknown
			default:
				entries, present := relay.blocks[block]
				if present {
					pickable = true
					relayState = relayMissingFromBlock
					switch {
					case entries[row.ID]:
						relayState = relayInBlock
					default:
						if _, attempted := synced[block]; !attempted {
							relayState = relayNotSynced
						}
					}
				}
				// Absent from the config: no_block, and the sync record
				// says missing_block for it.
			}
		}
		state.Models = append(state.Models, modelVisibilityRow{
			modelDetails:  details,
			Provider:      row.Provider,
			ProviderLabel: providerMeta.Label,
			ProviderKind:  providerMeta.Kind,
			Activation:    providerMeta.Activation,
			ID:            row.ID,
			Visible:       !vis.rowHidden(row.Provider, row.ID),
			Kind:          kind,
			Pickable:      pickable,
			Relay:         relayState,
			CatalogStale:  stale[row.Provider],
		})
	}
	for _, entry := range cfg.HiddenModels() {
		selector, err := cfg.ParseModelSelector(entry)
		if err != nil {
			continue
		}
		if selectorMatchesRows(selector, rows) {
			continue
		}
		verified := fresh
		if selector.Qualified() {
			verified = stateOf[selector.Provider] == catalogStateOK
		}
		if verified {
			state.UnknownHidden = append(state.UnknownHidden, entry)
		} else {
			state.UnverifiedHidden = append(state.UnverifiedHidden, entry)
		}
	}
	// Strays are read against a fresh listing only: a stale one cannot tell
	// a retired entry from a model the upstream just added.
	freshWant := s.t3ModelPreferences(cfg, listings)["opencode"]
	for _, b := range freshWant.Blocks {
		name := strings.TrimSuffix(b.Prefix, "/")
		entries, present := relay.blocks[name]
		if b.CatalogUnavailable || b.CatalogPartial || !relay.ok || !present {
			continue
		}
		catalog := make(map[string]bool, len(b.Catalog))
		for _, id := range b.Catalog {
			catalog[id] = true
		}
		hidden := make(map[string]bool, len(b.Hidden))
		for _, id := range b.Hidden {
			hidden[id] = true
		}
		var strays []string
		for id, plain := range entries {
			if plain && !catalog[id] && !hidden[id] {
				strays = append(strays, id)
			}
		}
		if len(strays) > 0 {
			state.RelayStrays[name] = slices.Sorted(slices.Values(strays))
		}
	}
	return state
}

// pickerSyncState projects what the syncs recorded.
func (s *Server) pickerSyncState(cfg *config.Config, records map[string]blockSyncRecord) pickerSyncState {
	out := pickerSyncState{Blocks: map[string]blockSyncState{}}
	for block, rec := range records {
		if rec.lastAttempt.IsZero() {
			continue
		}
		st := blockSyncState{Status: rec.status, Cause: rec.cause, LastAttempt: timePtr(rec.lastAttempt)}
		if !rec.lastWrite.IsZero() {
			st.LastWrite = timePtr(rec.lastWrite)
		}
		out.Blocks[block] = st
	}
	if written := s.pickerSync().t3Written(); !written.IsZero() {
		out.T3.PrefsWrittenAt = timePtr(written)
	}
	if checked := s.t3CacheCheckedAt(cfg); !checked.IsZero() {
		out.T3.CacheCheckedAt = timePtr(checked)
	}
	return out
}

func timePtr(at time.Time) *time.Time { return &at }

// selectorMatchesRows reports whether a hidden selector names a catalog
// row, read with the shared selector grammar rather than string splitting.
func selectorMatchesRows(selector config.ModelSelector, rows []mergedModel) bool {
	for _, row := range rows {
		if selector.Qualified() {
			if row.Provider == selector.Provider && row.ID == selector.Model {
				return true
			}
			continue
		}
		if row.ID == selector.Model {
			return true
		}
	}
	return false
}

// validateHiddenEntries checks one hidden-entry list before anything is
// written, using the same selector grammar config validation, routing and
// the sync use: a known provider qualifies "provider/model", an unknown
// first segment is part of a bare id, "*/model" names a global id, and an
// empty model or empty segment after a qualifier is an error.
func validateHiddenEntries(cfg *config.Config, field string, entries []string) string {
	for i, entry := range entries {
		if strings.TrimSpace(entry) == "" {
			return fmt.Sprintf("%s[%d]: must not be empty", field, i)
		}
		if _, err := cfg.ParseModelSelector(entry); err != nil {
			return fmt.Sprintf("%s[%d]: %v", field, i, err)
		}
	}
	return ""
}

// errStaleVisibilityRev is the full-replace PUT's refusal when the config
// changed since the reply that carried the revision it was sent with.
var errStaleVisibilityRev = errors.New("stale config_rev")

// handleAdminModelsVisibility answers PUT /api/admin/models/visibility.
//
// Two body shapes are accepted:
//
//	{"hidden": [...], "config_rev": "<rev>"}  full-set replace
//	{"hide": [...], "show": [...]}            merge: un-hide the listed
//	                                          rows, hide the rest, leaving
//	                                          every other entry untouched
//
// The merge shape exists so "hide one model" cannot silently un-hide rows
// the browser never loaded; the panel sends only it. A full replace drops
// every entry it does not name, so it is guarded: it carries the config_rev
// from GET /api/admin/models (the settings editor's revision), and is
// refused with 409 when the live config moved since - a save that landed in
// between, a key minted - and with 400 when the revision is missing. Both
// shapes are applied to the latest snapshot inside the manager's write
// lock, so two concurrent edits both survive, and the models block's
// context-window pins survive a visibility write: hiding models never
// erases an operator's pinned windows.
//
// The config write happens FIRST (EditChecked validates and persists
// atomically); the catalog fetch only feeds the reply, so a provider
// catalog being down no longer blocks an un-hide, and hidden entries that
// could not be confirmed come back as unverified_hidden instead of being
// offered as gone.
func (s *Server) handleAdminModelsVisibility(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hidden    *[]string `json:"hidden"`
		Hide      []string  `json:"hide"`
		Show      []string  `json:"show"`
		ConfigRev *string   `json:"config_rev"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}

	replace := in.Hidden != nil
	if !replace && in.Hide == nil && in.Show == nil {
		writeError(w, http.StatusBadRequest,
			`send {"hidden": [...], "config_rev": "<rev>"} for a full replace, or {"hide": [...], "show": [...]} to merge`,
			"invalid_request_error")
		return
	}
	rev := ""
	if in.ConfigRev != nil {
		rev = strings.TrimSpace(*in.ConfigRev)
	}
	if replace && rev == "" {
		writeError(w, http.StatusBadRequest,
			`a full replace needs config_rev (the revision GET /api/admin/models replies with); send {"hidden": [...], "config_rev": "..."}, or {"hide": [...], "show": [...]} to merge`,
			"invalid_request_error")
		return
	}

	mode, before := "merge", len(s.cfg.Current().HiddenModels())
	if replace {
		mode = "replace"
	}
	if _, err := s.cfg.EditChecked(func(c *config.Config) error {
		if replace && config.Revision(c) != rev {
			return errStaleVisibilityRev
		}
		var msg string
		if replace {
			msg = validateHiddenEntries(c, "hidden", *in.Hidden)
		} else {
			if msg = validateHiddenEntries(c, "hide", in.Hide); msg == "" {
				msg = validateHiddenEntries(c, "show", in.Show)
			}
		}
		if msg != "" {
			return errors.New(msg)
		}
		var hidden []string
		if replace {
			hidden = *in.Hidden
		} else {
			hidden = mergeHidden(c.HiddenModels(), in.Hide, in.Show)
		}
		c.Models = withHiddenModels(c.Models, hidden)
		return nil
	}); err != nil {
		if errors.Is(err, errStaleVisibilityRev) {
			writeError(w, http.StatusConflict, errStaleConfig, "conflict_error")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.auditAdminChange(r, auditObjectModelVisibility, auditActionUpdate, "", "hidden")
	// The audit event never carries values; the shape of the change is
	// telemetry, so a mass re-hide can be told from a merge afterwards.
	s.logger.Info("model visibility applied",
		"mode", mode, "request_id", requestIDFromContext(r.Context()),
		"hide", len(in.Hide), "show", len(in.Show),
		"hidden_before", before, "hidden_after", len(s.cfg.Current().HiddenModels()))

	writeJSON(w, http.StatusOK, s.modelsStateNow(r.Context()))
}

// modelsStateNow is the reply shared by the visibility writes: the live
// hidden set graded against a best-effort catalog. The persisted write
// stands even when a provider is unreachable; its listing then reports
// stale or failed and its hidden entries come back unverified.
func (s *Server) modelsStateNow(ctx context.Context) modelsState {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.modelsState(s.fetchProviderModels(ctx, nil))
}

// handleAdminModelsRelayStrays answers DELETE /api/admin/models/relay-strays
// with {"block": "<name>", "ids": [...]}: it applies the block's stray
// outcome to the named entries now instead of at the next sync - removed
// under a plain block, marked deprecated under a models.dev-backed one.
// Only a hangar-fronted block is touched, only entries that are strays by
// the sync's own rule (plain, in neither the listing nor the hidden list),
// and only while the provider's listing is fresh: a stale listing cannot
// tell a retired entry from a model the upstream just added.
func (s *Server) handleAdminModelsRelayStrays(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	var in struct {
		Block string   `json:"block"`
		IDs   []string `json:"ids"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}
	cfg := s.cfg.Current()
	if cfg.T3.OpencodeConfig == "" {
		writeError(w, http.StatusBadRequest, "relay blocks are not configured (t3.opencode_config)", "invalid_request_error")
		return
	}
	in.Block = strings.TrimSpace(in.Block)
	var owners []string
	for name := range s.providers {
		if opencodeBlockFor(cfg, name) == in.Block {
			owners = append(owners, name)
		}
	}
	slices.SortFunc(owners, func(a, b string) int {
		if ra, rb := s.modelsRank(a), s.modelsRank(b); ra != rb {
			return ra - rb
		}
		return strings.Compare(a, b)
	})
	if in.Block == "" || len(owners) == 0 {
		writeError(w, http.StatusNotFound, "unknown relay block: "+in.Block, "invalid_request_error")
		return
	}
	// The first provider in merge rank that fronts the block decides for it.
	owner := owners[0]
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	listings := s.fetchModelCatalogs(ctx, cfg, nil, func(name string) bool { return name == owner })
	var listing *providerListing
	for i := range listings {
		listing = &listings[i]
	}
	switch {
	case listing == nil || listing.err != nil:
		writeError(w, http.StatusConflict,
			fmt.Sprintf("%s listing is unavailable; its stray entries cannot be verified", owner), "conflict_error")
		return
	case listing.stale:
		writeError(w, http.StatusConflict,
			fmt.Sprintf("%s listing is stale; its stray entries cannot be verified until it refreshes", owner), "conflict_error")
		return
	}
	if block := s.t3ModelPreferences(cfg, listings)["opencode"]; len(block.Blocks) == 1 && block.Blocks[0].CatalogPartial {
		writeError(w, http.StatusConflict,
			fmt.Sprintf("%s listing is one account's view among several; its stray entries cannot be verified", owner), "conflict_error")
		return
	}
	// A read-only path grades the ids: whatever a normal sync would do to
	// the block must include the stray outcome for each of them.
	raw, err := os.ReadFile(cfg.T3.OpencodeConfig)
	if err != nil {
		s.writeAdminReadError(w, err)
		return
	}
	want := s.t3ModelPreferences(cfg, listings)["opencode"]
	var block *t3Block
	for i := range want.Blocks {
		if strings.TrimSuffix(want.Blocks[i].Prefix, "/") == in.Block {
			block = &want.Blocks[i]
		}
	}
	if block == nil || block.CatalogUnavailable {
		writeError(w, http.StatusConflict,
			fmt.Sprintf("%s listing is not fresh; its stray entries cannot be verified", owner), "conflict_error")
		return
	}
	relay := readOpencodeRelay(cfg, []string{in.Block})
	entries, present := relay.blocks[in.Block]
	if !present {
		writeError(w, http.StatusNotFound, "unknown relay block: "+in.Block, "invalid_request_error")
		return
	}
	catalog := make(map[string]bool, len(block.Catalog))
	for _, id := range block.Catalog {
		catalog[id] = true
	}
	hidden := make(map[string]bool, len(block.Hidden))
	for _, id := range block.Hidden {
		hidden[id] = true
	}
	ids := t3SortedUniq(in.IDs)
	var unknown []string
	for _, id := range ids {
		if !entries[id] || catalog[id] || hidden[id] {
			unknown = append(unknown, id)
		}
	}
	if len(unknown) > 0 {
		writeError(w, http.StatusBadRequest,
			"not stray entries in "+in.Block+" (absent, in the catalog, hidden, or marked): "+strings.Join(unknown, ", "),
			"invalid_request_error")
		return
	}
	updated, pruned, err := pruneRelayStrays(raw, in.Block, ids, block.ModelsDevBacked)
	if err != nil {
		s.writeAdminReadError(w, err)
		return
	}
	if !bytes.Equal(raw, updated) {
		if err := t3WriteAtomic(cfg.T3.OpencodeConfig, updated); err != nil {
			writeError(w, http.StatusInternalServerError, "write opencode config: "+err.Error(), "server_error")
			return
		}
		s.auditAdminChange(r, auditObjectModelVisibility, auditActionDelete, in.Block)
		s.logger.Warn("opencode relay strays pruned", "block", in.Block, "ids", pruned, "deprecated", block.ModelsDevBacked)
	}
	writeJSON(w, http.StatusOK, s.modelsStateNow(r.Context()))
}

func (s *Server) writeAdminReadError(w http.ResponseWriter, err error) {
	writeError(w, http.StatusInternalServerError, "read opencode config: "+err.Error(), "server_error")
}

// withHiddenModels replaces the hidden list and keeps every other models
// field, so a visibility write never erases the context-window pins. An
// empty result drops the block.
func withHiddenModels(models *config.Models, hidden []string) *config.Models {
	out := &config.Models{}
	if models != nil {
		out.ContextWindows = models.ContextWindows
	}
	if len(hidden) > 0 {
		out.Hidden = hidden
	}
	if out.Hidden == nil && len(out.ContextWindows) == 0 {
		return nil
	}
	return out
}

// mergeHidden applies a hide/show delta to the current hidden set. A "show"
// entry removes the exact entry; a bare id also removes every qualified
// "provider/id" entry for that id. Entries not named by show stay hidden.
func mergeHidden(current, hide, show []string) []string {
	kept := make([]string, 0, len(current)+len(hide))
	for _, entry := range current {
		removed := false
		for _, target := range show {
			if hiddenEntryMatches(entry, strings.TrimSpace(target)) {
				removed = true
				break
			}
		}
		if !removed {
			kept = append(kept, entry)
		}
	}
	for _, entry := range hide {
		kept = append(kept, strings.TrimSpace(entry))
	}
	return kept
}

// hiddenEntryMatches reports whether a stored hidden entry is the one a
// show request names.
func hiddenEntryMatches(entry, target string) bool {
	if target == "" {
		return false
	}
	if entry == target {
		return true
	}
	if !strings.Contains(target, "/") {
		if _, id, ok := strings.Cut(entry, "/"); ok && id == target {
			return true
		}
	}
	return false
}
