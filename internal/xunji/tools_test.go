package xunji

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func client(t *testing.T, s *service) *mcp.ClientSession {
	t.Helper()
	server := httptest.NewServer(auth.RequireBearerToken(func(_ context.Context, _ string, _ *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{UserID: "test-owner", Expiration: time.Now().Add(time.Hour)}, nil
	}, nil)(s.handler()))
	t.Cleanup(server.Close)
	tr := transport(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer fixture")
		return http.DefaultTransport.RoundTrip(r)
	})
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := c.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: tr}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestOptionalKeys(t *testing.T) {
	for _, tc := range []struct {
		keys  Keys
		names string
	}{
		{Keys{}, ""},
		{Keys{Search: "search-only"}, "search_food"},
		{Keys{Food: "meals-only"}, "get_meals list_meal_templates preview_meals preview_custom_food preview_apply_meal_template confirm"},
		{Keys{Train: "train-only"}, "get_training list_plans get_plan preview_training find_movement confirm"},
		{Keys{Body: "body-only"}, "get_body preview_body confirm"},
		{Keys{Template: "template-only"}, "get_templates preview_templates find_movement find_native_movement confirm"},
	} {
		s := newService(tc.keys)
		c := client(t, s)
		list, err := c.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Fields(tc.names)
		if len(list.Tools) != len(want) {
			t.Fatalf("got %d tools, want %v", len(list.Tools), want)
		}
		for _, tool := range list.Tools {
			if !slices.Contains(want, strings.TrimPrefix(tool.Name, "xunji_")) || tool.Annotations.ReadOnlyHint == (tool.Name == "xunji_confirm") {
				t.Fatal(tool.Name)
			}
		}
		if tc.keys.Body == "" {
			r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "xunji_get_body", Arguments: object{"start_date": "2026-04-01", "end_date": "2026-04-01"}})
			if err == nil && !r.IsError {
				t.Fatal("disabled tool accessible")
			}
		}
	}
}

func call(t *testing.T, c *mcp.ClientSession, name string, p object, wantError bool) object {
	t.Helper()
	r, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "xunji_" + name, Arguments: p})
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError != wantError {
		t.Fatalf("%s: %s", name, r.Content[0].(*mcp.TextContent).Text)
	}
	return obj(r.StructuredContent)
}

var all = Keys{"secret-train", "secret-food", "secret-search", "secret-body", "secret-template"}
var today = time.Date(2026, 5, 5, 10, 0, 0, 0, time.UTC)

const day = "2026-05-05"

func TestAllOperations(t *testing.T) {
	s := newService(all)
	var tick atomic.Int64
	s.now = func() time.Time { return today.Add(time.Duration(tick.Load()) * time.Second) }
	type request struct {
		url  string
		body object
	}
	calls := make(chan request, 50)
	// A real HTTP transport exercises Content-Encoding: gzip decoding.
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		z := gzip.NewWriter(w)
		defer z.Close()
		fmt.Fprint(z, `{"success":true,"res":{"template_versions":{},"summary":"fixture"}}`)
	}))
	defer peer.Close()
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		url := r.URL.String()
		var p object
		if url == catalogURL {
			if r.Header.Get("Authorization") != "" || r.Method != "GET" {
				t.Error("private catalog request")
			}
			return response("| 1 | 杠铃卧推 |\n| 2 | 自重深蹲 |"), nil
		}
		want := map[string]string{getTrain: all.Train, putTrain: all.Train, plans: all.Train, getBody: all.Body, putBody: all.Body, getFood: all.Food, putFood: all.Food, custom: all.Food, applyMeal: all.Food, listMeals: all.Food, search: all.Search, syncTpl: all.Template, mutate: all.Template}
		if want[url] == "" || r.Header.Get("Authorization") != "Bearer "+want[url] || r.Method != "POST" || json.NewDecoder(r.Body).Decode(&p) != nil {
			t.Errorf("invalid request %s", url)
		}
		calls <- request{url, p}
		return http.Get(peer.URL)
	})
	c := client(t, s)
	listed, err := c.ListTools(t.Context(), nil)
	if err != nil || len(listed.Tools) != 17 {
		t.Fatalf("list: %v %d", err, len(listed.Tools))
	}
	for i := 0; i < 2; i++ {
		r := call(t, c, "find_movement", object{"keyword": "卧推"}, false)
		if len(arr(r["names"])) != 1 {
			t.Fatal(r)
		}
	}
	dates := object{"start_date": day, "end_date": day}
	for _, tc := range []struct {
		name, url string
		p         object
	}{
		{"get_training", getTrain, object{"datestr": day}},
		{"list_plans", plans, object{}},
		{"get_plan", plans, object{"plan_ref": "universal:15", "include_movements": true}},
		{"search_food", search, object{"keyword": "鸡蛋"}},
		{"get_meals", getFood, dates}, {"list_meal_templates", listMeals, object{}},
		{"get_body", getBody, dates}, {"get_templates", syncTpl, object{}},
	} {
		call(t, c, tc.name, tc.p, false)
		got := <-calls
		if got.url != tc.url {
			t.Fatal(got)
		}
		if tc.url != syncTpl {
			call(t, c, tc.name, tc.p, false)
			if len(calls) != 0 {
				t.Fatal("cache miss")
			}
		}
	}
	call(t, c, "get_training", object{"datestr": "2026-02-30"}, true)
	call(t, c, "preview_body", object{"confirmed": true, "records": []any{}}, true)
	call(t, c, "get_plan", object{"plan_ref": "platform:12", "start_date": day}, true)
	ntr := object{"cal": 100, "protein": 5, "fat": 2, "carb": 10}
	moves := []any{object{"name": "杠铃卧推", "sets": []any{object{"reps": "5", "weight": "30", "unit": "kg", "done": true}}}}
	for _, tc := range []struct {
		name, url string
		p         object
	}{
		{"training", putTrain, object{"trains": []any{object{"datestr": day, "movements": moves}}}},
		{"meals", putFood, object{"foods": []any{object{"name": "food", "date": day, "meal_type": "lunch", "unit": "g", "amount": 10, "ntr": ntr}}}},
		{"custom_food", custom, object{"food": object{"name": "food", "units": []any{}, "ntr": ntr}}},
		{"apply_meal_template", applyMeal, object{"application": object{"template_id": "test", "date": day}}},
		{"body", putBody, object{"records": []any{object{"datestr": day, "type": "weist", "value": 75.5}}}},
		{"templates", mutate, object{"upserts": []any{object{"name": "Push A", "client_id": "push", "movements": []any{object{"name": "杠铃卧推", "sets": []any{object{"reps": 5, "weight": 30, "unit": "kg"}}}}}}}},
	} {
		tick.Add(61)
		r := call(t, c, "preview_"+tc.name, tc.p, false)
		id := text(r["preview_id"])
		if id == "" {
			t.Fatal(r)
		}
		if tc.url == mutate {
			if (<-calls).url != syncTpl {
				t.Fatal("missing sync")
			}
		} else if tc.url != applyMeal {
			got := <-calls
			if got.url != tc.url || got.body["dry_run"] != true || got.body["confirmed"] != nil || got.body["client_request_id"] != id+"-dry" {
				t.Fatal(got)
			}
		}
		if len(calls) != 0 {
			t.Fatal("unexpected write")
		}
		confirm := object{"preview_id": id, "confirmed": true}
		call(t, c, "confirm", object{"preview_id": id, "confirmed": false}, true)
		call(t, c, "confirm", object{"preview_id": id, "confirmed": true, "change": "altered"}, true)
		tick.Add(46)
		call(t, c, "confirm", confirm, false)
		got := <-calls
		if got.url != tc.url || tc.url != mutate && (got.body["dry_run"] != false || got.body["client_request_id"] != id) || tc.url == mutate && got.body["mutation_id"] != id || (tc.url == putBody || tc.url == mutate) && got.body["confirmed"] != true {
			t.Fatal(got)
		}
		call(t, c, "confirm", confirm, true)
	}
}

func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}
