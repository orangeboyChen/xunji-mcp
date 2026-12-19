package xunji

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CustomRegistry shares movement identities across MCP instances serving the
// same Xunji account. The caller supplies a stable namespace for that account.
type CustomRegistry struct {
	pool      *pgxpool.Pool
	namespace string
}

const customRegistryDDL = "CREATE TABLE IF NOT EXISTS xunji_custom_movements (" +
	"account_namespace text NOT NULL, normalized_name text NOT NULL, movement_key text NOT NULL, " +
	"PRIMARY KEY (account_namespace, normalized_name))"

func OpenCustomRegistry(ctx context.Context, dsn, namespace string) (*CustomRegistry, error) {
	if !validCatalogField(namespace) {
		return nil, errors.New("set a stable XUNJI_CUSTOM_MOVEMENTS_NAMESPACE for this account")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, errors.New("invalid custom-movement PostgreSQL configuration")
	}
	if err := initCustomRegistry(ctx, pool); err != nil {
		pool.Close()
		return nil, errors.New("could not initialize the custom-movement PostgreSQL registry")
	}
	return &CustomRegistry{pool: pool, namespace: namespace}, nil
}

func initCustomRegistry(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Concurrent starts must not race while creating the shared table.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(670285171)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, customRegistryDDL); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *CustomRegistry) Close() { r.pool.Close() }

func (r *CustomRegistry) resolve(ctx context.Context, planned map[string]string) (map[string]string, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, errors.New("custom movement registry is unavailable")
	}
	defer tx.Rollback(ctx)
	names := make([]string, 0, len(planned))
	keys := make(map[string]string, len(planned))
	for name := range planned {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		preferred := planned[name]
		candidate := preferred
		if candidate == "" {
			candidate = "mcp-custom-" + strings.ToLower(rand.Text())
		}
		if _, err := tx.Exec(ctx, "INSERT INTO xunji_custom_movements (account_namespace, normalized_name, movement_key) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING",
			r.namespace, name, candidate); err != nil {
			return nil, errors.New("could not register custom movement identity")
		}
		var actual string
		if err := tx.QueryRow(ctx, "SELECT movement_key FROM xunji_custom_movements WHERE account_namespace = $1 AND normalized_name = $2",
			r.namespace, name).Scan(&actual); err != nil {
			return nil, errors.New("could not read custom movement identity")
		}
		if preferred != "" && actual != preferred {
			return nil, errors.New("stored custom key conflicts with a synced template")
		}
		keys[name] = actual
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, errors.New("could not save custom movement identities")
	}
	return keys, nil
}
