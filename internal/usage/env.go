package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Environments + enroll tokens: the connect (t3-connect-style machine
// onboarding) persistence. Environments are machines that enrolled via a
// single-use token and received their own consumer key (env-<name>); enroll
// tokens are hashed, expire fast and burn on first use.

// ErrEnvNotFound marks operations on ids (or key names) no row matches.
var ErrEnvNotFound = errors.New("usage: environment not found")

// ErrEnrollTokenNotFound marks a token hash no row matches.
var ErrEnrollTokenNotFound = errors.New("usage: enroll token not found")

// ErrEnrollTokenSpent marks a token that was already used or expired.
var ErrEnrollTokenSpent = errors.New("usage: enroll token already used or expired")

// Environment is one enrolled connect machine. KeyName references the
// consumer key store (config.yaml); the key is the machine's only secret.
type Environment struct {
	ID            int64     `json:"id"`
	Name          string    `json:"name"`
	KeyName       string    `json:"key_name"`
	Mode          string    `json:"mode"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	ClientVersion string    `json:"client_version"`
	Platform      string    `json:"platform"`
	CreatedAt     time.Time `json:"created_at"`
}

// EnvironmentWithUsage is the admin list row: the environment joined with
// per-key usage aggregates from the requests table plus live key state.
type EnvironmentWithUsage struct {
	Environment
	Requests      int64      `json:"requests"`
	LastRequestAt *time.Time `json:"last_request_at"`
	KeyDisabled   bool       `json:"key_disabled"`
}

// EnrollToken is the admin view of one enrollment token. The raw token is
// shown exactly once at mint time; only the hash is stored.
type EnrollToken struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// EnvStore is the connect persistence consumed by the admin API and the
// public enroll endpoint. *Store implements it; nil disables the routes.
type EnvStore interface {
	CreateEnrollToken(ctx context.Context, name, tokenHash string, ttl time.Duration) (EnrollToken, error)
	ListEnrollTokens(ctx context.Context) ([]EnrollToken, error)
	DeleteEnrollToken(ctx context.Context, id int64) error
	// ConsumeEnrollToken atomically burns the token: it succeeds at most
	// once per token and only before expiry.
	ConsumeEnrollToken(ctx context.Context, tokenHash string) (EnrollToken, error)
	InsertEnvironment(ctx context.Context, env Environment) (Environment, error)
	ListEnvironments(ctx context.Context) ([]EnvironmentWithUsage, error)
	// TouchEnvironment refreshes last_seen/versions for the environment
	// owning keyName. Unknown key names are a no-op (heartbeat telemetry).
	TouchEnvironment(ctx context.Context, keyName, clientVersion, platform string) error
	// DeleteEnvironment removes the row and returns it (the caller needs
	// KeyName to revoke the key). ErrEnvNotFound when the id is unknown.
	DeleteEnvironment(ctx context.Context, id int64) (Environment, error)
}

const envSchema = `
CREATE TABLE IF NOT EXISTS environments (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  name           TEXT    NOT NULL,
  key_name       TEXT    NOT NULL UNIQUE,
  mode           TEXT    NOT NULL DEFAULT 'direct',
  last_seen_at   INTEGER NOT NULL DEFAULT 0,
  client_version TEXT    NOT NULL DEFAULT '',
  platform       TEXT    NOT NULL DEFAULT '',
  created_at     INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_environments_key ON environments (key_name);
CREATE TABLE IF NOT EXISTS enroll_tokens (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT    NOT NULL,
  token_hash TEXT    NOT NULL UNIQUE,
  expires_at INTEGER NOT NULL,
  used_at    INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
`

// CreateEnrollToken stores a hashed single-use token with the given ttl.
func (s *Store) CreateEnrollToken(ctx context.Context, name, tokenHash string, ttl time.Duration) (EnrollToken, error) {
	now := s.now().UTC()
	tok := EnrollToken{
		Name:      name,
		ExpiresAt: now.Add(ttl),
		CreatedAt: now,
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO enroll_tokens (name, token_hash, expires_at, created_at)
		VALUES (?,?,?,?)`,
		name, tokenHash, tok.ExpiresAt.UnixMilli(), now.UnixMilli())
	if err != nil {
		return EnrollToken{}, fmt.Errorf("usage: create enroll token: %w", err)
	}
	tok.ID, _ = res.LastInsertId()
	return tok, nil
}

// ListEnrollTokens returns active tokens only: unused and unexpired.
func (s *Store) ListEnrollTokens(ctx context.Context) ([]EnrollToken, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, expires_at, created_at FROM enroll_tokens
		WHERE used_at = 0 AND expires_at > ?
		ORDER BY id DESC`, s.now().UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("usage: list enroll tokens: %w", err)
	}
	defer rows.Close()
	var out []EnrollToken
	for rows.Next() {
		var t EnrollToken
		var expires, created int64
		if err := rows.Scan(&t.ID, &t.Name, &expires, &created); err != nil {
			return nil, err
		}
		t.ExpiresAt = time.UnixMilli(expires).UTC()
		t.CreatedAt = time.UnixMilli(created).UTC()
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteEnrollToken drops a token whether or not it was used.
func (s *Store) DeleteEnrollToken(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM enroll_tokens WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("usage: delete enroll token: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrEnrollTokenNotFound
	}
	return nil
}

// ConsumeEnrollToken burns the token (single use) and returns its row so
// the enroll endpoint knows the environment name the owner chose.
func (s *Store) ConsumeEnrollToken(ctx context.Context, tokenHash string) (EnrollToken, error) {
	now := s.now().UTC()
	res, err := s.db.ExecContext(ctx, `
		UPDATE enroll_tokens SET used_at = ?
		WHERE token_hash = ? AND used_at = 0 AND expires_at > ?`,
		now.UnixMilli(), tokenHash, now.UnixMilli())
	if err != nil {
		return EnrollToken{}, fmt.Errorf("usage: consume enroll token: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Distinguish "never existed" from "spent/expired" for a honest 401
		// body; both stay 401 to the caller.
		var one int
		err := s.db.QueryRowContext(ctx,
			"SELECT 1 FROM enroll_tokens WHERE token_hash = ?", tokenHash).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return EnrollToken{}, ErrEnrollTokenNotFound
		}
		return EnrollToken{}, ErrEnrollTokenSpent
	}
	var t EnrollToken
	var expires, created int64
	err = s.db.QueryRowContext(ctx, `
		SELECT id, name, expires_at, created_at FROM enroll_tokens
		WHERE token_hash = ?`, tokenHash,
	).Scan(&t.ID, &t.Name, &expires, &created)
	if err != nil {
		return EnrollToken{}, err
	}
	t.ExpiresAt = time.UnixMilli(expires).UTC()
	t.CreatedAt = time.UnixMilli(created).UTC()
	return t, nil
}

// InsertEnvironment records a freshly enrolled machine. The UNIQUE
// constraint on key_name backs the "environment name already in use" 409.
func (s *Store) InsertEnvironment(ctx context.Context, env Environment) (Environment, error) {
	now := s.now().UTC()
	if env.CreatedAt.IsZero() {
		env.CreatedAt = now
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO environments (name, key_name, mode, last_seen_at, client_version, platform, created_at)
		VALUES (?,?,?,?,?,?,?)`,
		env.Name, env.KeyName, env.Mode,
		env.LastSeenAt.UnixMilli(), env.ClientVersion, env.Platform,
		env.CreatedAt.UnixMilli())
	if err != nil {
		return Environment{}, fmt.Errorf("usage: insert environment: %w", err)
	}
	env.ID, _ = res.LastInsertId()
	return env, nil
}

// ListEnvironments joins every environment with its key's usage totals from
// the requests table (total requests + last request time). Key live-state
// (disabled) is filled by the caller from config; the SQL row reports only
// what the database owns.
func (s *Store) ListEnvironments(ctx context.Context) ([]EnvironmentWithUsage, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.id, e.name, e.key_name, e.mode, e.last_seen_at,
		       e.client_version, e.platform, e.created_at,
		       COALESCE(r.cnt, 0), r.last_ts
		FROM environments e
		LEFT JOIN (
			SELECT key_name, COUNT(*) AS cnt, MAX(ts) AS last_ts
			FROM requests GROUP BY key_name
		) r ON r.key_name = e.key_name
		ORDER BY e.id DESC`)
	if err != nil {
		return nil, fmt.Errorf("usage: list environments: %w", err)
	}
	defer rows.Close()
	var out []EnvironmentWithUsage
	for rows.Next() {
		var row EnvironmentWithUsage
		var lastSeen, created int64
		var lastReq sql.NullInt64
		if err := rows.Scan(&row.ID, &row.Name, &row.KeyName, &row.Mode, &lastSeen,
			&row.ClientVersion, &row.Platform, &created,
			&row.Requests, &lastReq); err != nil {
			return nil, err
		}
		row.LastSeenAt = time.UnixMilli(lastSeen).UTC()
		row.CreatedAt = time.UnixMilli(created).UTC()
		if lastReq.Valid {
			t := time.UnixMilli(lastReq.Int64).UTC()
			row.LastRequestAt = &t
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// TouchEnvironment refreshes last_seen_at and (when non-empty) the reported
// client version/platform for the environment owning keyName.
func (s *Store) TouchEnvironment(ctx context.Context, keyName, clientVersion, platform string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE environments SET
			last_seen_at = ?,
			client_version = CASE WHEN ? != '' THEN ? ELSE client_version END,
			platform = CASE WHEN ? != '' THEN ? ELSE platform END
		WHERE key_name = ?`,
		s.now().UTC().UnixMilli(), clientVersion, clientVersion, platform, platform, keyName)
	if err != nil {
		return fmt.Errorf("usage: touch environment: %w", err)
	}
	return nil
}

// DeleteEnvironment removes the row and returns it so the caller can revoke
// the matching consumer key.
func (s *Store) DeleteEnvironment(ctx context.Context, id int64) (Environment, error) {
	var env Environment
	var lastSeen, created int64
	err := s.db.QueryRowContext(ctx, `
		SELECT id, name, key_name, mode, last_seen_at, client_version, platform, created_at
		FROM environments WHERE id = ?`, id,
	).Scan(&env.ID, &env.Name, &env.KeyName, &env.Mode, &lastSeen,
		&env.ClientVersion, &env.Platform, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return Environment{}, ErrEnvNotFound
	}
	if err != nil {
		return Environment{}, fmt.Errorf("usage: delete environment: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM environments WHERE id = ?", id); err != nil {
		return Environment{}, fmt.Errorf("usage: delete environment: %w", err)
	}
	env.LastSeenAt = time.UnixMilli(lastSeen).UTC()
	env.CreatedAt = time.UnixMilli(created).UTC()
	return env, nil
}
