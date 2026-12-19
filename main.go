package main

import (
	"context"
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

	"github.com/orangeboyChen/xunji-mcp/internal/mcpoauth"
	"github.com/orangeboyChen/xunji-mcp/internal/xunji"
	bolt "go.etcd.io/bbolt"
)

type config struct {
	origin, dir, addr                  string
	movementNames                      []string
	customDatabaseURL, customNamespace string
	oauth                              mcpoauth.Config
	keys                               xunji.Keys
}

func fromEnv() config {
	env := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	cfg := config{origin: env("MCP_PUBLIC_ORIGIN"), dir: env("DATA_DIR"), addr: env("LISTEN_ADDR"),
		oauth: mcpoauth.FromEnv(env), customDatabaseURL: env("XUNJI_CUSTOM_MOVEMENTS_DATABASE_URL"), customNamespace: env("XUNJI_CUSTOM_MOVEMENTS_NAMESPACE"),
		keys: xunji.Keys{Train: env("XUNJI_TRAIN_KEY"), Food: env("XUNJI_FOOD_KEY"), Search: env("XUNJI_FOOD_SEARCH_KEY"), Body: env("XUNJI_BODY_KEY"), Template: env("XUNJI_TEMPLATE_KEY")}}
	if cfg.dir == "" {
		cfg.dir = "data"
	}
	if cfg.addr == "" {
		cfg.addr = ":8080"
	}
	return cfg
}

func (c config) open() (http.Handler, func() error, error) {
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
	mcp := xunji.Handler(c.keys, c.movementNames, customDB)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	if !c.oauth.Enabled() {
		c.oauth.Mount(mux, c.origin, nil, mcp)
		return mux, closeCustom, nil
	}
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return nil, nil, errors.Join(err, closeCustom())
	}
	db, err := bolt.Open(filepath.Join(c.dir, "oauth.db"), 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, nil, errors.Join(err, closeCustom())
	}
	c.oauth.AccountBinding = strings.Join([]string{c.keys.Train, c.keys.Food, c.keys.Search, c.keys.Body, c.keys.Template}, "\x00")
	c.oauth.Mount(mux, c.origin, db, mcp)
	return mux, func() error { return errors.Join(db.Close(), closeCustom()) }, nil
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
