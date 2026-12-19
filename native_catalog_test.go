package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
	got, err := req.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "xunji_find_native_movement", Arguments: map[string]any{"names": []string{"示例动作"}},
	})
	if err != nil || got.IsError || !strings.Contains(got.Content[0].(*mcp.TextContent).Text, "fixture-native") {
		t.Fatalf("mounted catalog did not reach MCP lookup: %#v %v", got, err)
	}
}
