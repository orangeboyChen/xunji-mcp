package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/orangeboyChen/xunji-mcp/internal/mcpoauth"
	"github.com/orangeboyChen/xunji-mcp/internal/mcpsidecar"
	"github.com/orangeboyChen/xunji-mcp/internal/xunji"
	bolt "go.etcd.io/bbolt"
)

type config struct {
	origin, dir, addr string
	movementNames     []string
	// Effective DSNs; the legacy variables may configure the stores separately.
	customDatabaseURL, customNamespace string
	stateDatabaseURL                   string
	oauth                              mcpoauth.Config
	sidecar                            mcpsidecar.Config
	sidecarErr                         error
	quotaScope                         string
	keys                               xunji.Keys
}

func fromEnv() config {
	env := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	cfg := config{origin: env("MCP_PUBLIC_ORIGIN"), dir: env("DATA_DIR"), addr: env("LISTEN_ADDR"),
		oauth: mcpoauth.FromEnv(env), customDatabaseURL: env("XUNJI_CUSTOM_MOVEMENTS_DATABASE_URL"), customNamespace: env("XUNJI_CUSTOM_MOVEMENTS_NAMESPACE"), stateDatabaseURL: env("XUNJI_STATE_DATABASE_URL"),
		keys: xunji.Keys{Train: env("XUNJI_TRAIN_KEY"), Food: env("XUNJI_FOOD_KEY"), Search: env("XUNJI_FOOD_SEARCH_KEY"), Body: env("XUNJI_BODY_KEY"), Template: env("XUNJI_TEMPLATE_KEY")}}
	cfg.sidecar, cfg.sidecarErr = mcpsidecar.FromEnv(env)
	cfg.quotaScope = env("XUNJI_QUOTA_SCOPE")
	// Prefer a single shared database for all durable MCP state. When the
	// new setting is absent, preserve the independently opted-in legacy
	// stores so upgrading alone never switches an existing OAuth backend.
	if dsn := env("XUNJI_DATABASE_URL"); dsn != "" {
		cfg.customDatabaseURL = dsn
		cfg.stateDatabaseURL = dsn
	}
	if cfg.dir == "" {
		cfg.dir = "data"
	}
	if cfg.addr == "" {
		cfg.addr = ":8080"
	}
	return cfg
}

func (c config) open() (http.Handler, func() error, error) {
	if c.sidecarErr != nil {
		return nil, nil, c.sidecarErr
	}
	if err := c.sidecar.CheckKey(c.oauth.BearerToken); err != nil {
		return nil, nil, err
	}
	if c.sidecar.Enabled() && c.oauth.Enabled() {
		return nil, nil, errors.New("remove native OAUTH_* settings in sidecar mode")
	}
	if err := c.oauth.Validate(c.origin); err != nil {
		return nil, nil, err
	}
	var customDB *xunji.CustomRegistry
	if c.customDatabaseURL != "" && c.keys.Template != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		db, err := xunji.OpenCustomRegistry(ctx, c.customDatabaseURL, c.customNamespace)
		cancel()
		if err != nil {
			return nil, nil, err
		}
		customDB = db
	}
	closeCustom := func() error {
		if customDB != nil {
			customDB.Close()
		}
		return nil
	}
	// Keep the old single-instance backend unless explicitly opted into PG.
	// An unreachable configured database must never silently fall back.
	var pool *pgxpool.Pool
	var shared *xunji.PostgresPreviewStore
	var grants mcpoauth.GrantStore
	var closeState = func() error { return nil }
	c.oauth.AccountBinding = strings.Join([]string{c.keys.Train, c.keys.Food, c.keys.Search, c.keys.Body, c.keys.Template}, "\x00")
	if c.stateDatabaseURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var err error
		pool, err = pgxpool.New(ctx, c.stateDatabaseURL)
		if err != nil {
			return nil, nil, errors.Join(errors.New("invalid shared state PostgreSQL configuration"), closeCustom())
		}
		fail := func(e error) (http.Handler, func() error, error) {
			pool.Close()
			return nil, nil, errors.Join(e, closeCustom())
		}
		sum := sha256.Sum256([]byte(strings.Join([]string{strings.TrimSuffix(c.origin, "/"), c.oauth.Issuer, c.oauth.ClientID, c.oauth.ClientSecret, c.oauth.Email, c.oauth.BearerToken, c.oauth.AccountBinding}, "\x00")))
		shared, err = xunji.OpenPostgresPreviewStore(ctx, pool, hex.EncodeToString(sum[:]))
		if err == nil && c.quotaScope != "" {
			err = shared.SetQuotaScope(c.quotaScope)
		}
		if err != nil {
			return fail(err)
		}
		if c.oauth.Enabled() {
			grants, err = mcpoauth.OpenPostgresStore(ctx, pool)
			if err != nil {
				return fail(err)
			}
		}
		clean := func(ctx context.Context) {
			now := time.Now()
			err := shared.Prune(ctx, now)
			if c.oauth.Enabled() {
				err = errors.Join(err, mcpoauth.PrunePostgresGrants(ctx, pool, now))
			}
			if err != nil && ctx.Err() == nil {
				slog.Warn("shared state expiry cleanup failed")
			}
		}
		clean(ctx)
		maintenance, stop := context.WithCancel(context.Background())
		maintenanceDone := make(chan struct{})
		go func() {
			defer close(maintenanceDone)
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			for {
				select {
				case <-maintenance.Done():
					return
				case <-t.C:
					ctx, cancel := context.WithTimeout(maintenance, 10*time.Second)
					clean(ctx)
					cancel()
				}
			}
		}()
		closeState = func() error { stop(); <-maintenanceDone; pool.Close(); return nil }
	} else if c.oauth.Enabled() {
		if err := os.MkdirAll(c.dir, 0700); err != nil {
			return nil, nil, errors.Join(err, closeCustom())
		}
		db, err := bolt.Open(filepath.Join(c.dir, "oauth.db"), 0600, &bolt.Options{Timeout: time.Second})
		if err != nil {
			return nil, nil, errors.Join(err, closeCustom())
		}
		grants = mcpoauth.NewBoltStore(db)
		closeState = db.Close
	}
	mcp := xunji.Handler(c.keys, c.movementNames, customDB, shared)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	if c.sidecar.Enabled() {
		mux.Handle("/mcp", c.sidecar.Protect(c.oauth.BearerToken, mcp))
	} else {
		c.oauth.Mount(mux, c.origin, grants, mcp)
	}
	return mux, func() error { return errors.Join(closeState(), closeCustom()) }, nil
}

func serve(ctx context.Context, c config) error {
	return serveWithMovementCatalog(ctx, c, xunji.RefreshMovementCatalog)
}

func serveWithMovementCatalog(ctx context.Context, c config, refresh func(context.Context, string) ([]string, error)) error {
	if ctx.Err() != nil {
		return nil
	}
	if c.keys.Train != "" || c.keys.Template != "" {
		names, err := refresh(ctx, c.dir)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("initialize official movement list: %w", err)
		}
		c.movementNames = names
		slog.InfoContext(ctx, "official movement list refreshed", "count", len(names))
	}
	h, closeDB, err := c.open()
	if err != nil {
		return err
	}
	defer closeDB()
	srv := &http.Server{Addr: c.addr, Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 90 * time.Second}
	done := make(chan error, 1)
	slog.InfoContext(ctx, "starting xunji MCP server", "addr", c.addr, "oauth_enabled", c.oauth.Enabled())
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		return srv.Shutdown(stop)
	}
}

func main() {
	level := slog.LevelInfo
	if raw := strings.TrimSpace(os.Getenv("LOG_LEVEL")); raw != "" {
		if err := level.UnmarshalText([]byte(raw)); err != nil {
			log.Fatal("invalid LOG_LEVEL; use debug, info, warn or error")
		}
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, fromEnv()); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
