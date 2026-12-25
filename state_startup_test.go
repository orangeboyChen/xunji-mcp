package main

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestStateStartupErrorsAndStaticOnly(t *testing.T) {
	c := config{dir: t.TempDir(), bearerToken: "fixture-api-key"}
	bad := c
	var err error
	bad.customDatabaseURL = "postgres://%"
	bad.keys.Template = "fixture"
	if _, _, err = bad.open(); err == nil || !strings.Contains(err.Error(), "NAMESPACE") {
		t.Fatal(err)
	}
	dsn := os.Getenv("XUNJI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("pool_max_conns", "1")
	u.RawQuery = q.Encode()
	bad = c
	bad.stateDatabaseURL = u.String()
	if _, _, err = bad.open(); err == nil || !strings.Contains(err.Error(), "at least two") {
		t.Fatal(err)
	}
	// Verify that a client can use the API key with shared application state.
	cfg := config{dir: t.TempDir(), stateDatabaseURL: dsn, bearerToken: "static-fixture"}
	cfg.keys.Body = "fixture-only"
	static, closeStatic, err := cfg.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeStatic()
	mcpClient(t, static, "static-fixture")
}
