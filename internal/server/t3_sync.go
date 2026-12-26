package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/imluckii/hangar/internal/config"
)

// T3 Code is the picker hangar's models reach agents through. It hides
// models natively: settings.json -> providerModelPreferences.<instance>.
// hiddenModels, hot-reloaded into the picker and the agents' model list
// with no restart. With a settings path configured, hangar OWNS those
// instances: the picker shows exactly what hangar serves, and everything
// else the CLIs list - a catalog provider opencode grows keyless, a CLI's
// built-in fallback list, a models.dev leftover - is hidden the moment t3
// discovers it. Two kinds of block are left alone instead: those named in
// t3.opencode_passthrough, and those the operator wired into the OpenCode
// config themselves (see opencodePassthroughBlocks), because a provider the
// operator installed on purpose is not a leak. Every hide is logged per
// block. The same payload is served on /v1/t3-model-preferences for machines
// hangar cannot write to, so one toggle on the panel is the only place
// visibility is ever decided.

// t3DriverProviders maps a t3 provider driver to the hangar provider whose
// bare model ids that driver lists (the codex CLI shows "gpt-6.2-sol", the
// grok CLI shows "grok-4.7"). The opencode driver is not here: its slugs
// carry the opencode provider block as a prefix, see opencodeBlockFor.
var t3DriverProviders = map[string]string{
	"codex":       "codex",
	"grok":        "grok",
	"claudeAgent": "claude",
}

// defaultOpencodeBlocks maps a hangar provider to the opencode provider
// block (slug prefix) the opencode config serves it under. A provider
// missing here is not fronted at all: a custom id only participates through
// an explicit t3.opencode_blocks entry, which overrides individual defaults.
var defaultOpencodeBlocks = map[string]string{
	"zai":         "zai-coding-plan",
	"opencode-go": "opencode-go-relay",
}

// t3Block is one hangar provider as a t3 instance lists it.
type t3Block struct {
	// Prefix is the slug prefix t3 lists this block under; "" for a
	// bare-id driver (codex, grok), whose whole instance is one block.
	Prefix string `json:"prefix"`
	// Hidden lists the ids the hidden list names for this block. Nothing
	// else under the block is ever hidden: the shared catalog cache is one
	// account's view of a provider (a limited or cooling account lists
	// fewer models), and hiding from it once removed the main model from
	// the picker. Leftovers a CLI lists but hangar does not serve are
	// hidden on the panel like any other model.
	Hidden []string  `json:"hidden"`
	Models []t3Model `json:"models"`
	// Catalog lists every id the provider's listing carries, whatever its
	// visibility or kind. The relay edit reads it to tell an entry the
	// upstream no longer serves (in the block, unknown to the catalog and
	// to the hidden list) from a model that must stay.
	Catalog []string `json:"catalog,omitempty"`
	// An unavailable catalog may still have last-good rows for display. It
	// cannot authorize an edit to the static OpenCode model map. A listing
	// with no rows authorizes nothing either.
	CatalogUnavailable bool `json:"catalog_unavailable,omitempty"`
	// ModelsDevBacked marks a block OpenCode merges with models.dev by id.
	// Deleting an entry there would un-hide the models.dev model, so a
	// retired one is marked deprecated in place instead.
	ModelsDevBacked bool `json:"models_dev_backed,omitempty"`
	// CatalogPartial marks a listing that is one account's view among
	// several (a custom provider keeps a catalog per credential, and an
	// account may see fewer models than another). Absence from it proves
	// nothing, so no entry is judged a stray on it.
	CatalogPartial bool `json:"catalog_partial,omitempty"`
}

// t3InstancePreferences is what hangar owns in one t3 instance's
// providerModelPreferences record.
type t3InstancePreferences struct {
	Blocks []t3Block `json:"blocks"`
	// Passthrough (opencode only): slug prefixes of blocks hangar does not
	// front but must leave alone, as configured in t3.opencode_passthrough.
	// The blocks the operator wired into the OpenCode config join them at
	// sync time on the machine whose config it is (opencodePassthroughBlocks);
	// the served payload carries the configured list only, so one machine's
	// wiring is never trusted on another.
	Passthrough []string `json:"passthrough,omitempty"`
}

// t3Preferences is keyed by t3 driver kind, not instance id: a user may
// name an instance anything; the driver decides what its slugs look like.
type t3Preferences map[string]t3InstancePreferences

// opencodeBlockFor resolves the opencode slug prefix for a hangar provider,
// or "" when opencode does not front it. Only explicit mappings front a
// block: t3.opencode_blocks first, then the built-in defaults. A generic
// provider is never mapped by its own id, because the sync edits that
// block's static model map and an unmapped id may belong to some unrelated
// provider in the operator's OpenCode config. The legacy tinygrad identity is
// the one exception: the compatibility resolver keeps its historical block
// until the migration writes t3.opencode_blocks.tinygrad.
//
// The subscription providers behind t3's own drivers (codex, grok, claude)
// are not fronted unless the config says so: those models reach t3 through
// their own instance, and a codex/ prefix in the opencode instance would
// belong to some other codex block.
func opencodeBlockFor(cfg *config.Config, providerName string) string {
	if b, ok := cfg.T3.OpencodeBlocks[providerName]; ok && b != "" {
		return b
	}
	if b, ok := defaultOpencodeBlocks[providerName]; ok {
		return b
	}
	if providerName == config.LegacyTinygradProvider && legacyTinygradIdentity(cfg) {
		return config.LegacyTinygradProvider
	}
	return ""
}

// legacyTinygradIdentity reports whether tinygrad is still served by the
// compatibility resolver rather than an operator's explicit custom entry.
// The migration's t3.opencode_blocks.tinygrad entry replaces this path.
func legacyTinygradIdentity(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	if _, explicit := cfg.CustomProviders[config.LegacyTinygradProvider]; explicit {
		return false
	}
	_, synthesized := cfg.EffectiveCustomProviders()[config.LegacyTinygradProvider]
	return synthesized
}

// opencodePassthroughBlocks reads the provider blocks the operator wired in
// the OpenCode config at path: a block carrying a package (npm) or a base
// URL (options.baseURL) that disabled_providers does not switch off. hangar
// does not front them, but they were installed on purpose, so the t3 mirror
// passes them through like an explicit t3.opencode_passthrough entry. A
// block that only curates model entries (status markers on models.dev junk)
// carries no wiring and stays unmanaged, and a provider opencode grows
// keyless from models.dev has no block here at all. An unreadable or
// malformed config implies nothing.
func opencodePassthroughBlocks(path string) []string {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	doc, err := parseJSONC(raw)
	if err != nil || doc.kind != '{' {
		return nil
	}
	disabled := map[string]bool{}
	if list := doc.field("disabled_providers"); list != nil {
		var names []string
		if list.kind != '[' || json.Unmarshal(raw[list.start:list.end], &names) != nil {
			return nil // cannot tell what is switched off: trust nothing
		}
		for _, name := range names {
			disabled[name] = true
		}
	}
	providers := doc.field("provider")
	if providers == nil || providers.kind != '{' {
		return nil
	}
	var out []string
	for _, m := range providers.members {
		if m.value.kind != '{' || disabled[m.key] {
			continue
		}
		if npm, _ := jsoncString(raw, m.value.field("npm")); strings.TrimSpace(npm) != "" {
			out = append(out, m.key)
			continue
		}
		options := m.value.field("options")
		if options == nil || options.kind != '{' {
			continue
		}
		if baseURL, _ := jsoncString(raw, options.field("baseURL")); strings.TrimSpace(baseURL) != "" {
			out = append(out, m.key)
		}
	}
	return t3SortedUniq(out)
}

// t3ImplicitPassthrough lists the slug prefixes of the operator-wired
// blocks that are passed through: wired in the OpenCode config, not already
// fronted by hangar (those are managed instead).
func t3ImplicitPassthrough(path string, want t3InstancePreferences) []string {
	managed := map[string]bool{}
	for _, b := range want.Blocks {
		managed[strings.TrimSuffix(b.Prefix, "/")] = true
	}
	var out []string
	for _, block := range opencodePassthroughBlocks(path) {
		if !managed[block] {
			out = append(out, block+"/")
		}
	}
	return out
}

// jsoncString reads a JSONC string token; ok is false for anything else.
func jsoncString(raw []byte, v *jsoncValue) (s string, ok bool) {
	if v == nil || v.kind != '"' || json.Unmarshal(raw[v.start:v.end], &s) != nil {
		return "", false
	}
	return s, true
}

// t3PassthroughBlocks turns slug prefixes back into block names.
func t3PassthroughBlocks(prefixes []string) []string {
	out := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		out = append(out, strings.TrimSuffix(prefix, "/"))
	}
	return out
}

// t3ModelPreferences derives visibility from the hidden list and describes
// the visible catalog rows for clients that need static model definitions.
// Qualified hidden entries ("zai/glm-5.3") hit one provider; a bare entry
// hides that id on every provider that has an account.
func (s *Server) t3ModelPreferences(cfg *config.Config, catalogs []providerListing) t3Preferences {
	providers := make([]string, 0, len(s.providers))
	for name := range s.providers {
		providers = append(providers, name)
	}
	sort.Strings(providers)

	byProvider := map[string][]string{}
	var bare []string
	for _, entry := range cfg.HiddenModels() {
		selector, err := cfg.ParseModelSelector(entry)
		if err != nil {
			continue // unreachable for a validated config
		}
		if selector.Qualified() {
			byProvider[selector.Provider] = append(byProvider[selector.Provider], selector.Model)
			continue
		}
		if selector.Model != "" {
			bare = append(bare, selector.Model)
		}
	}
	hiddenFor := func(p string) []string {
		return t3SortedUniq(append(append([]string(nil), byProvider[p]...), bare...))
	}
	byCatalog := make(map[string]providerListing, len(catalogs))
	for _, catalog := range catalogs {
		byCatalog[catalog.provider] = catalog
	}
	accounts := map[string]int{}
	for _, a := range cfg.EnabledAccounts() {
		accounts[a.Provider]++
	}
	visibility := modelVisibilityFromConfig(cfg)
	blockFor := func(p, prefix string, modelsDevBacked bool) t3Block {
		catalog, ok := byCatalog[p]
		ids := make([]string, 0, len(catalog.models))
		for _, m := range catalog.models {
			if m.ID != "" {
				ids = append(ids, m.ID)
			}
		}
		slices.Sort(ids)
		return t3Block{
			Prefix:             prefix,
			Hidden:             hiddenFor(p),
			Models:             s.t3VisibleModels(cfg, catalog, visibility, modelsDevBacked),
			Catalog:            ids,
			CatalogUnavailable: !ok || catalog.err != nil || catalog.stale || len(ids) == 0,
			ModelsDevBacked:    modelsDevBacked,
			CatalogPartial:     accounts[p] > 1 && isCustomProviderID(cfg, p),
		}
	}

	modelsDevBlocks := []string{"zai-coding-plan"}
	if cfg.T3.OpencodeModelsDevBlocks != nil {
		modelsDevBlocks = *cfg.T3.OpencodeModelsDevBlocks
	}
	out := t3Preferences{}
	blocks := []t3Block{}
	for _, p := range providers {
		if block := opencodeBlockFor(cfg, p); block != "" {
			blocks = append(blocks, blockFor(p, block+"/", slices.Contains(modelsDevBlocks, block)))
		}
	}
	var passthrough []string
	for _, prefix := range cfg.T3.OpencodePassthrough {
		if prefix = strings.TrimSpace(prefix); prefix != "" {
			passthrough = append(passthrough, strings.TrimSuffix(prefix, "/")+"/")
		}
	}
	out["opencode"] = t3InstancePreferences{Blocks: blocks, Passthrough: t3SortedUniq(passthrough)}
	for driver, p := range t3DriverProviders {
		out[driver] = t3InstancePreferences{Blocks: []t3Block{blockFor(p, "", false)}}
	}
	return out
}

// blockFor finds the block a listed slug belongs to.
func (w t3InstancePreferences) blockFor(slug string) (t3Block, bool) {
	for _, b := range w.Blocks {
		if b.Prefix == "" || strings.HasPrefix(slug, b.Prefix) {
			return b, true
		}
	}
	return t3Block{}, false
}

// computeT3Hidden is the ownership rule: hangar's hidden ids are hidden
// and every listed slug outside hangar's blocks is hidden (unless passed
// through). Under hangar's own blocks nothing but the hidden list decides.
func computeT3Hidden(want t3InstancePreferences, listed []string) []string {
	out := []string{}
	for _, b := range want.Blocks {
		for _, id := range b.Hidden {
			out = append(out, b.Prefix+id)
		}
	}
	for _, slug := range listed {
		if _, fronted := want.blockFor(slug); fronted {
			continue
		}
		if !containsString(want.Passthrough, prefixOf(slug)) {
			out = append(out, slug)
		}
	}
	return t3SortedUniq(out)
}

// applyT3HiddenFallback is used while t3's cache for an instance is
// unreadable, so hangar cannot see what the instance lists. Hangar's
// hidden ids apply and a revealed model is un-hidden under hangar's own
// blocks; whatever was decided about other blocks stays as it was - with
// one exception. A passed-through block is a standing verdict, not a guess
// about what the instance lists, so its slugs are never hidden here either:
// a passthrough added while the cache was unreadable (or before a restart)
// un-hides at once instead of waiting for the next cache rewrite.
func applyT3HiddenFallback(current []string, want t3InstancePreferences) []string {
	if len(want.Blocks) == 1 && want.Blocks[0].Prefix == "" {
		out := make([]string, 0, len(want.Blocks[0].Hidden))
		return append(out, want.Blocks[0].Hidden...)
	}
	var out []string
	for _, b := range want.Blocks {
		for _, id := range b.Hidden {
			out = append(out, b.Prefix+id)
		}
	}
	for _, slug := range current {
		if block, fronted := want.blockFor(slug); fronted {
			if containsString(block.Hidden, strings.TrimPrefix(slug, block.Prefix)) {
				out = append(out, slug)
			}
			continue
		}
		if containsString(want.Passthrough, prefixOf(slug)) {
			continue
		}
		out = append(out, slug)
	}
	return t3SortedUniq(out)
}

func prefixOf(slug string) string {
	if i := strings.IndexByte(slug, '/'); i >= 0 {
		return slug[:i+1]
	}
	return ""
}

// syncT3Preferences mirrors the hidden set into the t3 settings file.
// Best effort: a missing or malformed file is logged and skipped - hangar
// never breaks t3 over this. Only managed instances' hiddenModels change;
// modelOrder and every other setting stay as t3 wrote them. A sync with
// nothing to change writes nothing, so t3's watcher stays quiet.
func (s *Server) syncT3Preferences(reason string) {
	s.t3Mu.Lock()
	defer s.t3Mu.Unlock()
	if s.cfg == nil {
		return
	}
	cfg := s.cfg.Current()
	if cfg.T3.Settings == "" {
		return
	}
	want := s.t3ModelPreferences(cfg, nil)
	// Blocks the operator wired into the OpenCode config are passed through
	// on this machine like the configured ones. The fingerprint covers
	// them, so wiring a block re-evaluates the picker even when nothing in
	// config.yaml changed.
	if opencode, ok := want["opencode"]; ok {
		wired := t3ImplicitPassthrough(cfg.T3.OpencodeConfig, opencode)
		opencode.Passthrough = t3SortedUniq(append(append([]string(nil), opencode.Passthrough...), wired...))
		want["opencode"] = opencode
	}
	cacheDir := s.t3CacheDir(cfg)
	listed := map[string][]string{}
	for driver := range want {
		listed[driver] = readT3Listed(cacheDir, driver)
	}
	fp := t3Fingerprint(cfg.T3.Settings, want, listed)
	if fp == s.t3Synced {
		return
	}
	path := cfg.T3.Settings
	raw, err := os.ReadFile(path)
	if err != nil {
		s.logger.Info("t3 model preferences sync skipped: settings file unreadable", "reason", reason, "path", path, "error", err)
		return
	}
	var settings map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&settings); err != nil {
		s.logger.Warn("t3 model preferences sync skipped: settings file is not valid JSON", "reason", reason, "path", path, "error", err)
		return
	}
	instances, _ := settings["providerInstances"].(map[string]any)
	if instances == nil {
		return
	}
	prefs, _ := settings["providerModelPreferences"].(map[string]any)
	if prefs == nil {
		prefs = map[string]any{}
	}
	changed := 0
	for id, instAny := range instances {
		inst, _ := instAny.(map[string]any)
		if inst == nil {
			continue
		}
		driver, _ := inst["driver"].(string)
		wantInst, ok := want[driver]
		if !ok {
			continue
		}
		record, _ := prefs[id].(map[string]any)
		if record == nil {
			record = map[string]any{}
		}
		current := t3StringSlice(record["hiddenModels"])
		var next []string
		if listed[driver] == nil {
			next = applyT3HiddenFallback(current, wantInst)
		} else {
			next = computeT3Hidden(wantInst, listed[driver])
		}
		if driver == "opencode" {
			// Every hide outside hangar's blocks is said out loud, per block.
			for block, n := range s.pickerSync().recordT3Hidden(next, wantInst) {
				s.logger.Info(fmt.Sprintf("t3 picker: hid %d slugs under unmanaged block %s", n, block),
					"block", block, "hidden", n, "path", path)
			}
		}
		if t3SameSet(current, next) {
			continue
		}
		record["hiddenModels"] = t3AnySlice(next)
		if _, ok := record["modelOrder"]; !ok {
			record["modelOrder"] = []any{}
		}
		prefs[id] = record
		changed++
	}
	if changed == 0 {
		s.t3Synced = fp
		return
	}
	settings["providerModelPreferences"] = prefs
	out, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		s.logger.Warn("t3 model preferences sync skipped: encode settings", "reason", reason, "error", err)
		return
	}
	out = append(out, '\n')
	if err := t3WriteAtomic(path, out); err != nil {
		s.logger.Warn("t3 model preferences sync failed: write settings", "reason", reason, "path", path, "error", err)
		return
	}
	s.t3Synced = fp
	s.pickerSync().recordT3Write(time.Now())
	s.logger.Info("t3 model preferences synced", "reason", reason, "path", path, "instances", changed)
}

// t3CacheCheckedAt reads when t3 last rebuilt its opencode model cache: the
// cache's own checkedAt when it carries one, else the file's modification
// time; zero when there is no readable cache.
func (s *Server) t3CacheCheckedAt(cfg *config.Config) time.Time {
	if cfg == nil || cfg.T3.Settings == "" {
		return time.Time{}
	}
	path := filepath.Join(s.t3CacheDir(cfg), "opencode.json")
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	if raw, err := os.ReadFile(path); err == nil {
		var cache struct {
			CheckedAt json.RawMessage `json:"checkedAt"`
		}
		if json.Unmarshal(raw, &cache) == nil && len(cache.CheckedAt) > 0 {
			var text string
			var n int64
			switch {
			case json.Unmarshal(cache.CheckedAt, &text) == nil:
				if at, err := time.Parse(time.RFC3339, text); err == nil {
					return at
				}
			case json.Unmarshal(cache.CheckedAt, &n) == nil && n > 0:
				if n > 1e12 { // milliseconds
					n /= 1000
				}
				return time.Unix(n, 0)
			}
		}
	}
	return info.ModTime()
}

// watchT3Caches re-syncs whenever t3 rewrites one of its provider model
// caches, which is the moment a newly discovered model would reach the
// picker. Event-driven: no polling.
func (s *Server) watchT3Caches(ctx context.Context, dir string) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		s.logger.Debug("t3 cache dir not watched", "dir", dir, "error", err)
		return
	}
	defer watcher.Close()
	if err := watcher.Add(dir); err != nil {
		s.logger.Debug("t3 cache dir not watched", "dir", dir, "error", err)
		return
	}
	watched := map[string]bool{"opencode.json": true}
	for driver := range t3DriverProviders {
		watched[driver+".json"] = true
	}
	var timer *time.Timer
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-watcher.Events:
			if !ok {
				return
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename) == 0 || !watched[filepath.Base(ev.Name)] {
				continue
			}
			// t3 writes the file, then its contents settle: one sync per burst.
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(500*time.Millisecond, func() { s.syncT3Preferences("t3 catalog changed") })
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			s.logger.Debug("t3 cache watcher error", "error", err)
		}
	}
}

// t3CacheDir is where t3 keeps <driver>.json model caches.
func (s *Server) t3CacheDir(cfg *config.Config) string {
	if cfg.T3.CacheDir != "" {
		return cfg.T3.CacheDir
	}
	return filepath.Join(filepath.Dir(filepath.Dir(cfg.T3.Settings)), "caches")
}

// readT3Listed returns the slugs t3's cache says an instance lists, or
// nil when that is unknown (no cache, not ready, or empty).
func readT3Listed(cacheDir, driver string) []string {
	raw, err := os.ReadFile(filepath.Join(cacheDir, driver+".json"))
	if err != nil {
		return nil
	}
	var cache struct {
		Status string `json:"status"`
		Models []struct {
			Slug string `json:"slug"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &cache); err != nil || cache.Status != "ready" {
		return nil
	}
	out := make([]string, 0, len(cache.Models))
	for _, m := range cache.Models {
		if m.Slug != "" {
			out = append(out, m.Slug)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// handleT3ModelPreferences serves the per-driver payload the local sync
// writes, for t3 machines that reach hangar only through the API.
func (s *Server) handleT3ModelPreferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	cfg := s.cfg.Current()
	catalogs := s.fetchModelCatalogs(r.Context(), cfg, nil, nil)
	writeJSON(w, http.StatusOK, map[string]any{"instances": s.t3ModelPreferences(cfg, catalogs)})
}

// t3Fingerprint identifies the content a sync would write.
func t3Fingerprint(path string, want t3Preferences, listed map[string][]string) string {
	b, _ := json.Marshal(struct {
		Path   string              `json:"path"`
		Want   t3Preferences       `json:"want"`
		Listed map[string][]string `json:"listed"`
	}{path, want, listed})
	return string(b)
}

// t3WriteAtomic stages a complete file next to the original before renaming it.
func t3WriteAtomic(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".hangar-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func t3StringSlice(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func t3AnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// t3SameSet compares two lists as multisets: order is t3's business.
func t3SameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := make(map[string]int, len(a))
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		if seen[s] == 0 {
			return false
		}
		seen[s]--
	}
	return true
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func t3SortedUniq(in []string) []string {
	sort.Strings(in)
	// Always non-nil: the API payload carries [] where nothing is hidden.
	out := make([]string, 0, len(in))
	for i, s := range in {
		if i > 0 && s == in[i-1] {
			continue
		}
		out = append(out, s)
	}
	return out
}
