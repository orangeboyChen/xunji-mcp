package xunji

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func TestNativeProgressionEditAndWriteLogs(t *testing.T) {
	const credential = "fixture-credential-not-for-logs"
	const privateNote = "fixture-private-training-note"
	const templateID = "fixture-private-template-id"
	s := newService(Keys{Template: credential})
	var logs logBuffer
	s.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var tick atomic.Int64
	s.now = func() time.Time { return today.Add(time.Minute * time.Duration(tick.Add(1))) }
	writes := make(chan object, 1)
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer "+credential {
			return nil, fmt.Errorf("unexpected fixture credential")
		}
		switch r.URL.String() {
		case syncTpl:
			return response(fmt.Sprintf("{\"template_versions\":{%q:1}}", templateID)), nil
		case mutate:
			var p object
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				return nil, err
			}
			writes <- p
			return response("{\"applied\":[]}"), nil
		default:
			return nil, fmt.Errorf("unexpected upstream endpoint")
		}
	})
	c := client(t, s)
	input := []any{object{"template_id": templateID, "base_version": 1, "name": "测试 A", "movement": []any{
		object{"key": "benchpress", "label": "杠铃卧推", "restTime": 60, "sets": []any{
			object{"reps": "5", "setType": "热", "comment": privateNote}, object{"reps": "6", "weight": "20", "unit": "kg"},
		}},
	}, "rules": object{
		"benchpress": object{"startReps": 6, "repsIncrement": 1, "targetReps": 10, "weightIncrement": 2.5, "resetReps": 6},
		"unrelated":  object{"appField": "preserve"},
	}}}
	check := func(v any) {
		t.Helper()
		want, _ := json.Marshal(input)
		got, err := json.Marshal(v)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("native update changed fields: %s", got)
		}
	}
	preview := call(t, c, "preview_templates", object{"upserts": input}, false)
	check(obj(preview["changes"])["upserts"])
	id := text(preview["preview_id"])
	if id == "" || len(writes) != 0 {
		t.Fatal("preview attempted a write")
	}
	call(t, c, "confirm", object{"preview_id": id, "confirmed": true}, false)
	select {
	case body := <-writes:
		check(body["upserts"])
		if body["confirmed"] != true || body["mutation_id"] != id {
			t.Fatal("confirmed update missing expected markers")
		}
	default:
		t.Fatal("approved update did not reach upstream")
	}
	got := logs.String()
	for _, phrase := range []string{"tool=xunji_preview_templates", "outcome=preview_ready", "tool=xunji_confirm", "outcome=confirmed", "http_status=200", "duration_ms="} {
		if !strings.Contains(got, phrase) {
			t.Fatalf("missing log field %q", phrase)
		}
	}
	for _, private := range []string{credential, privateNote, templateID, id, "fixture-owner", "test-owner", "杠铃卧推", "Authorization"} {
		if strings.Contains(got, private) {
			t.Fatalf("logs exposed private content")
		}
	}
}

func TestUpstreamFailureLogsOnlySafeMetadata(t *testing.T) {
	const sentinel = "fixture-private-upstream-body"
	s := newService(Keys{Template: "fixture-token"})
	var logs logBuffer
	s.logger = slog.New(slog.NewTextHandler(&logs, nil))
	s.client.Transport = transport(func(*http.Request) (*http.Response, error) {
		r := response(fmt.Sprintf("{\"success\":false,\"message\":%q}", sentinel))
		r.StatusCode = http.StatusBadGateway
		return r, nil
	})
	call(t, client(t, s), "get_templates", object{}, true)
	got := logs.String()
	if !strings.Contains(got, "http_status=502") || !strings.Contains(got, "outcome=failed") || !strings.Contains(got, "failure=upstream_rejected") || strings.Contains(got, sentinel) {
		t.Fatalf("unexpected upstream failure logs: %s", got)
	}
}
