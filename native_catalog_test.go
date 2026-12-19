package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeCatalogDeploymentSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native.json")
	for _, env := range []string{"OAUTH_ISSUER", "OAUTH_CLIENT_ID", "OAUTH_CLIENT_SECRET", "OAUTH_ALLOWED_EMAIL", "MCP_PUBLIC_ORIGIN"} {
		t.Setenv(env, "")
	}
	t.Setenv("XUNJI_NATIVE_MOVEMENT_CATALOG_FILE", path)
	t.Setenv("XUNJI_TEMPLATE_KEY", "synthetic-template")
	cfg := fromEnv()
	if _, _, err := cfg.open(); err == nil {
		t.Fatal("configured but missing catalog did not fail startup")
	}
	if err := os.WriteFile(path, []byte("[{\"key\":\"fixture-native\",\"label\":\"示例动作\"}]"), 0600); err != nil {
		t.Fatal(err)
	}
	h, closeDB, err := cfg.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	req := mcpClient(t, h, "")
	got, err := req.ListTools(t.Context(), nil)
	if err != nil || len(got.Tools) != 4 {
		t.Fatalf("unexpected template tool surface: %#v %v", got, err)
	}
	want := map[string]bool{"xunji_get_templates": true, "xunji_preview_templates": true, "xunji_list_movements": true, "xunji_confirm": true}
	for _, tool := range got.Tools {
		if !want[tool.Name] {
			t.Fatalf("unexpected template tool %q", tool.Name)
		}
		delete(want, tool.Name)
	}
}
