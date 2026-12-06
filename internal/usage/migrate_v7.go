package usage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// schemaVersionV7 is the tracking schema this binary reads and writes.
const schemaVersionV7 = 7

// v7MigrationHook is a test seam: the v7 migration runs it inside the real
// transaction, right before the version bump, so a test can prove that an
// injected failure rolls the whole step back and leaves v6 intact.
var v7MigrationHook func(tx *sql.Tx) error

// migrateV7 lands the tracking schema:
//
//   - per-request identity and outcome evidence (request_id, attempt_count,
//     first_token_ms, generation_ms, usage_state, outcome, error_code);
//   - the duplicate quota-second collapse and per-window identity index
//     (migrateQuotaV7, owned by the quota package);
//   - the privacy scrub: raw session, user agent and error text are removed,
//     legacy error text is replaced by its fixed code and message;
//   - retirement of the dead money column and the unread sample and
//     session-tool tables, and of the five unread catalog columns;
//   - insight rollup backfill through the registered hooks.
//
// Everything runs in one transaction with the PRAGMA bump, so a crash or an
// injected failure leaves a v6 database, never a half-v7 one.
func (s *Store) migrateV7() error {
	version, err := s.userVersion()
	if err != nil {
		return err
	}
	if version >= schemaVersionV7 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range []string{
		`ALTER TABLE requests ADD COLUMN request_id TEXT`,
		`ALTER TABLE requests ADD COLUMN attempt_count INTEGER`,
		`ALTER TABLE requests ADD COLUMN first_token_ms INTEGER`,
		`ALTER TABLE requests ADD COLUMN generation_ms INTEGER`,
		`ALTER TABLE requests ADD COLUMN usage_state TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE requests ADD COLUMN outcome TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE requests ADD COLUMN error_code TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			if isDuplicateColumn(err) {
				continue
			}
			return fmt.Errorf("usage: migrate v7 step %q: %w", stmt, err)
		}
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_requests_request_id
		ON requests (request_id) WHERE request_id IS NOT NULL`); err != nil {
		return fmt.Errorf("usage: migrate v7 request id index: %w", err)
	}
	if err := migrateQuotaV7(tx); err != nil {
		return fmt.Errorf("usage: migrate v7 quota windows: %w", err)
	}
	if err := scrubRequestsV7(tx); err != nil {
		return fmt.Errorf("usage: migrate v7 scrub: %w", err)
	}
	for _, stmt := range []string{
		`DROP TABLE IF EXISTS stream_samples`,
		`DROP TABLE IF EXISTS session_tools`,
		`ALTER TABLE requests DROP COLUMN cost_micros`,
		`ALTER TABLE models DROP COLUMN display_name`,
		`ALTER TABLE models DROP COLUMN reasoning_levels`,
		`ALTER TABLE models DROP COLUMN visible`,
		`ALTER TABLE models DROP COLUMN first_seen_ts`,
		`ALTER TABLE models DROP COLUMN last_seen_ts`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			if isMissingColumn(err) {
				continue
			}
			return fmt.Errorf("usage: migrate v7 step %q: %w", stmt, err)
		}
	}
	if err := initInsightRollups(context.Background(), tx, s.now(), s.retention); err != nil {
		return fmt.Errorf("usage: migrate v7 insight rollups: %w", err)
	}
	if v7MigrationHook != nil {
		if err := v7MigrationHook(tx); err != nil {
			return fmt.Errorf("usage: migrate v7 injected failure: %w", err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersionV7)); err != nil {
		return fmt.Errorf("usage: migrate v7 bump user_version: %w", err)
	}
	return tx.Commit()
}

// scrubRequestsV7 removes the identifying and free-text values a pre-v7 row
// may carry and converts its error to the fixed code registry. Counts are
// untouched: a scrubbed row still counts exactly as it did.
func scrubRequestsV7(tx *sql.Tx) error {
	if _, err := tx.Exec(`UPDATE requests SET session = '', user_agent = ''
		WHERE session <> '' OR user_agent <> ''`); err != nil {
		return fmt.Errorf("scrub identity: %w", err)
	}
	type legacyRow struct {
		id     int64
		status int
		kind   string
		text   string
	}
	rows, err := tx.Query(`SELECT id, status, error_kind, error FROM requests
		WHERE error <> '' OR error_kind <> '' OR status >= 400`)
	if err != nil {
		return fmt.Errorf("read legacy errors: %w", err)
	}
	var todo []legacyRow
	for rows.Next() {
		var r legacyRow
		if err := rows.Scan(&r.id, &r.status, &r.kind, &r.text); err != nil {
			rows.Close()
			return fmt.Errorf("read legacy errors: %w", err)
		}
		todo = append(todo, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read legacy errors: %w", err)
	}
	rows.Close()
	stmt, err := tx.Prepare(`UPDATE requests SET error_code = ?, error = ? WHERE id = ?`)
	if err != nil {
		return fmt.Errorf("prepare legacy error update: %w", err)
	}
	defer stmt.Close()
	for _, r := range todo {
		code := FixedErrorCode(r.status, r.kind)
		if code == "" && r.text != "" {
			code = CodeInternalError
		}
		if _, err := stmt.Exec(code, ErrorMessage(code), r.id); err != nil {
			return fmt.Errorf("convert legacy error %d: %w", r.id, err)
		}
	}
	return nil
}

// isMissingColumn reports the "already applied" form of a failed DROP COLUMN.
func isMissingColumn(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such column")
}
