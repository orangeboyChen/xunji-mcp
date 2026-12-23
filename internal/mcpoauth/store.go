package mcpoauth

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	bolt "go.etcd.io/bbolt"
)

// GrantStore provides atomic updates for one OAuth account binding. All
// operations in an update commit together, including refresh-token revocation.
type GrantStore interface {
	update(context.Context, string, func(grantTx) error) error
	access(context.Context, string, string, time.Time) (grant, error)
}

type grantTx interface {
	get(string) (grant, error)
	put(grant) error
	delete(string) error
	prune(time.Time) (int, error)
}

var bucket = []byte("grants")

type boltStore struct{ db *bolt.DB }

func NewBoltStore(db *bolt.DB) GrantStore { return &boltStore{db} }

type boltGrantTx struct {
	b       *bolt.Bucket
	binding string
}

func (s *boltStore) update(_ context.Context, binding string, fn func(grantTx) error) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucket)
		if err != nil {
			return err
		}
		return fn(boltGrantTx{b, binding})
	})
}

func (tx boltGrantTx) get(hash string) (g grant, err error) {
	data := tx.b.Get([]byte(hash))
	if data == nil {
		return g, nil
	}
	if err = json.Unmarshal(data, &g); err != nil {
		return grant{}, err
	}
	if g.Binding != tx.binding {
		return grant{}, nil
	}
	return g, nil
}

func (tx boltGrantTx) put(g grant) error {
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	return tx.b.Put([]byte(g.Hash), data)
}

func (tx boltGrantTx) delete(hash string) error { return tx.b.Delete([]byte(hash)) }

func (tx boltGrantTx) prune(now time.Time) (int, error) {
	var expired []string
	count := 0
	if err := tx.b.ForEach(func(k, v []byte) error {
		var g grant
		if err := json.Unmarshal(v, &g); err != nil {
			return err
		}
		if !g.ExpiresAt.After(now) {
			expired = append(expired, string(k))
		} else if g.Binding == tx.binding {
			count++
		}
		return nil
	}); err != nil {
		return 0, err
	}
	for _, hash := range expired {
		if err := tx.delete(hash); err != nil {
			return 0, err
		}
	}
	return count, nil
}

func (s *boltStore) access(_ context.Context, binding, hash string, now time.Time) (found grant, err error) {
	err = s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		if b == nil {
			return nil
		}
		return b.ForEach(func(_, value []byte) error {
			var g grant
			if err := json.Unmarshal(value, &g); err != nil {
				return err
			}
			if validAccess(g, binding, hash, now) {
				found = g
			}
			return nil
		})
	})
	return
}

func validAccess(g grant, binding, hash string, now time.Time) bool {
	return g.Kind == "active" && g.Binding == binding && g.AccessHash == hash && g.ExpiresAt.After(now) && g.AccessUntil.After(now)
}

type postgresStore struct{ pool *pgxpool.Pool }

var errDatabase = errors.New("OAuth PostgreSQL state unavailable")

// OpenPostgresStore initializes a shared grant store. All replicas use the same
// database and account binding. The caller owns the pool.
func OpenPostgresStore(ctx context.Context, pool *pgxpool.Pool) (GrantStore, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, errDatabase
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(670285172)); err != nil {
		return nil, errDatabase
	}
	if _, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS xunji_oauth_grants (
		binding text NOT NULL, hash text NOT NULL, kind text NOT NULL,
		expires_at timestamptz NOT NULL, access_hash text NOT NULL,
		payload bytea NOT NULL, PRIMARY KEY(binding,hash))`); err != nil {
		return nil, errDatabase
	}
	if _, err = tx.Exec(ctx, "CREATE INDEX IF NOT EXISTS xunji_oauth_access_idx ON xunji_oauth_grants(binding,access_hash) WHERE kind='active'"); err != nil {
		return nil, errDatabase
	}
	if _, err = tx.Exec(ctx, "CREATE INDEX IF NOT EXISTS xunji_oauth_expiry_idx ON xunji_oauth_grants(expires_at)"); err != nil {
		return nil, errDatabase
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, errDatabase
	}
	return &postgresStore{pool}, nil
}

type pgGrantTx struct {
	ctx     context.Context
	tx      pgx.Tx
	binding string
}

func (s *postgresStore) update(ctx context.Context, binding string, fn func(grantTx) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return errDatabase
	}
	defer tx.Rollback(context.Background())
	// This serializes code consumption, replay detection and the grant limit
	// across replicas, including absent rows and refresh-revocation races.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 670285173))", binding); err != nil {
		return errDatabase
	}
	if err = fn(pgGrantTx{ctx, tx, binding}); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return errDatabase
	}
	return nil
}

func (tx pgGrantTx) get(hash string) (g grant, err error) {
	var data []byte
	if err = tx.tx.QueryRow(tx.ctx, "SELECT payload FROM xunji_oauth_grants WHERE binding=$1 AND hash=$2", tx.binding, hash).Scan(&data); errors.Is(err, pgx.ErrNoRows) {
		return grant{}, nil
	} else if err != nil {
		return grant{}, errDatabase
	}
	if json.Unmarshal(data, &g) != nil {
		return grant{}, errDatabase
	}
	return g, nil
}

func (tx pgGrantTx) put(g grant) error {
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	_, err = tx.tx.Exec(tx.ctx, `INSERT INTO xunji_oauth_grants(binding,hash,kind,expires_at,access_hash,payload) VALUES($1,$2,$3,$4,$5,$6)
	ON CONFLICT(binding,hash) DO UPDATE SET kind=EXCLUDED.kind, expires_at=EXCLUDED.expires_at, access_hash=EXCLUDED.access_hash, payload=EXCLUDED.payload`, tx.binding, g.Hash, g.Kind, g.ExpiresAt, g.AccessHash, data)
	if err != nil {
		return errDatabase
	}
	return nil
}

func (tx pgGrantTx) delete(hash string) error {
	if _, err := tx.tx.Exec(tx.ctx, "DELETE FROM xunji_oauth_grants WHERE binding=$1 AND hash=$2", tx.binding, hash); err != nil {
		return errDatabase
	}
	return nil
}

func (tx pgGrantTx) prune(now time.Time) (int, error) {
	// Prune this binding while holding its lock; background maintenance also
	// removes expired grants for retired bindings.
	if _, err := tx.tx.Exec(tx.ctx, "DELETE FROM xunji_oauth_grants WHERE binding=$1 AND expires_at<=$2", tx.binding, now); err != nil {
		return 0, errDatabase
	}
	var count int
	if err := tx.tx.QueryRow(tx.ctx, "SELECT count(*) FROM xunji_oauth_grants WHERE binding=$1", tx.binding).Scan(&count); err != nil {
		return 0, errDatabase
	}
	return count, nil
}

func (s *postgresStore) access(ctx context.Context, binding, hash string, now time.Time) (g grant, err error) {
	var data []byte
	err = s.pool.QueryRow(ctx, "SELECT payload FROM xunji_oauth_grants WHERE binding=$1 AND access_hash=$2 AND kind='active' AND expires_at>$3", binding, hash, now).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return grant{}, nil
	}
	if err != nil {
		return grant{}, errDatabase
	}
	if json.Unmarshal(data, &g) != nil {
		return grant{}, errDatabase
	}
	if !validAccess(g, binding, hash, now) {
		return grant{}, nil
	}
	return g, nil
}

// PrunePostgresGrants removes expired grants across configurations. No active
// grant, including a rotated refresh-token family, can be deleted by this.
func PrunePostgresGrants(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	if _, err := pool.Exec(ctx, "DELETE FROM xunji_oauth_grants WHERE expires_at<=$1", now); err != nil {
		return errDatabase
	}
	return nil
}
