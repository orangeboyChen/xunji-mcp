package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerTransport struct {
	token string
}

func (t bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	request := r.Clone(r.Context())
	if t.token != "" {
		request.Header.Set("Authorization", "Bearer "+t.token)
	}
	return http.DefaultTransport.RoundTrip(request)
}

func mcpClient(t *testing.T, handler http.Handler, token string) *mcp.ClientSession {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "xunji-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPBearerKey(t *testing.T) {
	const token = "fixture-api-key"
	if _, _, err := (config{}).open(); err == nil || !strings.Contains(err.Error(), "MCP_BEARER_TOKEN") {
		t.Fatalf("startup without API key: %v", err)
	}
	t.Setenv("MCP_BEARER_TOKEN", token)
	t.Setenv("XUNJI_BODY_KEY", "fixture-body")
	h, closeDB, err := fromEnv().open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	for _, values := range [][]string{nil, {"Bearer wrong"}, {"Basic " + token}, {"Bearer " + token, "Bearer " + token}} {
		r := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		for _, value := range values {
			r.Header.Add("Authorization", value)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unexpected HTTP status %d", w.Code)
		}
	}
	c := mcpClient(t, h, token)
	if tools, err := c.ListTools(t.Context(), nil); err != nil || len(tools.Tools) != 3 {
		t.Fatalf("API-key tools: %v", err)
	}
	result, err := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "xunji_get_body", Arguments: map[string]any{"start_date": "2026-02-30", "end_date": "2026-03-01"}})
	if err != nil || !result.IsError || !strings.Contains(result.Content[0].(*mcp.TextContent).Text, "date") {
		t.Fatalf("request did not reach the body tool: %v", err)
	}
}

func TestInvalidSharedStateConfiguration(t *testing.T) {
	c := config{bearerToken: "fixture", stateDatabaseURL: "postgres://%"}
	if _, _, err := c.open(); err == nil || !strings.Contains(err.Error(), "shared state PostgreSQL configuration") {
		t.Fatal(err)
	}
}
