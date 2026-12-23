package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDatabaseEnvironment(t *testing.T) {
	const (
		state  = "postgres://fixture/state"
		custom = "postgres://fixture/custom"
		common = "postgres://fixture/common"
	)
	for _, tc := range []struct {
		name, unified, legacyState, legacyCustom, wantState, wantCustom string
	}{
		{name: "local by default"},
		{name: "legacy custom only", legacyCustom: custom, wantCustom: custom},
		{name: "legacy state only", legacyState: state, wantState: state},
		{name: "legacy independent", legacyState: state, legacyCustom: custom, wantState: state, wantCustom: custom},
		{name: "shared", unified: common, wantState: common, wantCustom: common},
		{name: "shared overrides both", unified: common, legacyState: state, legacyCustom: custom, wantState: common, wantCustom: common},
		{name: "whitespace is unset", unified: "  ", legacyCustom: custom, wantCustom: custom},
		{name: "trim shared", unified: "  " + common + "  ", wantState: common, wantCustom: common},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XUNJI_DATABASE_URL", tc.unified)
			t.Setenv("XUNJI_STATE_DATABASE_URL", tc.legacyState)
			t.Setenv("XUNJI_CUSTOM_MOVEMENTS_DATABASE_URL", tc.legacyCustom)
			t.Setenv("XUNJI_CUSTOM_MOVEMENTS_NAMESPACE", "fixture-account")
			c := fromEnv()
			if c.stateDatabaseURL != tc.wantState || c.customDatabaseURL != tc.wantCustom || c.customNamespace != "fixture-account" {
				t.Fatal("wrong effective PostgreSQL configuration")
			}
		})
	}
}

func TestSharedDatabaseEnvironmentStartup(t *testing.T) {
	dsn := os.Getenv("XUNJI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	f := newOAuthFixture(t)
	t.Setenv("XUNJI_DATABASE_URL", dsn)
	t.Setenv("XUNJI_STATE_DATABASE_URL", "postgres://%")
	t.Setenv("XUNJI_CUSTOM_MOVEMENTS_DATABASE_URL", "postgres://%")
	t.Setenv("XUNJI_CUSTOM_MOVEMENTS_NAMESPACE", "shared-env-fixture")
	t.Setenv("XUNJI_TEMPLATE_KEY", "fixture")
	t.Setenv("DATA_DIR", t.TempDir())
	c := fromEnv()
	c.origin = publicMCPOrigin
	c.oauth = f.config
	h, closeDB, err := c.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	f.do(h, oauthRequest("POST", "/mcp"), 401)
	if _, err := os.Stat(filepath.Join(c.dir, "oauth.db")); !os.IsNotExist(err) {
		t.Fatal("shared state created local OAuth database", err)
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, table := range []string{"xunji_custom_movements", "xunji_oauth_grants", "xunji_pending_previews", "xunji_upstream_quota"} {
		var exists bool
		if err := pool.QueryRow(t.Context(), "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil || !exists {
			t.Fatalf("missing shared table %s: %v", table, err)
		}
	}
}
