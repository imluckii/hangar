// models_admin.go serves the panel's model visibility surface: the
// catalog with per-row visibility state, and the full-set replace of
// models.hidden that persists through the same atomic config write every
// admin mutation uses (hot reload applies it with no restart).
package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/imluckii/hangar/internal/config"
)

// modelVisibilityRow is one catalog row: the owning provider, the model
// id and whether hangar currently lists and serves it.
type modelVisibilityRow struct {
	modelDetails
	Provider string `json:"provider"`
	ID       string `json:"id"`
	Visible  bool   `json:"visible"`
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

// validateHiddenEntries checks one hidden-entry list (qualified
// "provider/model" or bare id) before anything is written.
func validateHiddenEntries(field string, entries []string) string {
	for i, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return fmt.Sprintf("%s[%d]: must not be empty", field, i)
		}
		if prov, id, ok := strings.Cut(entry, "/"); ok {
			if id == "" {
				return fmt.Sprintf("%s[%d]: missing model id after %q", field, i, prov)
			}
			if !config.IsKnownProvider(prov) {
				return fmt.Sprintf("%s[%d]: unknown provider %q (want codex, claude, grok, opencode-go or zai)", field, i, prov)
			}
		}
	}
	return ""
}

// handleAdminModelsVisibility answers PUT /api/admin/models/visibility.
//
// Two body shapes are accepted:
//
//	{"hidden": [...]}          full-set replace (the checkbox UI's contract)
//	{"hide": [...], "show": [...}]  merge: un-hide the listed rows, hide the
//	                           rest, leaving every other entry untouched.
//
// The merge shape exists so "hide one model" cannot silently un-hide rows
// the browser never loaded. The config write happens FIRST (Edit validates
// and persists atomically); the catalog fetch only feeds the reply, so a
// provider catalog being down no longer blocks an un-hide, and rows that
// could not be confirmed come back as unknown_hidden instead of vanishing.
func (s *Server) handleAdminModelsVisibility(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hidden *[]string `json:"hidden"`
		Hide   []string  `json:"hide"`
		Show   []string  `json:"show"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}

	var applied []string
	replace := in.Hidden != nil
	if replace {
		if msg := validateHiddenEntries("hidden", *in.Hidden); msg != "" {
			writeError(w, http.StatusBadRequest, msg, "invalid_request_error")
			return
		}
		applied = *in.Hidden
	} else {
		if msg := validateHiddenEntries("hide", in.Hide); msg != "" {
			writeError(w, http.StatusBadRequest, msg, "invalid_request_error")
			return
		}
		if msg := validateHiddenEntries("show", in.Show); msg != "" {
			writeError(w, http.StatusBadRequest, msg, "invalid_request_error")
			return
		}
		if in.Hide == nil && in.Show == nil {
			writeError(w, http.StatusBadRequest,
				`send {"hidden": [...]} for a full replace, or {"hide": [...], "show": [...]} to merge`,
				"invalid_request_error")
			return
		}
		applied = mergeHidden(s.cfg.Current().HiddenModels(), in.Hide, in.Show)
	}

	// Full-set replace: an empty list drops the models block. Edit
	// normalizes (trim, dedupe, sort) and validates before the atomic
	// write, so a bad entry never reaches config.yaml.
	if _, err := s.cfg.Edit(func(c *config.Config) {
		if len(applied) == 0 {
			c.Models = nil
			return
		}
		c.Models = &config.Models{Hidden: applied}
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}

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
	vis := s.modelVisibility()
	state := modelsState{Models: make([]modelVisibilityRow, 0, len(rows))}
	known := make(map[string]bool, len(rows)*2)
	for _, row := range rows {
		state.Models = append(state.Models, modelVisibilityRow{
			// The panel's context figure: the native entry, plus the
			// operator pin or the learned window when it publishes none.
			modelDetails: detailsFromCatalog(s.catalogEntry(row)),
			Provider:     row.Provider,
			ID:           row.ID,
			Visible:      !vis.rowHidden(row.Provider, row.ID),
		})
		known[row.Provider+"/"+row.ID] = true
		known[row.ID] = true // bare entries match any provider's row
	}
	for _, entry := range s.cfg.Current().HiddenModels() {
		if !known[entry] {
			state.UnknownHidden = append(state.UnknownHidden, entry)
		}
	}
	return state
}
