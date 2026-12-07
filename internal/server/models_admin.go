// models_admin.go serves the panel's model visibility surface: the
// catalog with per-row visibility state, and the full-set replace of
// models.hidden that persists through the same atomic config write every
// admin mutation uses (hot reload applies it with no restart).
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/config"
)

// modelVisibilityRow is one catalog row: the owning provider, the model
// id and whether hangar currently lists and serves it. The provider
// metadata mirrors GET /api/admin/providers so the panel shows a custom
// provider's configured label and its real activation state.
type modelVisibilityRow struct {
	modelDetails
	Provider      string `json:"provider"`
	ProviderLabel string `json:"provider_label,omitempty"`
	ProviderKind  string `json:"provider_kind"`
	Activation    string `json:"activation"`
	ID            string `json:"id"`
	Visible       bool   `json:"visible"`
}

// modelsState is the shared GET/PUT reply: every catalog row plus the
// hidden entries that no longer match any row. Those survive restarts
// (the upstream catalogs rotate), so the panel can surface and un-hide
// them instead of silently dropping them.
type modelsState struct {
	Models        []modelVisibilityRow `json:"models"`
	UnknownHidden []string             `json:"unknown_hidden"`
}

// handleAdminModels answers GET /api/admin/models.
func (s *Server) handleAdminModels(w http.ResponseWriter, r *http.Request) {
	rows, err := s.providerCatalog(r.Context())
	if err != nil {
		s.writeUpstreamError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.modelsState(rows))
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

// handleAdminModelsVisibility answers PUT /api/admin/models/visibility.
//
// Two body shapes are accepted:
//
//	{"hidden": [...]}          full-set replace (the checkbox UI's contract)
//	{"hide": [...], "show": [...]}  merge: un-hide the listed rows, hide the
//	                           rest, leaving every other entry untouched.
//
// The merge shape exists so "hide one model" cannot silently un-hide rows
// the browser never loaded. Both shapes are applied to the latest snapshot
// inside the manager's write lock, so two concurrent edits both survive, and
// the models block's context-window pins survive a visibility write: hiding
// models never erases an operator's pinned windows.
//
// The config write happens FIRST (EditChecked validates and persists
// atomically); the catalog fetch only feeds the reply, so a provider catalog
// being down no longer blocks an un-hide, and rows that could not be
// confirmed come back as unknown_hidden instead of vanishing.
func (s *Server) handleAdminModelsVisibility(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hidden *[]string `json:"hidden"`
		Hide   []string  `json:"hide"`
		Show   []string  `json:"show"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}

	replace := in.Hidden != nil
	if !replace && in.Hide == nil && in.Show == nil {
		writeError(w, http.StatusBadRequest,
			`send {"hidden": [...]} for a full replace, or {"hide": [...], "show": [...]} to merge`,
			"invalid_request_error")
		return
	}

	if _, err := s.cfg.EditChecked(func(c *config.Config) error {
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
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	s.auditAdminChange(r, auditObjectModelVisibility, auditActionUpdate, "", "hidden")

	// Best-effort catalog for the reply: the persisted write stands even
	// when a provider is unreachable; the state then reports the confirmed
	// (visible) rows it could fetch and every other hidden entry as
	// unknown_hidden.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	rows, err := s.providerCatalog(ctx)
	if err != nil {
		s.logger.Warn("models visibility saved; catalog unavailable for the reply", "error", err)
		writeJSON(w, http.StatusOK, s.modelsState(nil))
		return
	}
	writeJSON(w, http.StatusOK, s.modelsState(rows))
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

// modelsState joins catalog rows with the live hidden set. Entries that
// match no row are flagged unknown rather than dropped: the catalogs
// rotate, and an id hidden today must still be hidden when the upstream
// lists it again tomorrow.
func (s *Server) modelsState(rows []mergedModel) modelsState {
	cfg := s.cfg.Current()
	vis := modelVisibilityFromConfig(cfg)
	meta := make(map[string]providerMeta, len(rows))
	state := modelsState{Models: make([]modelVisibilityRow, 0, len(rows))}
	for _, row := range rows {
		provider, ok := meta[row.Provider]
		if !ok {
			provider = s.providerMetaFor(cfg, row.Provider)
			meta[row.Provider] = provider
		}
		// The panel's context figure follows the same precedence as the
		// listing (pin, custom pin, learned, native), even where the wire
		// keeps a built-in provider's native bytes untouched.
		details := detailsFromCatalog(s.catalogEntry(row), responsesChatPassthru(cfg, row.Provider))
		if window := s.effectiveContextWindow(row.Provider, row.ID, nativeContextWindow(row.Raw)); window > 0 {
			details.ContextWindow = window
		}
		state.Models = append(state.Models, modelVisibilityRow{
			modelDetails:  details,
			Provider:      row.Provider,
			ProviderLabel: provider.Label,
			ProviderKind:  provider.Kind,
			Activation:    provider.Activation,
			ID:            row.ID,
			Visible:       !vis.rowHidden(row.Provider, row.ID),
		})
	}
	for _, entry := range cfg.HiddenModels() {
		if !hiddenEntryMatchesCatalog(cfg, entry, rows) {
			state.UnknownHidden = append(state.UnknownHidden, entry)
		}
	}
	return state
}

// hiddenEntryMatchesCatalog reports whether a stored hidden entry names a
// catalog row, read with the shared selector grammar rather than string
// splitting.
func hiddenEntryMatchesCatalog(cfg *config.Config, entry string, rows []mergedModel) bool {
	selector, err := cfg.ParseModelSelector(entry)
	if err != nil {
		return false
	}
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
