package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/pool"
	"github.com/imluckii/hangar/internal/provider"
)

// A single-provider key sees that provider's entire native catalog response.
// Explicit Codex negotiation also selects Codex on a multi-provider key.
func (s *Server) nativeModels(w http.ResponseWriter, r *http.Request) bool {
	keyScope := auth.KeyScope(r)
	name := ""
	for _, a := range s.cfg.Current().EnabledAccounts() {
		if len(keyScope) > 0 && !slices.Contains(keyScope, a.ID) {
			continue
		}
		if _, ok := s.providers[a.Provider]; !ok {
			continue
		}
		if name != "" && name != a.Provider {
			name = "multiple"
			break
		}
		name = a.Provider
	}
	if name == "multiple" && r.Header.Get("Anthropic-Version") != "" {
		if _, err := s.providerScope("claude", keyScope, "no claude account"); err == "" {
			name = "claude"
		}
	}
	if r.URL.Query().Has("client_version") || strings.Contains(strings.ToLower(r.Header.Get("Originator")), "codex") {
		name = "codex"
	}
	if _, ok := s.providers[name].(provider.NativeModelLister); !ok {
		return false
	}
	scope, scopeErr := s.providerScope(name, keyScope, "no account available")
	if scopeErr != "" {
		writeError(w, 503, scopeErr, "server_error")
		return true
	}
	res, err := pool.Do(s.pool, r.Context(), "", "", scope, func(ctx context.Context, p provider.Provider, a provider.Account) (*provider.Response, error) {
		return p.(provider.NativeModelLister).ListModels(ctx, a, r.URL.RawQuery, r.Header)
	})
	if err != nil {
		// The read failed (upstream error, every account cooling, no
		// account usable): the last-good catalog answers instead of
		// relaying a failure that empties the client's picker. A cold
		// failure, with nothing to serve, still relays the error verbatim.
		if s.serveLastGoodCatalog(w, name) {
			return true
		}
		s.writeUpstreamError(w, r, err)
		return true
	}
	if res.Value.StatusCode == http.StatusOK {
		resp := res.Value
		body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			if s.serveLastGoodCatalog(w, name) {
				return true
			}
			s.writeUpstreamError(w, r, err)
			return true
		}
		field, idField := "data", "id"
		if name == "codex" {
			field, idField = "models", "slug"
		}
		if models, perr := provider.CatalogModels(body, field, idField); perr == nil && len(models) > 0 {
			// keep the last-good catalog warm for the empty-upstream case
			s.cacheProviderModels(name, models)
		}
		vis := s.modelVisibility()
		filtered, err := provider.EditModelList(body, field, func(entries []json.RawMessage) []json.RawMessage {
			out := make([]json.RawMessage, 0, len(entries))
			for _, entry := range entries {
				var props map[string]json.RawMessage
				_ = json.Unmarshal(entry, &props)
				var id string
				_ = json.Unmarshal(props[idField], &id)
				if !vis.rowHidden(name, id) {
					// A native entry that publishes no context window gets the
					// operator pin, else the one the provider itself named. An
					// entry that names its own window stays byte-for-byte.
					out = append(out, withContextWindow(entry, s.effectiveContextWindow(name, id, nativeContextWindow(entry))))
				}
			}
			// an upstream that answers empty must not empty the client's
			// picker: fall back to the last-good catalog, visibility applied
			if len(out) == 0 {
				for _, m := range s.modelsCache.lastGood(name) {
					if len(m.Raw) > 0 && !vis.rowHidden(name, m.ID) {
						out = append(out, withContextWindow(json.RawMessage(m.Raw), s.effectiveContextWindow(name, m.ID, nativeContextWindow(m.Raw))))
					}
				}
			}
			return out
		})
		if err != nil {
			s.writeUpstreamError(w, r, err)
			return true
		}
		if !bytes.Equal(filtered, body) {
			resp.Header.Del("Etag")
		}
		resp.Body = io.NopCloser(bytes.NewReader(filtered))
	}
	s.copyResponse(w, r, res.Value)
	return true
}

// serveLastGoodCatalog answers a native model listing from the provider's
// last successful catalog, in that provider's own envelope, with
// visibility and context windows applied exactly as a live read gets them.
// It reports false when the provider has no last-good catalog. The reply
// carries Hangar's stale-content warning and no entity tag: the listing is
// not the vendor's current document and must not be cached as one.
func (s *Server) serveLastGoodCatalog(w http.ResponseWriter, name string) bool {
	last := s.modelsCache.lastGood(name)
	if len(last) == 0 {
		return false
	}
	vis := s.modelVisibility()
	entries := make([]json.RawMessage, 0, len(last))
	for _, m := range last {
		if vis.rowHidden(name, m.ID) {
			continue
		}
		entry := m.Raw
		if len(entry) == 0 {
			// An in-process provider without native entries (test doubles)
			// gets the same synthesized row the merged listing gives it.
			row := map[string]any{"slug": m.ID}
			if name != "codex" {
				row = map[string]any{"id": m.ID, "object": "model", "owned_by": "hangar/" + name}
			}
			raw, _ := json.Marshal(row)
			entry = raw
		}
		entries = append(entries, withContextWindow(entry, s.effectiveContextWindow(name, m.ID, nativeContextWindow(entry))))
	}
	list, err := json.Marshal(entries)
	if err != nil {
		return false
	}
	var body bytes.Buffer
	if name == "codex" {
		body.WriteString(`{"models":`)
	} else {
		body.WriteString(`{"object":"list","data":`)
	}
	body.Write(list)
	body.WriteString(`}`)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Warning", staleCatalogWarning)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
	return true
}

// Scope is a Hangar policy. Its refusal uses the selected account's native
// model-access schema and status, backed by the recorded unknown-model probes.
func (s *Server) writeModelScopeError(w http.ResponseWriter, r *http.Request, model string) bool {
	var chosen *provider.Account
	for _, a := range s.cfg.Current().EnabledAccounts() {
		if len(auth.KeyScope(r)) > 0 && !slices.Contains(auth.KeyScope(r), a.ID) {
			continue
		}
		if chosen != nil && chosen.Provider != a.Provider {
			return false
		}
		acct := provider.Account{ID: a.ID, Provider: a.Provider, AuthFile: a.AuthFile}
		chosen = &acct
	}
	if chosen == nil {
		return false
	}
	if source, ok := s.providers[chosen.Provider].(provider.ModelScopeError); ok {
		s.writeUpstreamError(w, r, source.ModelUnavailable(r.Context(), *chosen, model))
		return true
	}
	return false
}
