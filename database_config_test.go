package main

import (
	"os"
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
	t.Setenv("XUNJI_DATABASE_URL", dsn)
	t.Setenv("XUNJI_STATE_DATABASE_URL", "postgres://%")
	t.Setenv("XUNJI_CUSTOM_MOVEMENTS_DATABASE_URL", "postgres://%")
	t.Setenv("XUNJI_CUSTOM_MOVEMENTS_NAMESPACE", "shared-env-fixture")
	t.Setenv("XUNJI_TEMPLATE_KEY", "fixture")
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("MCP_BEARER_TOKEN", "fixture-api-key")
	c := fromEnv()
	_, closeDB, err := c.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, table := range []string{"xunji_custom_movements", "xunji_pending_previews", "xunji_upstream_quota"} {
		var exists bool
		if err := pool.QueryRow(t.Context(), "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil || !exists {
			t.Fatalf("missing shared table %s: %v", table, err)
		}
	}
}
