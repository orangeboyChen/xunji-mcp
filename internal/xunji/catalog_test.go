package xunji

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestOfficialMovementCatalogReturnsEmbeddedSnapshot(t *testing.T) {
	const catalogSize = 1213
	s := newService(Keys{Template: "synthetic-key"})
	s.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		t.Error("embedded catalog must not make a network request")
		return nil, fmt.Errorf("unexpected network request")
	})
	c := client(t, s)
	got := call(t, c, "list_movements", object{}, false)
	names := arr(got["names"])
	if got["source"] != movementCatalogSource || got["source_revision"] != movementCatalogRevision ||
		num(got["total"]) != catalogSize || len(names) != catalogSize ||
		names[0] != "杠铃卧推" || names[catalogSize-1] != "箭步跳-Tabata" {
		t.Fatalf("expected all %d official names in source order, received %d", catalogSize, len(names))
	}
	seen := map[string]bool{}
	for _, raw := range names {
		name := text(raw)
		if name == "" || strings.TrimSpace(name) != name || seen[name] {
			t.Fatalf("invalid or duplicate catalog name: %q", name)
		}
		seen[name] = true
	}
}
