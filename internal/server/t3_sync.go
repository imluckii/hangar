package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/imluckii/hangar/internal/config"
)

// T3 Code is the picker hangar's models reach agents through. It hides
// models natively: settings.json -> providerModelPreferences.<instance>.
// hiddenModels, hot-reloaded into the picker and the agents' model list
// with no restart. Hangar mirrors its hidden-model list into that file
// (and serves the same payload on /v1/t3-model-preferences for machines
// it cannot write to), so one toggle on the panel is the only place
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
// missing here is served under its own name (tinygrad -> tinygrad/...).
// The t3.opencode_blocks config key overrides individual entries.
var defaultOpencodeBlocks = map[string]string{
	"zai":         "zai-coding-plan",
	"opencode-go": "opencode-go-relay",
}

// t3InstancePreferences is what hangar owns in one t3 instance's
// providerModelPreferences record.
type t3InstancePreferences struct {
	// Hidden lists the model slugs hangar hides on this instance.
	Hidden []string `json:"hidden"`
	// OwnedPrefixes (opencode only): every slug under one of these
	// prefixes belongs to a hangar-fronted provider, so whoever applies
	// Hidden drops its previous hangar entries under them first and the
	// user's own hides elsewhere survive. Without prefixes the list is
	// replaced wholesale: a bare-id driver has no other models to keep.
	OwnedPrefixes []string `json:"owned_prefixes,omitempty"`
}

// t3Preferences is keyed by t3 driver kind, not instance id: a user may
// name an instance anything; the driver decides what its slugs look like.
type t3Preferences map[string]t3InstancePreferences

// opencodeBlockFor resolves the opencode slug prefix for a hangar provider,
// or "" when opencode does not front it. The subscription providers behind
// t3's own drivers (codex, grok, claude) are not fronted unless the config
// says so: those models reach t3 through their own instance, and a codex/
// prefix in the opencode instance would belong to some other codex block.
func opencodeBlockFor(cfg *config.Config, providerName string) string {
	if b, ok := cfg.T3.OpencodeBlocks[providerName]; ok && b != "" {
		return b
	}
	if b, ok := defaultOpencodeBlocks[providerName]; ok {
		return b
	}
	for _, driverProvider := range t3DriverProviders {
		if driverProvider == providerName {
			return ""
		}
	}
	return providerName
}

// t3ModelPreferences derives every managed driver's hidden slugs from the
// hidden-model list alone. No upstream call is involved, so a provider
// outage can never hide or reveal anything. Qualified entries
// ("zai/glm-5.3") hit one provider; a bare entry hides that id on every
// provider that has an account.
func (s *Server) t3ModelPreferences() t3Preferences {
	cfg := s.cfg.Current()
	providers := make([]string, 0, len(s.providers))
	for name := range s.providers {
		providers = append(providers, name)
	}
	sort.Strings(providers)

	byProvider := map[string][]string{}
	var bare []string
	for _, entry := range cfg.HiddenModels() {
		if p, id, ok := strings.Cut(entry, "/"); ok && p != "" && id != "" {
			byProvider[p] = append(byProvider[p], id)
			continue
		}
		if entry != "" {
			bare = append(bare, entry)
		}
	}
	hiddenFor := func(p string) []string {
		return t3SortedUniq(append(append([]string(nil), byProvider[p]...), bare...))
	}

	out := t3Preferences{}
	var slugs, prefixes []string
	for _, p := range providers {
		block := opencodeBlockFor(cfg, p)
		if block == "" {
			continue
		}
		prefixes = append(prefixes, block+"/")
		for _, id := range hiddenFor(p) {
			slugs = append(slugs, block+"/"+id)
		}
	}
	out["opencode"] = t3InstancePreferences{Hidden: t3SortedUniq(slugs), OwnedPrefixes: t3SortedUniq(prefixes)}
	for driver, p := range t3DriverProviders {
		out[driver] = t3InstancePreferences{Hidden: hiddenFor(p)}
	}
	return out
}

// applyT3Hidden merges hangar's hidden set into an instance's current list.
// Under the owned prefixes hangar is the truth; elsewhere the user's own
// hides stay. Without prefixes (bare-id drivers) the whole list is
// hangar's, because those instances list nothing hangar does not own.
func applyT3Hidden(current []string, want t3InstancePreferences) []string {
	if len(want.OwnedPrefixes) == 0 {
		return append([]string(nil), want.Hidden...)
	}
	out := make([]string, 0, len(current)+len(want.Hidden))
	for _, slug := range current {
		owned := false
		for _, prefix := range want.OwnedPrefixes {
			if strings.HasPrefix(slug, prefix) {
				owned = true
				break
			}
		}
		if !owned {
			out = append(out, slug)
		}
	}
	return t3SortedUniq(append(out, want.Hidden...))
}

// syncT3Preferences mirrors the hidden set into the t3 settings file.
// Best effort: a missing or malformed file is logged and skipped - hangar
// never breaks t3 over this. Only managed instances' hiddenModels change;
// modelOrder and every other setting stay as t3 wrote them. A sync with
// nothing to change writes nothing, so t3's watcher stays quiet.
func (s *Server) syncT3Preferences(reason string) {
	s.t3Mu.Lock()
	defer s.t3Mu.Unlock()
	cfg := s.cfg.Current()
	if cfg.T3.Settings == "" {
		return
	}
	want := s.t3ModelPreferences()
	fp := t3Fingerprint(cfg.T3.Settings, want)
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
		next := applyT3Hidden(current, wantInst)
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
	s.logger.Info("t3 model preferences synced", "reason", reason, "path", path, "instances", changed)
}

// handleT3ModelPreferences serves the per-driver payload the local sync
// writes, for t3 machines that reach hangar only through the API.
func (s *Server) handleT3ModelPreferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"instances": s.t3ModelPreferences()})
}

// t3Fingerprint identifies the content a sync would write.
func t3Fingerprint(path string, want t3Preferences) string {
	b, _ := json.Marshal(struct {
		Path string        `json:"path"`
		Want t3Preferences `json:"want"`
	}{path, want})
	return string(b)
}

// t3WriteAtomic replaces the settings file through a temp file in the same
// directory and a rename, so t3's watcher never reads a half-written file.
func t3WriteAtomic(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".hangar-tmp")
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
