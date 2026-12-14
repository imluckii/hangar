package config

import (
	"context"
	"log/slog"
	"reflect"
	"sort"
	"time"
)

// Reload audit event names and failure reasons. They are the logger message
// and field values from the release logging contract: no config values, no
// parse excerpts, one event per reload attempt.
const (
	eventConfigReload       = "config_reload"
	eventConfigReloadFailed = "config_reload_failed"

	reloadFailureInvalid = "invalid_config"
	reloadFailureRead    = "read_failed"

	maxReloadAuditList = 32
)

// ReloadDiff is the observable shape of one config reload. Every list is
// sorted so log output does not depend on map iteration order.
type ReloadDiff struct {
	ChangedSections []string
	AddedIDs        []string
	RemovedIDs      []string
	RestartRequired []string
	Meaningful      bool
}

// RestartReasons lists the sections the running process cannot adopt without
// a restart: the listener, data path, retention sweep and provider clients.
// The log level is not one of them: the watcher applies it through the
// registered level control. It is the shared predicate behind the panel's
// restart banner and the config_reload log event. Custom-provider definitions
// count as providers.
func RestartReasons(before, after *Config) []string {
	if before == nil || after == nil {
		return nil
	}
	var reasons []string
	if before.Server.Bind != after.Server.Bind {
		reasons = append(reasons, "server.bind")
	}
	if before.DataDir != after.DataDir {
		reasons = append(reasons, "data_dir")
	}
	if before.Usage.Retention.D() != after.Usage.Retention.D() {
		reasons = append(reasons, "usage.retention")
	}
	if !reflect.DeepEqual(before.Providers, after.Providers) ||
		!reflect.DeepEqual(before.EffectiveCustomProviders(), after.EffectiveCustomProviders()) {
		reasons = append(reasons, "providers")
	}
	sort.Strings(reasons)
	return capStrings(reasons, maxReloadAuditList)
}

// NormalizeLogLevel maps a configured level to the boot logger's level name.
// The second result is false for an unrecognized value, which keeps today's
// behaviour of falling back to info and warning the operator.
func NormalizeLogLevel(level string) (string, bool) {
	switch level {
	case "debug":
		return "debug", true
	case "", "info":
		return "info", true
	case "warn":
		return "warn", true
	case "error":
		return "error", true
	default:
		return "info", false
	}
}

// DiffReloads computes the audit fields for a successful load. Volatile key
// last-used timestamps are ignored: they are metadata churn, not a config
// change.
func DiffReloads(before, after *Config) ReloadDiff {
	var out ReloadDiff
	if before == nil || after == nil {
		return out
	}

	if !reflect.DeepEqual(before.Server, after.Server) {
		out.ChangedSections = append(out.ChangedSections, "server")
	}
	if !reflect.DeepEqual(before.Admin, after.Admin) {
		out.ChangedSections = append(out.ChangedSections, "admin")
	}
	if before.DataDir != after.DataDir {
		out.ChangedSections = append(out.ChangedSections, "data_dir")
	}
	if before.LogLevel != after.LogLevel {
		out.ChangedSections = append(out.ChangedSections, "log_level")
	}
	if !reflect.DeepEqual(before.Accounts, after.Accounts) {
		out.ChangedSections = append(out.ChangedSections, "accounts")
	}
	if !reflect.DeepEqual(before.Routing, after.Routing) {
		out.ChangedSections = append(out.ChangedSections, "routing")
	}
	if !apiKeysEqual(before.APIKeys, after.APIKeys) {
		out.ChangedSections = append(out.ChangedSections, "api_keys")
	}
	if !reflect.DeepEqual(before.Usage, after.Usage) {
		out.ChangedSections = append(out.ChangedSections, "usage")
	}
	if !reflect.DeepEqual(before.Providers, after.Providers) {
		out.ChangedSections = append(out.ChangedSections, "providers")
	}
	if !reflect.DeepEqual(before.CustomProviders, after.CustomProviders) {
		out.ChangedSections = append(out.ChangedSections, "custom_providers")
	}
	if !reflect.DeepEqual(before.Models, after.Models) {
		out.ChangedSections = append(out.ChangedSections, "models")
	}
	if !sameUpdates(before.Updates, after.Updates) {
		out.ChangedSections = append(out.ChangedSections, "updates")
	}
	if !reflect.DeepEqual(before.T3, after.T3) {
		out.ChangedSections = append(out.ChangedSections, "t3")
	}

	beforeIDs := stableConfigIDs(before)
	afterIDs := stableConfigIDs(after)
	for id := range afterIDs {
		if !beforeIDs[id] {
			out.AddedIDs = append(out.AddedIDs, id)
		}
	}
	for id := range beforeIDs {
		if !afterIDs[id] {
			out.RemovedIDs = append(out.RemovedIDs, id)
		}
	}

	sort.Strings(out.ChangedSections)
	sort.Strings(out.AddedIDs)
	sort.Strings(out.RemovedIDs)
	out.ChangedSections = capStrings(out.ChangedSections, maxReloadAuditList)
	out.AddedIDs = capStrings(out.AddedIDs, maxReloadAuditList)
	out.RemovedIDs = capStrings(out.RemovedIDs, maxReloadAuditList)
	out.RestartRequired = RestartReasons(before, after)
	out.Meaningful = len(out.ChangedSections) > 0
	return out
}

func apiKeysEqual(a, b []APIKey) bool {
	if len(a) != len(b) {
		return false
	}
	ac := append([]APIKey(nil), a...)
	bc := append([]APIKey(nil), b...)
	for i := range ac {
		ac[i].LastUsed = time.Time{}
		bc[i].LastUsed = time.Time{}
	}
	return reflect.DeepEqual(ac, bc)
}

func stableConfigIDs(c *Config) map[string]bool {
	out := make(map[string]bool, len(c.Accounts)+len(c.APIKeys))
	for _, account := range c.Accounts {
		out["account:"+account.ID] = true
	}
	for _, key := range c.APIKeys {
		out["key:"+key.Name] = true
	}
	return out
}

func capStrings(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[:n]
}

func (m *Manager) logReload(before, after *Config, changed bool) {
	diff := DiffReloads(before, after)
	level := slog.LevelDebug
	if changed && diff.Meaningful {
		level = slog.LevelInfo
	}
	m.logger.Log(context.Background(), level, eventConfigReload,
		"changed_sections", diff.ChangedSections,
		"added_ids", diff.AddedIDs,
		"removed_ids", diff.RemovedIDs,
		"restart_required", diff.RestartRequired,
	)
	if before != nil && before.LogLevel != after.LogLevel {
		if _, ok := NormalizeLogLevel(after.LogLevel); !ok {
			// The handler level is built once at boot; say so once per
			// change and do not echo the configured value.
			m.logger.Warn("unrecognized log_level; using info until restart")
		}
	}
}

func (m *Manager) logReloadFailed(reason string) {
	m.logger.Warn(eventConfigReloadFailed, "reason", reason)
}
