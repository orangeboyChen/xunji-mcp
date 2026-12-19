package xunji

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestNameOnlyNativeTemplateIsForwardedUnchanged(t *testing.T) {
	s := newService(Keys{Template: "template-fixture"})
	var tick atomic.Int64
	s.now = func() time.Time { return today.Add(time.Minute * time.Duration(tick.Add(1))) }
	writes := make(chan object, 1)
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case syncTpl:
			return response("{\"template_versions\":{}}"), nil
		case mutate:
			var body object
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				return nil, err
			}
			writes <- body
			return response("{\"applied\":[]}"), nil
		default:
			return nil, fmt.Errorf("unexpected upstream endpoint")
		}
	})
	c := client(t, s)
	input := []any{object{"client_id": "fixture", "name": "训练 A", "movement": []any{
		object{"name": "杠铃深蹲", "restTime": 60, "sets": []any{
			object{"reps": "5", "weight": "20", "unit": "kg", "setType": "热", "comment": "热身", "done": false, "time": 0},
			object{"reps": "6", "weight": "45", "unit": "kg", "done": false, "time": 0},
		}},
		object{"name": "哑铃保加利亚蹲", "restTime": 60, "singleSide": true, "sets": []any{
			object{"reps": "12", "weight": "8", "left_weight": "8", "unit": "kg", "comment": "每侧", "done": false, "time": 0},
		}},
	}, "rules": object{}}}
	assertSameUpserts := func(actual any) {
		t.Helper()
		want, _ := json.Marshal(input)
		got, err := json.Marshal(actual)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("name-only native input was transformed: got %s, want %s", got, want)
		}
	}
	preview := call(t, c, "preview_templates", object{"upserts": input}, false)
	assertSameUpserts(obj(preview["changes"])["upserts"])
	if len(writes) != 0 {
		t.Fatal("preview wrote a template")
	}
	id := text(preview["preview_id"])
	call(t, c, "confirm", object{"preview_id": id, "confirmed": true}, false)
	select {
	case body := <-writes:
		assertSameUpserts(body["upserts"])
		if body["confirmed"] != true || body["mutation_id"] != id {
			t.Fatalf("missing confirmation or idempotency marker: %v", body)
		}
	default:
		t.Fatal("confirmed template was not written")
	}
}

func TestNativeTemplateExplicitFieldsArePreserved(t *testing.T) {
	s := fake("{\"template_versions\":{\"existing\":3}}")
	var tick atomic.Int64
	s.now = func() time.Time { return today.Add(time.Minute * time.Duration(tick.Add(1))) }
	c := client(t, s)
	group := object{"key": "fixture-group", "label": "超组", "moves": []any{[]any{
		object{"key": "fixture-child", "label": "原生动作", "sets": object{"reps": "10"}},
	}}}
	preview := call(t, c, "preview_templates", object{"upserts": []any{object{
		"client_id": "superset", "name": "组合 A", "movement": []any{group},
	}}}, false)
	up := obj(arr(obj(preview["changes"])["upserts"])[0])
	children := arr(arr(obj(arr(up["movement"])[0])["moves"])[0])
	if obj(children[0])["key"] != "fixture-child" || up["movements"] != nil {
		t.Fatalf("native superset was rewritten: %v", up)
	}

	edit := object{"template_id": "existing", "base_version": 3, "name": "训练 B", "rules": object{"app_rule": true}, "movement": []any{
		object{"key": "existing-key", "label": "原生动作", "app_field": true, "sets": []any{object{"reps": "10", "app_set_field": 123}}},
	}}
	got := call(t, c, "preview_templates", object{"upserts": []any{edit}}, false)
	upsert := obj(arr(obj(got["changes"])["upserts"])[0])
	move := obj(arr(upsert["movement"])[0])
	if obj(upsert["rules"])["app_rule"] != true || move["app_field"] != true || move["key"] != "existing-key" {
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
