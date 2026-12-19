package xunji

import (
	"fmt"
	"net/http"
	"testing"
)

func TestOfficialMovementCatalogSearchAndPages(t *testing.T) {
	s := newService(Keys{Template: "synthetic-key"})
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != catalogURL || r.Method != "GET" || r.Header.Get("Authorization") != "" {
			t.Error("catalog request included private data or an unexpected endpoint")
			return nil, fmt.Errorf("invalid request")
		}
		return response("| 1 | 杠铃卧推 |\n| 2 | 哑铃卧推 |\n| 3 | 自重深蹲 |\n"), nil
	})
	c := client(t, s)
	page := call(t, c, "find_movement", object{"limit": 2}, false)
	if page["source"] != "https://github.com/Foveluy/Xunji-movements" || num(page["total"]) != 3 || num(page["next_offset"]) != 2 ||
		len(arr(page["names"])) != 2 || arr(page["names"])[0] != "杠铃卧推" {
		t.Fatal(page)
	}
	last := call(t, c, "find_movement", object{"offset": 2, "limit": 2}, false)
	if last["next_offset"] != nil || len(arr(last["names"])) != 1 || arr(last["names"])[0] != "自重深蹲" {
		t.Fatal(last)
	}
	search := call(t, c, "find_movement", object{"keyword": "卧推"}, false)
	if num(search["total"]) != 2 || len(arr(search["names"])) != 2 {
		t.Fatal(search)
	}
}
