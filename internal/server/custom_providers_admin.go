// The provider directory and the custom-provider create flow.
//
// GET /api/admin/providers is the panel's one provider list: the built-ins in
// picker order, then every configured custom id (including the legacy
// tinygrad identity) sorted lexically. POST /api/admin/providers/custom
// records a definition and its first account in ONE config revision: the key
// is probed against the provider's own /models first, staged to a 0600 auth
// file, and only then written into config.yaml. No probe side effects and no
// shared catalog are kept, and a failed config edit removes only the file
// this request staged.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/imluckii/hangar/internal/config"
	"github.com/imluckii/hangar/internal/provider"
	"github.com/imluckii/hangar/internal/provider/custom"
)

// builtinPickerOrder is the panel's built-in order. The data source for the
// set itself is config.BuiltinProviderIDs; this list only fixes the order a
// picker shows them in.
var builtinPickerOrder = []string{"codex", "claude", "grok", "opencode-go", "zai"}

// providerInfo is one row of GET /api/admin/providers, matching the panel's
// ProviderInfo type exactly.
type providerInfo struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Kind       string   `json:"kind"`
	Login      string   `json:"login"`
	Faces      []string `json:"faces"`
	Activation string   `json:"activation"`
}

// handleAdminProviders lists the provider directory: built-ins in picker
// order, then configured custom ids sorted lexically. A provider the
// configuration does not enable is still listed, with login "disabled" and
// activation "unavailable", so its history stays attributable.
func (s *Server) handleAdminProviders(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfg.Current()
	rows := make([]providerInfo, 0, len(builtinPickerOrder)+1)
	for _, id := range builtinPickerOrder {
		rows = append(rows, s.providerDirectoryRow(cfg, id))
	}
	for _, id := range s.customProviderOrder() {
		rows = append(rows, s.providerDirectoryRow(cfg, id))
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": rows})
}

// providerDirectoryRow projects one provider into the directory shape.
func (s *Server) providerDirectoryRow(cfg *config.Config, id string) providerInfo {
	meta := s.providerMetaFor(cfg, id)
	return providerInfo{
		ID:         id,
		Label:      meta.Label,
		Kind:       meta.Kind,
		Login:      s.providerLoginKind(cfg, id),
		Faces:      s.providerFaces(id),
		Activation: meta.Activation,
	}
}

// providerLoginKind is how a provider's accounts are added: a device flow, a
// pasted key, or not at all. A provider with no live client cannot start a
// login yet (a pending restart or an unavailable configuration), so it reads
// "disabled"; the row's activation says which of the two it is.
func (s *Server) providerLoginKind(cfg *config.Config, id string) string {
	if _, active := s.providers[id]; !active {
		return "disabled"
	}
	if _, ok := cfg.EffectiveCustomProviders()[id]; ok {
		return "key"
	}
	switch id {
	case "codex", "claude", "grok":
		return "device"
	}
	return "key"
}

// providerFaces lists the API faces a provider can serve, using the same
// capability rule the request path uses. A provider that cannot serve a face
// must not advertise it in the picker.
func (s *Server) providerFaces(id string) []string {
	faces := make([]string, 0, 3)
	if s.faceCapable(id, provider.FaceChatCompletions) {
		faces = append(faces, "chat")
	}
	if s.faceCapable(id, provider.FaceResponses) {
		faces = append(faces, "responses")
	}
	if s.faceCapable(id, provider.FaceMessages) {
		faces = append(faces, "messages")
	}
	return faces
}

// providerLoginProblem returns the invalid_request_error text when a known
// provider cannot start a login in this process, or "" when it can (an
// unknown id keeps the caller's own message). Runtime metadata is the
// authority: a registered client can log in even in a test or a deliberate
// hand-built stack; a provider with no client is unavailable when the
// configuration also leaves it off, and pending a restart otherwise.
func (s *Server) providerLoginProblem(id string) string {
	cfg := s.cfg.Current()
	if !cfg.KnownProvider(id) {
		return ""
	}
	if _, active := s.providers[id]; active {
		return ""
	}
	if !cfg.ProviderEnabled(id) {
		return "Provider unavailable in this configuration"
	}
	return fmt.Sprintf("provider %q is recorded but not active yet; run sudo systemctl restart hangar (or restart the foreground process)", id)
}

// customProviderHost renders a custom provider's upstream host for display:
// host alone on the scheme's default port, host:port otherwise. A registered
// client's own answer wins; a pending definition is parsed from its base URL.
func (s *Server) customProviderHost(id string, def config.CustomProvider) string {
	if prov, ok := s.providers[id]; ok {
		if withHost, ok := prov.(interface{ BaseHost() string }); ok {
			if host := withHost.BaseHost(); host != "" {
				return host
			}
		}
	}
	u, err := url.Parse(def.BaseURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host, port := u.Hostname(), u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		return host
	}
	return host + ":" + port
}

// customProviderClient is the part of a custom provider client the create
// flow needs. It is a variable seam so tests can exercise the handler without
// a public HTTPS upstream; production always builds custom.New.
type customProviderClient interface {
	ProbeCatalog(ctx context.Context, apiKey string) ([]provider.Model, error)
	AuthPath(label string) string
}

var newCustomProviderClient = func(id string, def config.CustomProvider, dataDir string) customProviderClient {
	return custom.New(id, def, dataDir)
}

// errProviderConflict aborts an EditChecked when another revision already
// owns the provider id or the account id.
var errProviderConflict = errors.New("provider or account id already exists")

// customProviderCreate is the POST body.
type customProviderCreate struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	BaseURL string   `json:"base_url"`
	APIKey  string   `json:"api_key"`
	Auth    string   `json:"auth"`
	Models  []string `json:"models"`
}

// customProviderCreated is the 201 reply. account_id equals the provider id
// because the first account keeps the provider's own identity.
type customProviderCreated struct {
	ID             string   `json:"id"`
	AccountID      string   `json:"account_id"`
	ModelCount     int      `json:"model_count"`
	Activation     string   `json:"activation"`
	RestartReasons []string `json:"restart_reasons,omitempty"`
}

// handleAdminCustomProviderCreate records one operator-defined provider and
// its first account. Order is deliberate: validate, probe, stage the 0600
// credential, then one revision-safe config edit. Every upstream/key
// rejection answers 422 and writes nothing.
func (s *Server) handleAdminCustomProviderCreate(w http.ResponseWriter, r *http.Request) {
	var in customProviderCreate
	if err := decodeJSONStrict(w, r, io.LimitReader(r.Body, 1<<20), &in); err != nil {
		return
	}
	id := strings.TrimSpace(in.ID)
	if err := config.ValidateCustomProviderID(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = id
	}
	key := strings.TrimSpace(in.APIKey)
	def := config.CustomProvider{
		Label:   label,
		BaseURL: strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"),
		Auth:    strings.ToLower(strings.TrimSpace(in.Auth)),
		Models:  normalizeCustomModels(in.Models),
	}
	if err := def.Validate(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	if key == "" {
		writeError(w, http.StatusBadRequest, "api_key: must not be empty", "invalid_request_error")
		return
	}

	cfg := s.cfg.Current()
	// Pre-check on the current snapshot for a fast, honest 409 before any
	// network work; EditChecked re-checks on the locked draft.
	if cfg.KnownProvider(id) || accountExists(cfg, id) {
		writeError(w, http.StatusConflict, customProviderConflictMessage(id), "conflict_error")
		return
	}

	client := newCustomProviderClient(id, def, cfg.DataDir)
	probeCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	models, err := client.ProbeCatalog(probeCtx, key)
	if err != nil {
		// Upstream refusal (bad key, unknown endpoint, non-HTTPS, private
		// destination, unreadable catalog) is the caller's address/key
		// problem: 422, and nothing was written.
		writeError(w, http.StatusUnprocessableEntity, customProbeMessage(err), "upstream_error")
		return
	}

	authPath := client.AuthPath(label)
	if err := custom.StageAuth(authPath, custom.NewAuth(id, key, label)); err != nil {
		if errors.Is(err, fs.ErrExist) {
			writeError(w, http.StatusConflict, customProviderConflictMessage(id), "conflict_error")
			return
		}
		writeError(w, http.StatusInternalServerError, "store credential: "+err.Error(), "server_error")
		return
	}

	before := s.cfg.Current()
	after, err := s.cfg.EditChecked(func(c *config.Config) error {
		if _, exists := c.CustomProviders[id]; exists || accountExists(c, id) {
			return errProviderConflict
		}
		if c.CustomProviders == nil {
			c.CustomProviders = make(map[string]config.CustomProvider, 1)
		}
		c.CustomProviders[id] = def
		c.Accounts = append(c.Accounts, config.Account{
			ID:       id,
			Provider: id,
			Label:    label,
			AuthFile: authPath,
		})
		return nil
	})
	if err != nil {
		// Only the file this request staged is removed; an existing account
		// file is never touched.
		_ = custom.DiscardAuth(authPath)
		if errors.Is(err, errProviderConflict) {
			writeError(w, http.StatusConflict, customProviderConflictMessage(id), "conflict_error")
			return
		}
		writeError(w, http.StatusInternalServerError, "save config: "+err.Error(), "server_error")
		return
	}

	// Two durable objects landed in one revision: the provider definition
	// (a settings section) and its first account.
	diff := config.DiffReloads(before, after)
	s.auditAdminChange(r, auditObjectSettings, auditActionUpdate, "", diff.ChangedSections...)
	s.auditAdminChange(r, auditObjectAccount, auditActionCreate, id, "provider", "label")

	writeJSON(w, http.StatusCreated, customProviderCreated{
		ID:             id,
		AccountID:      id,
		ModelCount:     len(models),
		Activation:     s.providerMetaFor(after, id).Activation,
		RestartReasons: config.RestartReasons(before, after),
	})
}

// accountExists reports whether an account id is configured. The create flow
// uses the provider id as the first account id, so the two namespaces must
// not collide.
func accountExists(cfg *config.Config, id string) bool {
	_, ok := cfg.AccountByID(id)
	return ok
}

func customProviderConflictMessage(id string) string {
	return fmt.Sprintf("a provider or account with id %q already exists", id)
}

// maxProbeMessageRunes bounds the reason shown in the form. The upstream
// body is never included; the client's errors are status/host text only.
const maxProbeMessageRunes = 300

func customProbeMessage(err error) string {
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return "the provider did not accept this URL and key"
	}
	if utf8.RuneCountInString(msg) > maxProbeMessageRunes {
		msg = string([]rune(msg)[:maxProbeMessageRunes])
	}
	return msg
}

// normalizeCustomModels trims ids, drops empties and keeps the first
// occurrence. The config layer repeats this, so a stored definition and the
// probe see the same list.
func normalizeCustomModels(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, id := range in {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// decodeJSONStrict decodes one JSON value and refuses unknown fields and
// trailing data, so a typo in the create body cannot be silently ignored.
func decodeJSONStrict(w http.ResponseWriter, r *http.Request, body io.Reader, v any) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error(), "invalid_request_error")
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body: unexpected trailing data", "invalid_request_error")
		return errors.New("trailing JSON data")
	}
	return nil
}
