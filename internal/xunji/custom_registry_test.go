package xunji

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func customFixture(name string) object {
	return object{"upserts": []any{object{"name": "测试模板", "client_id": "fixture", "movement": []any{
		object{"name": name, "custom": true, "restTime": 60, "sets": []any{object{"reps": "8"}}},
	}}}}
}

func TestCustomMovementPlanningAndExistingIdentities(t *testing.T) {
	s := newService(Keys{})
	p := customFixture("自定义动作")
	if _, err := s.planCustomMovements(p, nil); err == nil {
		t.Fatal("custom should require the shared registry")
	}
	if keys, err := s.planCustomMovements(object{}, nil); err != nil || keys != nil {
		t.Fatal("ordinary requests should not need the registry")
	}
	s.customDB = &CustomRegistry{} // preview planning never touches the pool
	s.movementNames = []string{"杠铃深蹲"}
	if _, err := s.planCustomMovements(customFixture("杠铃深蹲"), nil); err == nil {
		t.Fatal("official names should not be made custom")
	}
	current := object{"templates": []any{object{"template_id": "A", "movement": []any{
		object{"label": "自定义动作", "key": "agent-custom-existing"},
		object{"label": "自定义动作", "key": "official-fallback-should-not-be-adopted"},
	}}}}
	keys, err := s.planCustomMovements(p, current)
	if err != nil || keys["自定义动作"] != "agent-custom-existing" {
		t.Fatalf("existing custom identity not planned: %v %v", keys, err)
	}
	conflicts := object{"templates": []any{object{"movement": []any{
		object{"label": "自定义动作", "key": "agent-custom-existing"},
		object{"label": "自定义动作", "key": "mcp-custom-conflicting"},
	}}}}
	if _, err := s.planCustomMovements(p, conflicts); err == nil {
		t.Fatal("conflicting identities were accepted")
	}
	if err := validateTemplateInputs(p); err != nil {
		t.Fatal(err)
	}
	actions := arr(obj(arr(p["upserts"])[0])["movement"])
	move := obj(actions[0])
	move["key"] = "caller-must-not-assign"
	if err := validateTemplateInputs(p); err == nil {
		t.Fatal("accepted client-assigned identity for explicit custom creation")
	}
	delete(move, "key")
	out := bindCustomMovements(p, keys)
	bound := obj(arr(obj(arr(out["upserts"])[0])["movement"])[0])
	if bound["key"] != "agent-custom-existing" || bound["label"] != "自定义动作" ||
		bound["name"] != nil || bound["custom"] != nil || move["custom"] != true {
		t.Fatalf("incorrect binding or mutation of the original preview: %v", bound)
	}
}

func TestTemplateEditOnlyAllowsNameForAddedMovement(t *testing.T) {
	current := object{"template_versions": object{"A": 2}, "templates": []any{object{
		"template_id": "A", "movement": []any{object{"key": "squat", "label": "杠铃深蹲"}},
	}}}
	edit := object{"template_id": "A", "base_version": 2, "name": "模板 A", "movement": []any{
		object{"key": "squat", "label": "杠铃深蹲", "sets": []any{object{"reps": "8"}}},
		object{"name": "腿举机提踵", "sets": []any{object{"reps": "15"}}},
	}}
	p := object{"upserts": []any{edit}}
	if err := validateTemplateInputs(p); err != nil {
		t.Fatal(err)
	}
	if err := validateTemplates(p, current); err != nil {
		t.Fatal(err)
	}
	obj(arr(edit["movement"])[1])["name"] = "杠铃深蹲"
	if err := validateTemplates(p, current); err == nil || !strings.Contains(err.Error(), "retain key and label") {
		t.Fatalf("existing movement was accepted without identity: %v", err)
	}
	delete(current, "templates")
	if err := validateTemplates(p, current); err == nil {
		t.Fatal("name-only edit should fail without the synced template")
	}
}

func TestCustomRegistryRejectsInvalidConfiguration(t *testing.T) {
	if registry, err := OpenCustomRegistry(t.Context(), "not a PostgreSQL DSN", ""); registry != nil || err == nil || !strings.Contains(err.Error(), "NAMESPACE") {
		t.Fatalf("expected stable namespace validation")
	}
	if registry, err := OpenCustomRegistry(t.Context(), "postgres://%", "fixture"); registry != nil || err == nil || !strings.Contains(err.Error(), "configuration") {
		t.Fatalf("expected a redacted PostgreSQL configuration error")
	}
}

func TestSharedPostgresCustomMovementRegistry(t *testing.T) {
	dsn := os.Getenv("XUNJI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := t.Context()
	ns := "fixture-" + time.Now().UTC().Format("20060102T150405.000000000")
	left, err := OpenCustomRegistry(ctx, dsn, ns)
	if err != nil {
		t.Fatal(err)
	}
	defer left.Close()
	right, err := OpenCustomRegistry(ctx, dsn, ns)
	if err != nil {
		t.Fatal(err)
	}
	defer right.Close()
	var wg sync.WaitGroup
	type result struct {
		keys map[string]string
		err  error
	}
	found := make(chan result, 2)
	for _, db := range []*CustomRegistry{left, right} {
		wg.Add(1)
		go func(db *CustomRegistry) {
			defer wg.Done()
			m, err := db.resolve(ctx, map[string]string{normalizedMovementName("Test   Raise"): ""})
			found <- result{m, err}
		}(db)
	}
	wg.Wait()
	a, b := <-found, <-found
	if a.err != nil || b.err != nil || !strings.HasPrefix(a.keys["test raise"], "mcp-custom-") || a.keys["test raise"] != b.keys["test raise"] {
		t.Fatalf("replicas did not share a stable identity: %v %v", a, b)
	}

	other, err := OpenCustomRegistry(ctx, dsn, ns+"-different-account")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	separate, err := other.resolve(ctx, map[string]string{"test raise": ""})
	if err != nil || separate["test raise"] == "" || separate["test raise"] == a.keys["test raise"] {
		t.Fatalf("account namespaces must not share identifiers: %v %v", separate, err)
	}

	s := newService(Keys{Template: "synthetic"})
	s.customDB = left
	writes := make(chan object, 1)
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case syncTpl:
			return response("{\"template_versions\":{},\"templates\":[{\"movement\":[{\"label\":\"自定义动作\",\"key\":\"agent-custom-existing\"}]}]}"), nil
		case mutate:
			var body object
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				return nil, err
			}
			writes <- body
			return response("{\"applied\":[]}"), nil
		default:
			return nil, fmt.Errorf("unexpected upstream operation")
		}
	})
	c := client(t, s)
	preview := call(t, c, "preview_templates", customFixture("自定义动作"), false)
	var rows int
	if err := left.pool.QueryRow(ctx, "SELECT count(*) FROM xunji_custom_movements WHERE account_namespace=$1 AND normalized_name=$2", ns, "自定义动作").Scan(&rows); err != nil || rows != 0 || len(writes) != 0 {
		t.Fatalf("preview wrote state or template: %d %v", rows, err)
	}
	call(t, c, "confirm", object{"preview_id": preview["preview_id"], "confirmed": true}, false)
	select {
	case body := <-writes:
		m := obj(arr(obj(arr(body["upserts"])[0])["movement"])[0])
		if m["key"] != "agent-custom-existing" || m["label"] != "自定义动作" || m["custom"] != nil || m["name"] != nil || num(m["restTime"]) != 60 {
			t.Fatalf("confirmed custom payload is incorrect: %v", m)
		}
	default:
		t.Fatal("did not write the confirmed template")
	}
	persisted, err := right.resolve(ctx, map[string]string{"自定义动作": ""})
	if err != nil || persisted["自定义动作"] != "agent-custom-existing" {
		t.Fatalf("did not reuse upstream custom identity: %v %v", persisted, err)
	}
	if _, err := right.resolve(ctx, map[string]string{"自定义动作": "agent-custom-other"}); err == nil {
		t.Fatal("stored identity conflict should not silently change the key")
	}
}
