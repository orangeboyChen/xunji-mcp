package xunji

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadNativeCatalog(t *testing.T) {
	dir := t.TempDir()
	if rows, err := LoadNativeCatalog(""); err != nil || rows != nil {
		t.Fatalf("unset catalog: %v %v", rows, err)
	}
	if _, err := LoadNativeCatalog(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("configured missing catalog succeeded")
	}
	path := filepath.Join(dir, "catalog.json")
	if err := os.WriteFile(path, []byte("[{\"key\":\"fixture\",\"label\":\"测试动作\"}]"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadNativeCatalog(path)
	if err != nil || len(got) != 1 || got[0].Key != "fixture" {
		t.Fatalf("catalog: %v %v", got, err)
	}
	for _, body := range []string{
		"null", "{}", "[] []", "[{\"key\":\"x\"}]", "[{\"key\":\"x\",\"label\":\"A\",\"secret\":\"not allowed\"}]",
		"[{\"key\":\"x\",\"label\":\"\\u200bA\"}]", strings.Repeat(" ", 2<<20+1),
	} {
		if _, err := readNativeCatalog(strings.NewReader(body)); err == nil {
			t.Fatal("accepted invalid catalog")
		}
	}
}

func TestNativePreviewWithEmptyFolder(t *testing.T) {
	s := newService(Keys{Template: "synthetic-template"})
	s.nativeCatalog = []NativeMovement{
		{Key: "fixture-press", Label: "哑铃推举"},
		{Key: "fixture-press", Label: "哑铃推举"}, // duplicate pair
		{Key: "fixture-plank", Label: "平板支撑"}, // conflicting key; never choose silently
	}
	syncCalls := make(chan struct{}, 4)
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != syncTpl {
			t.Error("unexpected external request or write")
			return nil, fmt.Errorf("unexpected upstream endpoint")
		}
		syncCalls <- struct{}{}
		return response("{\"folder\":null,\"folder_deleted\":true,\"template_versions\":{},\"templates\":[]}"), nil
	})
	c := client(t, s)
	preview := call(t, c, "preview_templates", object{"upserts": []any{object{
		"name": "肩 A", "client_id": "fixture", "movement": []any{object{
			"name": "哑铃推举", "restTime": 60,
			"sets": []any{object{"reps": "8", "comment": "热身"}},
		}},
	}}}, false)
	m := obj(arr(obj(arr(obj(preview["changes"])["upserts"])[0])["movement"])[0])
	if m["key"] != "fixture-press" || m["label"] != "哑铃推举" || m["name"] != nil || num(m["restTime"]) != 60 ||
		obj(arr(m["sets"])[0])["comment"] != "热身" || len(syncCalls) != 1 {
		t.Fatalf("preview failed to retain native fields without writing: %v", m)
	}
}
