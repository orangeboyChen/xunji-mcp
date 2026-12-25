package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCatalogFailureStopsStartup(t *testing.T) {
	for _, feature := range []string{"training", "templates"} {
		t.Run(feature, func(t *testing.T) {
			c := config{dir: t.TempDir()}
			if feature == "training" {
				c.keys.Train = "fixture"
			} else {
				c.keys.Template = "fixture"
			}
			want := errors.New("fixture catalog failure")
			n := 0
			err := serveWithMovementCatalog(t.Context(), c, func(_ context.Context, dir string) ([]string, error) {
				n++
				if dir != c.dir {
					t.Errorf("catalog directory: %q, want %q", dir, c.dir)
				}
				return nil, want
			})
			if n != 1 || !errors.Is(err, want) || !strings.Contains(err.Error(), "initialize official movement list") {
				t.Fatalf("startup did not fail after one refresh: %d %v", n, err)
			}
		})
	}
}

func TestServeLifecycleAndStartupErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := serveWithMovementCatalog(ctx, config{}, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(t.Context())
	c := config{dir: t.TempDir(), addr: "127.0.0.1:0", bearerToken: "fixture"}
	c.keys.Template = "fixture"
	err := serveWithMovementCatalog(ctx, c, func(ctx context.Context, _ string) ([]string, error) {
		cancel()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	// A cancellation after a successful catalog fetch must shut the server
	// down cleanly rather than leave an open database or listener.
	ctx, cancel = context.WithCancel(t.Context())
	if err = serveWithMovementCatalog(ctx, c, func(context.Context, string) ([]string, error) { cancel(); return []string{"杠铃卧推"}, nil }); err != nil {
		t.Fatal(err)
	}
	c.addr = "invalid-address"
	if err = serveWithMovementCatalog(t.Context(), c, func(context.Context, string) ([]string, error) { return []string{"杠铃卧推"}, nil }); err == nil {
		t.Fatal("invalid listen address accepted")
	}
	c.bearerToken = ""
	if err = serveWithMovementCatalog(t.Context(), c, func(context.Context, string) ([]string, error) { return []string{"杠铃卧推"}, nil }); err == nil {
		t.Fatal("missing API key should fail startup")
	}
}
