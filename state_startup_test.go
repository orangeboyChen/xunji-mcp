package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/orangeboyChen/xunji-mcp/internal/mcpoauth"
)

func TestStateStartupErrorsAndStaticOnly(t *testing.T) {
	c := config{dir: t.TempDir(), origin: publicMCPOrigin, oauth: newOAuthFixture(t).config}
	mountFile := filepath.Join(c.dir, "file")
	if err := os.WriteFile(mountFile, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	bad := c
	bad.dir = mountFile
	if _, _, err := bad.open(); err == nil {
		t.Fatal("file allowed as OAuth directory")
	}
	h, closeDB, err := c.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	if h == nil {
		t.Fatal("missing handler")
	}
	if _, _, err = c.open(); err == nil {
		t.Fatal("local-mode database lock ignored")
	}
	bad = c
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
	// PG state alone is useful to static clients; it must not create a
	// local oauth.db or advertise a browser OAuth server in this case.
	cfg := config{dir: t.TempDir(), origin: publicMCPOrigin, stateDatabaseURL: dsn, oauth: mcpoauth.Config{BearerToken: "static-fixture"}}
	cfg.keys.Body = "fixture-only"
	static, closeStatic, err := cfg.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeStatic()
	f := newOAuthFixture(t)
	f.do(static, oauthRequest("GET", "/.well-known/oauth-authorization-server"), 404)
	f.do(static, oauthRequest("POST", "/mcp"), 401)
	if _, err = os.Stat(filepath.Join(cfg.dir, "oauth.db")); !os.IsNotExist(err) {
		t.Fatal("unexpected local OAuth db", err)
	}
	mcpClient(t, static, "static-fixture")
}
