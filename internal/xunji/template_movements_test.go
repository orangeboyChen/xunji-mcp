package xunji

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNativeTemplatePreviewResolvesKnownNames(t *testing.T) {
	s := newService(Keys{Template: "template-fixture"})
	var tick atomic.Int64
	s.now = func() time.Time { return today.Add(time.Minute * time.Duration(tick.Add(1))) }
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != syncTpl {
			return nil, fmt.Errorf("unexpected upstream write during preview")
		}
		return response("{\"template_versions\":{\"existing\":3},\"templates\":[{\"movement\":[{\"label\":\"哑铃卧推\",\"key\":\"fixture-press\"},{\"label\":\"有歧义\",\"key\":\"fixture-1\"},{\"moves\":[[{\"label\":\"有歧义\",\"key\":\"fixture-2\"}]]}]}]}"), nil
	})
	c := client(t, s)
	params := func(name string) object {
		return object{"upserts": []any{object{"client_id": "fixture", "name": "训练 A", "movement": []any{
			object{"name": name, "restTime": 60, "sets": []any{object{"reps": "10", "comment": "热身"}}},
		}}}}
	}
	for name, want := range map[string]string{"哑铃卧推": "fixture-press", "死虫": "02761201-Dead-Bug_Waist", "平板支撑": "plan-king", "自重后弓步": "f_s_f172"} {
		got := call(t, c, "preview_templates", params(name), false)
		move := obj(arr(obj(arr(obj(got["changes"])["upserts"])[0])["movement"])[0])
		if move["key"] != want || move["label"] != name || move["name"] != nil || num(move["restTime"]) != 60 || obj(arr(move["sets"])[0])["comment"] != "热身" {
			t.Fatalf("incorrect preview: %v", move)
		}
	}
	for _, name := range []string{"未找到", "有歧义"} {
		r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "xunji_preview_templates", Arguments: params(name)})
		if err != nil || !r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "upserts[0].movement[0].name") {
			t.Fatalf("expected field-specific rejection for %s: %v %v", name, r, err)
		}
	}
	group := object{"key": "fixture-group", "label": "超组", "moves": []any{[]any{
		object{"name": "死虫", "sets": object{"reps": "8"}},
		object{"key": "fixture-explicit", "label": "已有子动作", "sets": object{"reps": "10"}},
	}}}
	batch := object{"upserts": []any{object{"client_id": "superset", "name": "组合 A", "movement": []any{group}}}}
	preview := call(t, c, "preview_templates", batch, false)
	up := obj(arr(obj(preview["changes"])["upserts"])[0])
	resolvedGroup := obj(arr(up["movement"])[0])
	children := arr(arr(resolvedGroup["moves"])[0])
	if obj(children[0])["key"] != "02761201-Dead-Bug_Waist" || obj(children[1])["key"] != "fixture-explicit" {
		t.Fatalf("superset children not preserved and resolved: %v", children)
	}

	explicit := object{"upserts": []any{object{"name": "连接器测试", "client_id": "fixture-explicit", "movement": []any{
		object{"key": "1", "label": "杠铃卧推", "sets": []any{object{"reps": "1", "weight": "20"}}},
	}}}}
	gotExplicit := call(t, c, "preview_templates", explicit, false)
	upExplicit := obj(arr(obj(gotExplicit["changes"])["upserts"])[0])
	moveExplicit := obj(arr(upExplicit["movement"])[0])
	if moveExplicit["key"] != "1" || upExplicit["movements"] != nil {
		t.Fatalf("explicit native test key was rewritten or switched to simplified: %v", upExplicit)
	}

	edit := object{"template_id": "existing", "base_version": 3, "name": "训练 B", "rules": object{"app_rule": true}, "movement": []any{
		object{"key": "existing-key", "label": "原生动作", "app_field": true, "sets": []any{object{"reps": "10", "app_set_field": 123}}},
	}}
	got := call(t, c, "preview_templates", object{"upserts": []any{edit}}, false)
	upsert := obj(arr(obj(got["changes"])["upserts"])[0])
	if obj(upsert["rules"])["app_rule"] != true || obj(arr(upsert["movement"])[0])["app_field"] != true {
		t.Fatalf("native edit lost fields: %v", upsert)
	}
}

func TestTemplatePreviewRejectsAmbiguousInputs(t *testing.T) {
	s := newService(Keys{Template: "template-fixture"})
	s.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		t.Error("invalid schema reached upstream")
		return nil, fmt.Errorf("unexpected upstream sync")
	})
	c := client(t, s)
	list, err := c.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range list.Tools {
		if tool.Name != "xunji_preview_templates" {
			continue
		}
		found = true
		raw, err := json.Marshal(tool.InputSchema)
		var wire object
		if err != nil || json.Unmarshal(raw, &wire) != nil {
			t.Fatal("invalid published template schema")
		}
		upserts := obj(obj(wire["properties"])["upserts"])
		item := obj(upserts["items"])
		fields := obj(item["properties"])
		if obj(fields["movement"])["type"] != "array" || obj(fields["movements"])["type"] != "array" ||
			strings.Contains(string(raw), "\"oneOf\"") || strings.Contains(string(raw), "\"anyOf\"") {
			t.Fatal("movement variants must be declared directly for connector clients")
		}
	}
	if !found {
		t.Fatal("template preview missing in tools/list")
	}
	simple := []any{object{"name": "杠铃卧推", "sets": []any{object{"reps": 8}}}}
	native := []any{object{"name": "平板支撑", "sets": []any{object{"clock_times": 30}}}}
	for _, bad := range []object{
		{"client_id": "new", "name": "推 A", "movements": simple, "movement": native},
		{"client_id": "new", "name": "推 A"},
		{"client_id": "new", "name": "推 A（热身）", "movements": simple},
		{"template_id": "existing", "base_version": 1, "name": "推 A", "movements": simple},
		{"template_id": "existing", "base_version": 1, "name": "推 A", "movement": native},
		{"client_id": "new", "name": "推 A", "movements": []any{object{"name": "杠铃卧推", "sets": []any{object{"weight": 50}}}}},
	} {
		r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "xunji_preview_templates", Arguments: object{"upserts": []any{bad}}})
		if err == nil && !r.IsError {
			t.Fatalf("schema accepted %v", bad)
		}
	}
}
