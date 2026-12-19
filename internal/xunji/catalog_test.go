package xunji

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestOfficialMovementCatalogReturnsEveryName(t *testing.T) {
	const catalogSize = 1213
	var fixture strings.Builder
	for i := 1; i <= catalogSize; i++ {
		fmt.Fprintf(&fixture, "| %d | 测试动作%d |\n", i, i)
	}
	s := newService(Keys{Template: "synthetic-key"})
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != catalogURL || r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Error("catalog request included private data or an unexpected endpoint")
			return nil, fmt.Errorf("invalid request")
		}
		return response(fixture.String()), nil
	})
	c := client(t, s)
	got := call(t, c, "list_movements", object{}, false)
	names := arr(got["names"])
	if got["source"] != "https://github.com/Foveluy/Xunji-movements" || num(got["total"]) != catalogSize || len(names) != catalogSize ||
		names[0] != "测试动作1" || names[catalogSize-1] != "测试动作1213" {
		t.Fatalf("expected all %d names in one response, received %d", catalogSize, len(names))
	}
}
