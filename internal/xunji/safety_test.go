package xunji

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fake(body string) *service {
	s := newService(all)
	s.now = func() time.Time { return today }
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if body == "" {
			return nil, errors.New("secret-train")
		}
		return response(body), nil
	})
	return s
}

func TestUpstreamFailuresAndQuotas(t *testing.T) {
	for _, raw := range []string{"", strings.Repeat("x", 2<<20+1), "broken", `{"error":"secret-train"}`, `{"res":"secret-body","success":true}`, `{"success":false,"message":"apikey invalid: secret-body"}`, `{"res":{"retry_after_ms":80000}}`, `{"res":{}}`} {
		s := fake(raw)
		if _, err := s.call(t.Context(), getBody, object{}); err == nil || strings.Contains(err.Error(), "secret-") {
			t.Errorf("unsafe result: %v", err)
		}
		if strings.Contains(raw, "retry_after") {
			if _, err := s.call(t.Context(), getBody, object{}); err == nil || !strings.Contains(err.Error(), "rate limited") {
				t.Fatal(err)
			}
		}
	}
	if _, err := fake("{}").call(t.Context(), "https://other.example", object{}); err == nil {
		t.Fatal("unknown endpoint")
	}
	s := fake(`{"template_versions":{}}`)
	if _, err := s.call(t.Context(), syncTpl, object{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.call(ctx, syncTpl, object{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, interval := quota(getTrain, object{"include_full_data": true}); interval != 30*time.Second {
		t.Fatal(interval)
	}
	if s.client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("redirects allowed")
	}
	for _, bad := range []string{"", "changed format"} {
		if _, err := fake(bad).movements(t.Context(), "user", object{}); err == nil {
			t.Fatal("invalid catalog")
		}
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/mcp", nil)
	r.Header.Set("Origin", "https://browser.example")
	s.handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestInvalidChanges(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		p        object
	}{
		{"unknown", object{}},
		{applyMeal, object{"application": object{"confirmed": true}}},
		{custom, object{"food": object{"ntr": object{"foodUnit": []any{1}}, "units": []any{}}}},
		{putBody, object{"records": []any{object{"datestr": "2026-02-30"}}}},
		{putFood, object{"foods": []any{object{"date": "2020-01-01"}}}},
		{putTrain, object{}},
		{mutate, object{}},
	} {
		if _, err := fake(`{"template_versions":{}}`).stage(t.Context(), "user", tc.endpoint, tc.p); err == nil {
			t.Fatal(tc)
		}
	}
	s := fake("")
	if err := s.prepareRead(getFood, object{"start_date": "2000-01-01", "end_date": day}); err == nil {
		t.Fatal("old meal accepted")
	}
	if _, err := s.stage(t.Context(), "user", putBody, object{}); err == nil || len(s.pending) > 0 {
		t.Fatal("failed dry run stored")
	}
	if _, err := s.stage(t.Context(), "user", mutate, object{}); err == nil {
		t.Fatal("sync failed")
	}
	cardio := object{"cardio": true, "name": "跑步"}
	if err := s.checkTraining([]any{object{"datestr": day, "movements": []any{cardio}}}); err != nil {
		t.Fatal(err)
	}
	for _, v := range [][]any{
		{object{"datestr": day, "movements": []any{cardio}}, object{"datestr": "2026-05-04"}},
		{object{"datestr": day, "localid": 1}},
		{object{"datestr": day, "movements": []any{object{"key": "internal"}}}},
		{object{"datestr": day, "movements": []any{cardio, cardio}}},
		{object{"datestr": day, "movements": []any{object{"sets": make([]any, 21)}}}},
		{object{"datestr": day, "movements": []any{object{"sets": []any{object{"items": []any{object{}}}}}}}},
	} {
		if err := s.checkTraining(v); err == nil {
			t.Fatal(v)
		}
	}
}

func TestTemplates(t *testing.T) {
	versions := object{"a": 1}
	current := object{"template_versions": versions, "folder": object{"version": 1}}
	validate := func(p, current object) error {
		if err := validateTemplateInputs(p); err != nil {
			return err
		}
		return validateTemplates(p, current)
	}
	create := object{"name": "Plan 2", "client_id": "b", "movement": []any{object{"key": "fixture-group", "label": "组合", "moves": []any{[]any{object{"key": "fixture-child", "label": "子动作", "sets": object{}}}}}}}
	del := object{"template_id": "a", "base_version": 1}
	valid := object{"upserts": []any{create}, "deletes": []any{del}, "folder_update": object{"name": "训练 A", "base_version": 1}}
	if err := validate(valid, current); err != nil {
		t.Fatal(err)
	}
	for _, p := range []object{
		{"folder_update": object{"name": "🚫", "base_version": 1}},
		{"deletes": []any{object{"template_id": "a", "base_version": 2}}},
		{"deletes": []any{del, del}},
		{"upserts": []any{object{"name": "A"}}},
		{"upserts": []any{object{"template_id": "a", "base_version": 1, "name": "A", "movements": []any{}}}},
		{"upserts": []any{object{"client_id": "c", "name": "A", "movement": []any{object{"moves": []any{[]any{object{}}}}}}}},
	} {
		if err := validate(p, current); err == nil {
			t.Fatal(p)
		}
	}
	for i := 0; i < 13; i++ {
		versions[fmt.Sprint(i)] = 1
	}
	if err := validate(object{"upserts": []any{create}}, current); err == nil {
		t.Fatal("accepted template 15")
	}
	if err := validate(valid, current); err != nil {
		t.Fatal(err)
	}
	if err := checkMoves([]any{object{"moves": []any{make([]any, 16)}}}, false); err == nil {
		t.Fatal("oversized round")
	}
	if err := checkMoves(nil, false); err == nil {
		t.Fatal("empty movements")
	}
}

func TestPreviewOwnershipRetryAndConcurrency(t *testing.T) {
	s := fake("")
	makePreview := func() object {
		v, err := s.stage(t.Context(), "alice", applyMeal, object{"application": object{"date": day}})
		if err != nil {
			t.Fatal(err)
		}
		return object{"preview_id": obj(v)["preview_id"], "confirmed": true}
	}
	p := makePreview()
	if _, err := s.confirm(t.Context(), "other", p); err == nil {
		t.Fatal("another connection used preview")
	}
	if _, err := s.confirm(t.Context(), "alice", p); err == nil {
		t.Fatal("failed request treated as success")
	}
	s.now = func() time.Time { return today.Add(time.Minute) }
	started, release := make(chan struct{}), make(chan struct{})
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body object
		if json.Unmarshal(raw, &body) != nil || body["client_request_id"] != p["preview_id"] {
			t.Error("new id on retry")
		}
		close(started)
		<-release
		return response(`{"success":true,"res":{}}`), nil
	})
	done := make(chan error, 1)
	go func() { _, err := s.confirm(t.Context(), "alice", p); done <- err }()
	<-started
	if _, err := s.confirm(t.Context(), "alice", p); err == nil {
		t.Error("duplicate concurrent confirmation")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	expired := makePreview()
	s.now = func() time.Time { return today.Add(time.Hour) }
	if _, err := s.confirm(t.Context(), "alice", expired); err == nil {
		t.Fatal("expired preview")
	}
	makePreview()
	if len(s.pending) != 1 {
		t.Fatal("expired preview retained")
	}
}
