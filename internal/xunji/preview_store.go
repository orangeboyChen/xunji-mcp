package xunji

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresPreviewStore shares pending approvals across replicas. Scope is a
// digest of the deployment/account/auth configuration, never a credential.
type PostgresPreviewStore struct {
	pool         *pgxpool.Pool
	scope        string
	quotaScope   string
	confirmSlots chan struct{}
}

var errPreviewDB = errors.New("shared preview state unavailable")
var errApproval = errors.New("explicit approval and an unused, unexpired preview from this connection are required")

func OpenPostgresPreviewStore(ctx context.Context, pool *pgxpool.Pool, scope string) (*PostgresPreviewStore, error) {
	if pool.Config().MaxConns < 2 {
		return nil, errors.New("shared state PostgreSQL pool must allow at least two connections")
	}
	if len(scope) != 64 {
		return nil, errors.New("invalid shared state scope")
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, errPreviewDB
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(670285174)); err != nil {
		return nil, errPreviewDB
	}
	if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS xunji_pending_previews (
	scope text NOT NULL, id text NOT NULL, owner text NOT NULL, endpoint text NOT NULL,
	body bytea NOT NULL, custom_keys bytea NOT NULL, expires_at timestamptz NOT NULL,
	PRIMARY KEY(scope,id))`); err != nil {
		return nil, errPreviewDB
	}
	if _, err = tx.Exec(ctx, "CREATE INDEX IF NOT EXISTS xunji_previews_expiry_idx ON xunji_pending_previews(expires_at)"); err != nil {
		return nil, errPreviewDB
	}
	if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS xunji_upstream_quota (
	scope text NOT NULL, bucket text NOT NULL, next_at timestamptz NOT NULL,
	PRIMARY KEY(scope,bucket))`); err != nil {
		return nil, errPreviewDB
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, errPreviewDB
	}
	return &PostgresPreviewStore{pool: pool, scope: scope, quotaScope: scope, confirmSlots: make(chan struct{}, min(4, int(pool.Config().MaxConns)-1))}, nil
}

// Prune removes expired payloads and idle quota reservations, without waiting for
// an in-flight approval. All scopes are pruned, including retired credentials.
func (s *PostgresPreviewStore) Prune(ctx context.Context, now time.Time) error {
	if _, err := s.pool.Exec(ctx, `WITH expired AS (SELECT scope,id FROM xunji_pending_previews WHERE expires_at<=$1 FOR UPDATE SKIP LOCKED)
	DELETE FROM xunji_pending_previews p USING expired e WHERE p.scope=e.scope AND p.id=e.id`, now); err != nil {
		return errPreviewDB
	}
	if _, err := s.pool.Exec(ctx, "DELETE FROM xunji_upstream_quota WHERE next_at<=$1", now); err != nil {
		return errPreviewDB
	}
	return nil
}

func (s *PostgresPreviewStore) save(ctx context.Context, id string, v *preview, now time.Time) error {
	body, err := json.Marshal(v.body)
	if err != nil {
		return err
	}
	keys, err := json.Marshal(v.customKeys)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return errPreviewDB
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,670285175))", s.scope); err != nil {
		return errPreviewDB
	}
	// Skip locked previews: an approval can hold the row while the upstream
	// call is running. Count those rows toward the global limit.
	if _, err = tx.Exec(ctx, `WITH expired AS (SELECT id FROM xunji_pending_previews WHERE scope=$1 AND expires_at<=$2 FOR UPDATE SKIP LOCKED)
	DELETE FROM xunji_pending_previews p USING expired e WHERE p.scope=$1 AND p.id=e.id`, s.scope, now); err != nil {
		return errPreviewDB
	}
	var count int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM xunji_pending_previews WHERE scope=$1", s.scope).Scan(&count); err != nil {
		return errPreviewDB
	}
	if count >= 32 {
		return errors.New("too many pending previews")
	}
	if _, err = tx.Exec(ctx, "INSERT INTO xunji_pending_previews(scope,id,owner,endpoint,body,custom_keys,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7)", s.scope, id, v.owner, v.endpoint, body, keys, v.expires); err != nil {
		return errPreviewDB
	}
	if err = tx.Commit(ctx); err != nil {
		return errPreviewDB
	}
	return nil
}

func (s *PostgresPreviewStore) confirm(ctx context.Context, id, owner string, now time.Time, apply func(*preview) (any, error)) (any, error) {
	// Keep a connection available for quota reservations and auth while
	// approvals hold row locks during upstream requests.
	select {
	case s.confirmSlots <- struct{}{}:
		defer func() { <-s.confirmSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, errPreviewDB
	}
	defer tx.Rollback(context.Background())
	// A single replica may apply a preview at a time. A lost connection releases
	// the lock; retries preserve the same upstream mutation/client request ID.
	var v preview
	var body, keys []byte
	err = tx.QueryRow(ctx, `SELECT endpoint,body,custom_keys FROM xunji_pending_previews
	WHERE scope=$1 AND id=$2 AND owner=$3 AND expires_at>greatest($4,clock_timestamp()) FOR UPDATE SKIP LOCKED`, s.scope, id, owner, now).Scan(&v.endpoint, &body, &keys)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errApproval
	}
	if err != nil {
		return nil, errPreviewDB
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&v.body) != nil || json.Unmarshal(keys, &v.customKeys) != nil {
		return nil, errPreviewDB
	}
	data, err := apply(&v)
	if err != nil {
		return nil, err
	}
	// Commit only after success. If committing fails, upstream outcome may
	// be unknown; never fabricate success or retry automatically.
	if _, err = tx.Exec(ctx, "DELETE FROM xunji_pending_previews WHERE scope=$1 AND id=$2", s.scope, id); err != nil {
		return nil, errors.New("could not consume preview, upstream outcome unknown")
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, errors.New("could not consume preview, upstream outcome unknown")
	}
	return data, nil
}
