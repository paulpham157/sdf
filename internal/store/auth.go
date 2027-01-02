package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// authSchema is added only when sdf token or sdf-server uses the file, so
// a store that only sdf serve writes keeps its schema.
const authSchema = `
CREATE TABLE IF NOT EXISTS principals (
    id TEXT PRIMARY KEY,
    created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS auth_tokens (
    id TEXT PRIMARY KEY,
    principal_id TEXT NOT NULL REFERENCES principals(id),
    kind TEXT NOT NULL,
    secret_hmac BLOB NOT NULL,
    created_at TEXT NOT NULL,
    revoked_at TEXT
);
`

// AuthToken is one stored token. SecretHMAC is HMAC-SHA-256 of the secret.
type AuthToken struct {
	ID          string
	PrincipalID string
	Kind        string
	SecretHMAC  []byte
	CreatedAt   string
	RevokedAt   string
}

func authNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000-07:00") }

// EnsureAuthSchema adds the auth tables and the actor and dedup columns
// sdf-server writes. It is idempotent.
func (s *Store) EnsureAuthSchema() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(authSchema); err != nil {
		return err
	}
	for _, c := range []struct {
		table string
		cols  []string
	}{
		{"records", []string{"actor_id"}},
		{"decisions", []string{"actor_id", "dedup_key"}},
		{"decision_edges", []string{"actor_id", "dedup_key"}},
	} {
		if err := s.addMissingColumnsTyped(c.table, c.cols, "TEXT"); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`
CREATE UNIQUE INDEX IF NOT EXISTS idx_decisions_dedup_key ON decisions(dedup_key) WHERE dedup_key IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_decision_edges_dedup_key ON decision_edges(dedup_key) WHERE dedup_key IS NOT NULL;`)
	return err
}

func (s *Store) writeTx(fn func(ctx context.Context, tx *sql.Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx := context.WithValue(context.Background(), immediateBeginKey{}, struct{}{})
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(ctx, tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// InsertAuthToken stores t and creates its principal when new.
func (s *Store) InsertAuthToken(t AuthToken) error {
	return s.writeTx(func(ctx context.Context, tx *sql.Tx) error {
		now := authNow()
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO principals (id, created_at) VALUES (?, ?)`, t.PrincipalID, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO auth_tokens (id, principal_id, kind, secret_hmac, created_at) VALUES (?, ?, ?, ?, ?)`,
			t.ID, t.PrincipalID, t.Kind, t.SecretHMAC, now)
		return err
	})
}

// RevokeAuthToken revokes one token. It reports false for an unknown id.
// Revoking a revoked token keeps the first time.
func (s *Store) RevokeAuthToken(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE auth_tokens SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ?`, authNow(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// RevokeAllAuthTokens revokes every active token.
func (s *Store) RevokeAllAuthTokens() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE auth_tokens SET revoked_at = ? WHERE revoked_at IS NULL`, authNow())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ActiveAuthTokens counts tokens that are not revoked.
func (s *Store) ActiveAuthTokens() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM auth_tokens WHERE revoked_at IS NULL`).Scan(&n)
	return n, err
}

const authTokenCols = `id, principal_id, kind, secret_hmac, created_at, COALESCE(revoked_at, '')`

// LookupAuthToken reads one token row on every call, so a revocation from
// another process applies to the next request.
func (s *Store) LookupAuthToken(id string) (AuthToken, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var t AuthToken
	err := s.db.QueryRow(`SELECT `+authTokenCols+` FROM auth_tokens WHERE id = ?`, id).
		Scan(&t.ID, &t.PrincipalID, &t.Kind, &t.SecretHMAC, &t.CreatedAt, &t.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AuthToken{}, false, nil
	}
	return t, err == nil, err
}

// ListAuthTokens returns every token without its HMAC.
func (s *Store) ListAuthTokens() ([]AuthToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + authTokenCols + ` FROM auth_tokens ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuthToken
	for rows.Next() {
		var t AuthToken
		if err := rows.Scan(&t.ID, &t.PrincipalID, &t.Kind, &t.SecretHMAC, &t.CreatedAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		t.SecretHMAC = nil
		out = append(out, t)
	}
	return out, rows.Err()
}

// WithActor returns a copy of p whose newly stored rows carry actorID.
// A row skipped as a replay keeps the actor that stored it.
func (p PreparedInsert) WithActor(actorID string) PreparedInsert {
	p.actor = actorID
	return p
}

var insertActorSQL = strings.NewReplacer(
	"dedup_key, event_time\n", "dedup_key, event_time, actor_id\n",
	"?)\n", "?, ?)\n",
).Replace(insertRecordSQL)

// ErrDuplicateDedupKey means a row with that dedup_key is already stored.
var ErrDuplicateDedupKey = errors.New("dedup_key already stored")

// DedupKeyStored reports whether a decision (edge false) or an edge
// (edge true) holds key.
func (s *Store) DedupKeyStored(edge bool, key string) (bool, error) {
	table := "decisions"
	if edge {
		table = "decision_edges"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return dedupKeyStored(context.Background(), s.db, table, key)
}

func dedupKeyStored(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, table, key string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE dedup_key = ?`, key).Scan(&n)
	return n > 0, err
}

func stampActor(ctx context.Context, q dbExec, table, actor, key, where string, args ...any) error {
	if actor == "" && key == "" {
		return nil
	}
	if key != "" {
		dup, err := dedupKeyStored(ctx, q, table, key)
		if err != nil {
			return err
		}
		if dup {
			return fmt.Errorf("%w", ErrDuplicateDedupKey)
		}
	}
	_, err := q.ExecContext(ctx, `UPDATE `+table+` SET actor_id = ?, dedup_key = ? WHERE `+where,
		append([]any{nullText(actor), nullText(key)}, args...)...)
	return err
}

// DecisionActors maps each decision written through sdf-server to its actor.
func (s *Store) DecisionActors() (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT id, actor_id FROM decisions WHERE actor_id IS NOT NULL AND actor_id != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, actor string
		if err := rows.Scan(&id, &actor); err != nil {
			return nil, err
		}
		out[id] = actor
	}
	return out, rows.Err()
}
