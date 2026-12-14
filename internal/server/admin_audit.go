package server

// Admin audit trail (logging contract row admin_change).
//
// Every successful, durable admin state change records exactly one
// `admin_change` event: who performed it (the auth source actually used at
// the guard), what kind of object, which action, which stable object id and
// the approved field names that changed. Failed attempts, validation
// refusals and no-ops record nothing, so a success line always means the
// change landed.
//
// The event never carries values: no key material, no password, no auth-file
// contents, no config text. Actor names the auth source only; it is not a
// claim of individual identity.

import (
	"net/http"
	"sort"

	"github.com/imluckii/hangar/internal/auth"
	"github.com/imluckii/hangar/internal/config"
)

// Audit actors: the auth source that let the change in.
const (
	auditActorSession     = "session"
	auditActorGateway     = "gateway"
	auditActorBootstrap   = "bootstrap"
	auditActorConsumerKey = "consumer_key"
	auditActorEnrollToken = "enroll_token"
)

// Audit objects: the thing that changed.
const (
	auditObjectKey             = "key"
	auditObjectAccount         = "account"
	auditObjectRouting         = "routing"
	auditObjectSettings        = "settings"
	auditObjectPassword        = "password"
	auditObjectAdminAuth       = "admin_auth"
	auditObjectModelVisibility = "model_visibility"
	auditObjectEnrollToken     = "enroll_token"
	auditObjectEnvironment     = "environment"
	auditObjectCooldown        = "cooldown"
	auditObjectUpdate          = "update"
)

// Audit actions.
const (
	auditActionCreate  = "create"
	auditActionUpdate  = "update"
	auditActionDelete  = "delete"
	auditActionPause   = "pause"
	auditActionResume  = "resume"
	auditActionRotate  = "rotate"
	auditActionClear   = "clear"
	auditActionEnroll  = "enroll"
	auditActionRequest = "request"
)

// maxAuditFields bounds changed_fields; anything past it is dropped.
const maxAuditFields = 32

// auditActor resolves the auth source used by this request. It follows the
// guard order: a consumer key request first, then an admin session, then the
// gateway trust header, then the open first-run bootstrap state.
func (s *Server) auditActor(r *http.Request) string {
	if r == nil {
		return auditActorSession
	}
	if auth.KeyName(r) != "" {
		return auditActorConsumerKey
	}
	cfg := s.cfg.Current()
	if cookie, err := r.Cookie(auth.AdminSessionCookie); err == nil && s.sessions != nil && s.sessions.Valid(cookie.Value) {
		return auditActorSession
	}
	if auth.GatewayTrusted(cfg, r) {
		return auditActorGateway
	}
	if cfg.Admin.PasswordHash == "" && cfg.Admin.AuthMode != config.AuthModeGateway {
		return auditActorBootstrap
	}
	// The route guard already admitted the request; a session that expired
	// between the guard and the handler still identifies the session path.
	return auditActorSession
}

// auditAdminChange records one successful admin change for the request that
// caused it. changed holds the approved field names that actually changed;
// it is deduplicated, sorted and capped.
func (s *Server) auditAdminChange(r *http.Request, object, action, objectID string, changed ...string) {
	actor := s.auditActor(r)
	requestID := ""
	if r != nil {
		requestID = requestIDFromContext(r.Context())
	}
	s.auditRecord(actor, requestID, object, action, objectID, changed)
}

// auditAdminChangeAs is auditAdminChange with an explicit actor for paths
// whose guard is not the admin guard (an enroll burns a token).
func (s *Server) auditAdminChangeAs(actor string, r *http.Request, object, action, objectID string, changed ...string) {
	requestID := ""
	if r != nil {
		requestID = requestIDFromContext(r.Context())
	}
	s.auditRecord(actor, requestID, object, action, objectID, changed)
}

// auditRecord emits the admin_change event. An update/pause/resume/rotate/
// clear with no changed field is a no-op and is not recorded as a success;
// creates, deletes and enrolls are recorded unconditionally because the
// durable object itself is the change.
func (s *Server) auditRecord(actor, requestID, object, action, objectID string, changed []string) {
	if actor == "" {
		actor = auditActorSession
	}
	fields := normalizeAuditFields(changed)
	switch action {
	case auditActionUpdate, auditActionPause, auditActionResume, auditActionRotate, auditActionClear:
		if len(fields) == 0 {
			return // no durable change to report
		}
	}
	s.logger.Info("admin_change",
		"request_id", requestID,
		"actor", actor,
		"object", object,
		"action", action,
		"object_id", objectID,
		"changed_fields", fields,
	)
}

// auditLoginComplete records the account a completed login/key flow added.
// The login goroutine has no request of its own, so the caller passes the
// actor and request id captured at login start.
func (s *Server) auditLoginComplete(actor, requestID, accountID string) {
	s.auditRecord(actor, requestID, auditObjectAccount, auditActionCreate, accountID, nil)
}

// auditLoginReauth records refreshed credentials on an existing account.
// changed names only approved metadata fields ("credentials", optionally
// "auth_file" or "cooldown"), never secret values.
func (s *Server) auditLoginReauth(actor, requestID, accountID string, changed ...string) {
	if len(changed) == 0 {
		changed = []string{"credentials"}
	}
	s.auditRecord(actor, requestID, auditObjectAccount, auditActionRotate, accountID, changed)
}

// normalizeAuditFields sorts, deduplicates and caps the approved field names.
func normalizeAuditFields(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, name := range in {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	if len(out) > maxAuditFields {
		out = out[:maxAuditFields]
	}
	return out
}

// auditPair is one "did this field change" answer.
type auditPair struct {
	name    string
	changed bool
}

// auditPairOf builds a pair from two comparable values.
func auditPairOf[T comparable](name string, before, after T) auditPair {
	return auditPair{name: name, changed: before != after}
}

// auditFields lists the names whose pair reports a change.
func auditFields(pairs ...auditPair) []string {
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		if p.changed {
			out = append(out, p.name)
		}
	}
	return out
}

// routingAuditFields names the routing fields that actually changed.
func routingAuditFields(before, after config.Routing) []string {
	return auditFields(
		auditPairOf("strategy", before.Strategy, after.Strategy),
		auditPairOf("session_affinity", before.SessionAffinity, after.SessionAffinity),
		auditPairOf("affinity_ttl", before.AffinityTTL.D(), after.AffinityTTL.D()),
		auditPairOf("earliest_limit_reset", before.ReportsEarliestReset(), after.ReportsEarliestReset()),
		auditPair{name: "account_order", changed: !auditSlicesEqual(before.AccountOrder, after.AccountOrder)},
		auditPairOf("failover.max_attempts", before.Failover.MaxAttempts, after.Failover.MaxAttempts),
		auditPairOf("failover.cooldown", before.Failover.Cooldown.D(), after.Failover.Cooldown.D()),
		auditPair{name: "failover.transient_statuses", changed: !auditSlicesEqual(before.Failover.TransientStatuses, after.Failover.TransientStatuses)},
		auditPairOf("failover.hold_throttle.enabled", before.Failover.HoldThrottle.Enabled, after.Failover.HoldThrottle.Enabled),
		auditPairOf("failover.hold_throttle.max_wait", before.Failover.HoldThrottle.MaxWait.D(), after.Failover.HoldThrottle.MaxWait.D()),
	)
}

// keyAuditFields names the key fields that actually changed.
func keyAuditFields(before, after config.APIKey) []string {
	return auditFields(
		auditPairOf("disabled", before.Disabled, after.Disabled),
		auditPairOf("rpm", before.RPM, after.RPM),
		auditPair{name: "accounts", changed: !auditSlicesEqual(before.Accounts, after.Accounts)},
	)
}

// auditSlicesEqual compares two slices by content, treating nil and empty as
// equal: config normalization turns absent lists into empty ones, and that
// must not read as an operator edit.
func auditSlicesEqual[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
