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
