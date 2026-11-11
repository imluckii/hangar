// models_admin.go serves the panel's model visibility surface: the
// catalog with per-row visibility state, and the full-set replace of
// models.hidden that persists through the same atomic config write every
// admin mutation uses (hot reload applies it with no restart).
package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"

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

// handleAdminModelsVisibility answers PUT /api/admin/models/visibility:
// {"hidden": [...]} replaces the whole hidden set (atomic, idempotent —
// the checkbox UI just sends what it shows). Entries are qualified
// "provider/model"; bare ids are accepted for hand-written configs.
func (s *Server) handleAdminModelsVisibility(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Hidden []string `json:"hidden"`
	}
	if err := decodeJSON(w, r, io.LimitReader(r.Body, 64<<10), &in); err != nil {
		return
	}
	for i, entry := range in.Hidden {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("hidden[%d]: must not be empty", i), "invalid_request_error")
			return
		}
		if prov, id, ok := strings.Cut(entry, "/"); ok {
			if id == "" {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("hidden[%d]: missing model id after %q", i, prov), "invalid_request_error")
				return
			}
			if !config.IsKnownProvider(prov) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("hidden[%d]: unknown provider %q (want codex, claude, grok or opencode-go)", i, prov), "invalid_request_error")
				return
			}
		}
	}

	rows, err := s.providerCatalog(r.Context())
	if err != nil {
		s.writeUpstreamError(w, r, err)
		return
	}

	// Full-set replace: an empty list drops the models block. Edit
	// normalizes (trim, dedupe, sort) and validates before the atomic
	// write, so a bad entry never reaches config.yaml.
	if _, err := s.cfg.Edit(func(c *config.Config) {
		if len(in.Hidden) == 0 {
			c.Models = nil
			return
		}
		c.Models = &config.Models{Hidden: in.Hidden}
	}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	writeJSON(w, http.StatusOK, s.modelsState(rows))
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
			modelDetails: detailsFromCatalog(row.Raw),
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
