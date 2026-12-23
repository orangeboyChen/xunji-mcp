package mcpoauth

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	bolt "go.etcd.io/bbolt"
)

func TestGrantStoreFailsClosedOnCorruptData(t *testing.T) {
	db, err := bolt.Open(filepath.Join(t.TempDir(), "oauth.db"), 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	store := NewBoltStore(db)
	now := time.Now()
	if err = db.Update(func(tx *bolt.Tx) error {
		b, e := tx.CreateBucketIfNotExists(bucket)
		if e != nil {
			return e
		}
		return b.Put([]byte("broken"), []byte("{"))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = store.access(t.Context(), "a", "token", now); err == nil {
		t.Fatal("corrupt grants must fail closed")
	}
	if err = store.update(t.Context(), "a", func(tx grantTx) error { _, e := tx.get("broken"); return e }); err == nil {
		t.Fatal("corrupt grant returned")
	}
	if err = store.update(t.Context(), "a", func(tx grantTx) error { _, e := tx.prune(now); return e }); err == nil {
		t.Fatal("corrupt grant ignored by pruning")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if err = store.update(t.Context(), "a", func(tx grantTx) error { return nil }); err == nil {
		t.Fatal("closed DB allowed update")
	}
}

func TestPostgresGrantStoreFailureAndCleanup(t *testing.T) {
	dsn := os.Getenv("XUNJI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store, err := OpenPostgresStore(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	binding := rand.Text()
	now := time.Now()
	defer pool.Exec(context.Background(), "DELETE FROM xunji_oauth_grants WHERE binding=$1", binding)
	g := grant{Hash: "expired", Kind: "active", Binding: binding, ExpiresAt: now.Add(-time.Second), AccessHash: "expired-token", AccessUntil: now.Add(-time.Second)}
	if err = store.update(ctx, binding, func(tx grantTx) error { return tx.put(g) }); err != nil {
		t.Fatal(err)
	}
	if err = PrunePostgresGrants(ctx, pool, now); err != nil {
		t.Fatal(err)
	}
	if err = store.update(ctx, binding, func(tx grantTx) error {
		x, e := tx.get("expired")
		if x.Hash != "" {
			t.Fatal("expiry cleanup failed")
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "INSERT INTO xunji_oauth_grants(binding,hash,kind,expires_at,access_hash,payload) VALUES($1,'broken','active',$2,'token',$3)", binding, now.Add(time.Hour), []byte("{")); err != nil {
		t.Fatal(err)
	}
	if _, err = store.access(ctx, binding, "token", now); !errors.Is(err, errDatabase) {
		t.Fatal("corrupt access token did not fail closed", err)
	}
	if err = store.update(ctx, binding, func(tx grantTx) error { _, e := tx.get("broken"); return e }); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	// Database failures are redacted and cannot be interpreted as an empty
	// grant that falls back to anonymous access.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = store.access(canceled, binding, "token", now); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	if err = store.update(canceled, binding, func(tx grantTx) error { return nil }); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	if err = PrunePostgresGrants(canceled, pool, now); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	if _, err = OpenPostgresStore(canceled, pool); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	closed := pgGrantTx{ctx, tx, binding}
	if _, err = closed.get("broken"); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	if err = closed.put(g); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	if err = closed.delete("broken"); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
	if _, err = closed.prune(now); !errors.Is(err, errDatabase) {
		t.Fatal(err)
	}
}
