package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/orangeboyChen/xunji-mcp/internal/mcpoauth"
	"golang.org/x/oauth2"
)

const (
	otherOrigin     = "https://other.example"
	publicMCPOrigin = "https://xunji.example"
	chatID          = "https://chatgpt.com/oauth/fixture-app/client.json"
	chatRedirect    = "https://chatgpt.com/connector/oauth/fixture-app"
	dexOrigin       = "https://dex.example"
	email           = "owner@example.com"
)

type oauthFixture struct {
	t                          *testing.T
	config                     mcpoauth.Config
	challenge, owner, metadata string
	verified                   bool
}

func newOAuthFixture(t *testing.T) *oauthFixture {
	f := &oauthFixture{t: t, owner: email, verified: true, metadata: chatID}
	f.config = mcpoauth.Config{Issuer: dexOrigin, ClientID: "xunji", ClientSecret: "fixture-secret", Email: email, Transport: f}
	return f
}

// Substitute only the two external HTTPS peers. Exercise the actual managed
// service mux, bbolt grants and MCP SDK in the same process.
func (f *oauthFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	var body any
	switch r.URL.String() {
	case chatID:
		body = map[string]any{
			"client_id": f.metadata, "redirect_uris": []string{chatRedirect},
			"token_endpoint_auth_method": "private_key_jwt", "token_endpoint_auth_methods_supported": []string{"none", "private_key_jwt"},
			"response_types": []string{"code"}, "grant_types": []string{"authorization_code", "refresh_token"},
		}
	case dexOrigin + "/token":
		user, secret, ok := r.BasicAuth()
		if !ok || user != "xunji" || secret != "fixture-secret" || r.FormValue("code") != "dex-code" || r.FormValue("redirect_uri") != publicMCPOrigin+"/.auth/oidc/callback" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != f.challenge {
			f.t.Fatal("invalid Dex exchange")
		}
		body = map[string]any{"access_token": "dex-token", "token_type": "Bearer", "expires_in": 3600}
	case dexOrigin + "/userinfo":
		if r.Header.Get("Authorization") != "Bearer dex-token" {
			f.t.Fatal("missing Dex token")
		}
		body = map[string]any{"sub": "fixture", "email": f.owner, "email_verified": f.verified}
	default:
		f.t.Fatalf("unexpected upstream URL %s", r.URL)
	}
	raw, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	w.Write(raw)
	return w.Result(), nil
}

func (f *oauthFixture) do(h http.Handler, r *http.Request, status int) *httptest.ResponseRecorder {
	f.t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != status {
		f.t.Fatalf("%s %s: got %d want %d: %s", r.Method, r.URL.Path, w.Code, status, w.Body)
	}
	return w
}

func oauthRequest(method, path string) *http.Request {
	r := httptest.NewRequest(method, publicMCPOrigin+path, nil)
	if method == "POST" {
		r.Header.Set("Origin", publicMCPOrigin)
	}
	return r
}

func authParams(verifier string) url.Values {
	return url.Values{"client_id": {chatID}, "response_type": {"code"}, "redirect_uri": {chatRedirect}, "state": {"client-state"},
		"code_challenge_method": {"S256"}, "code_challenge": {oauth2.S256ChallengeFromVerifier(verifier)}, "resource": {publicMCPOrigin + "/mcp"}}
}

func (f *oauthFixture) authorize(h http.Handler, verifier string, status int) string {
	path := "/.idp/auth?" + authParams(verifier).Encode()
	if !strings.Contains(f.do(h, oauthRequest("GET", path), 200).Body.String(), "modify") {
		f.t.Fatal("missing consent")
	}
	res := f.do(h, oauthRequest("POST", path), 303).Result()
	location, err := res.Location()
	if err != nil || location.Scheme+"://"+location.Host+location.Path != dexOrigin+"/auth" || location.Query().Get("code_challenge_method") != "S256" || location.Query().Get("state") == "" {
		f.t.Fatal("invalid Dex redirect")
	}
	f.challenge = location.Query().Get("code_challenge")
	cookie := res.Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		f.t.Fatal("insecure login cookie")
	}
	callback := "/.auth/oidc/callback?code=dex-code&state=" + location.Query().Get("state")
	f.do(h, oauthRequest("GET", callback), 400)
	r := oauthRequest("GET", callback)
	r.AddCookie(cookie)
	response := f.do(h, r, status)
	f.do(h, r, 400)
	if status != 302 {
		return ""
	}
	redirect, err := response.Result().Location()
	if err != nil || redirect.Scheme+"://"+redirect.Host+redirect.Path != chatRedirect || redirect.Query().Get("state") != "client-state" || redirect.Query().Get("code") == "" {
		f.t.Fatal("invalid ChatGPT callback")
	}
	return redirect.Query().Get("code")
}

func (f *oauthFixture) exchange(h http.Handler, q url.Values, status int) (string, string) {
	r := httptest.NewRequest("POST", "/.idp/token", strings.NewReader(q.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := f.do(h, r, status)
	if w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatal("cacheable token response")
	}
	if status != 200 {
		return "", ""
	}
	var result struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Access == "" || result.Refresh == "" {
		f.t.Fatal("missing tokens")
	}
	return result.Access, result.Refresh
}

func codeParams(code, verifier string) url.Values {
	return url.Values{"grant_type": {"authorization_code"}, "client_id": {chatID}, "code": {code}, "redirect_uri": {chatRedirect}, "resource": {publicMCPOrigin + "/mcp"}, "code_verifier": {verifier}}
}

func (f *oauthFixture) login(h http.Handler) string {
	verifier := oauth2.GenerateVerifier()
	access, _ := f.exchange(h, codeParams(f.authorize(h, verifier, 302), verifier), 200)
	return access
}

func TestMCPOAuth(t *testing.T) {
	f := newOAuthFixture(t)
	cfg := config{origin: publicMCPOrigin + "/", dir: t.TempDir(), oauth: f.config}
	cfg.keys.Body = "synthetic"
	h, closeDB, err := cfg.open()
	if err != nil {
		t.Fatal(err)
	}
	f.do(h, oauthRequest("GET", "/healthz"), 200)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		body := f.do(h, oauthRequest("GET", path), 200).Body.String()
		if !strings.Contains(body, publicMCPOrigin+"/mcp") {
			t.Fatal(body)
		}
	}
	discovery := f.do(h, oauthRequest("GET", "/.well-known/oauth-authorization-server"), 200).Body.String()
	for _, address := range []string{publicMCPOrigin + "/.idp/auth", publicMCPOrigin + "/.idp/token"} {
		if !strings.Contains(discovery, address) || strings.Contains(discovery, otherOrigin) {
			t.Fatal(discovery)
		}
	}
	if strings.Contains(discovery, "registration_endpoint") || !strings.Contains(discovery, `"client_id_metadata_document_supported":true`) {
		t.Fatal(discovery)
	}
	f.do(h, oauthRequest("POST", "/.idp/register"), 404)
	reject := func(handler http.Handler, token string) {
		for _, method := range []string{"POST", "GET", "DELETE"} {
			r := httptest.NewRequest(method, "/mcp", nil)
			if token != "" {
				r.Header.Set("Authorization", "Bearer "+token)
			}
			w := f.do(handler, r, 401)
			if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("WWW-Authenticate"), publicMCPOrigin+"/.well-known/oauth-protected-resource/mcp") {
				t.Fatal(w.Header())
			}
		}
	}
	for _, token := range []string{"", "retired-static-token", "dex-token", cfg.keys.Body} {
		reject(h, token)
	}
	verifier := oauth2.GenerateVerifier()
	for key, value := range map[string]string{"client_id": "https://chatgpt.com.evil.example/oauth/client.json", "redirect_uri": "https://chatgpt.com/connector/oauth/other", "code_challenge_method": "plain", "resource": otherOrigin + "/mcp", "scope": "write"} {
		q := authParams(verifier)
		q.Set(key, value)
		f.do(h, oauthRequest("POST", "/.idp/auth?"+q.Encode()), 400)
	}
	path := "/.idp/auth?" + authParams(verifier).Encode()
	r := oauthRequest("POST", path)
	r.Header.Set("Origin", otherOrigin)
	f.do(h, r, 403)
	f.metadata = "wrong"
	f.do(h, oauthRequest("POST", path), 400)
	f.metadata = chatID
	f.owner = "other@example.com"
	f.authorize(h, verifier, 403)
	f.owner = email
	f.verified = false
	f.authorize(h, verifier, 403)
	f.verified = true
	code := f.authorize(h, verifier, 302)
	for key, value := range map[string]string{"client_id": "https://chatgpt.com/oauth/client.json", "code_verifier": oauth2.GenerateVerifier(), "resource": otherOrigin + "/mcp", "redirect_uri": chatRedirect + "2", "grant_type": "password", "client_secret": "secret"} {
		params := codeParams(code, verifier)
		params.Set(key, value)
		f.exchange(h, params, 400)
	}
	params := codeParams(code, verifier)
	access, refresh := f.exchange(h, params, 200)
	f.exchange(h, params, 400)
	reject(h, refresh)
	if err := closeDB(); err != nil {
		t.Fatal(err)
	}
	changed := cfg
	changed.oauth.Email = "changed@example.com"
	alt, closeAlt, err := changed.open()
	if err != nil {
		t.Fatal(err)
	}
	reject(alt, access)
	closeAlt()
	restarted, closeNew, err := cfg.open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeNew()
	if tools, err := mcpClient(t, restarted, access).ListTools(t.Context(), nil); err != nil || len(tools.Tools) != 3 {
		t.Fatalf("tools after restart: %v", err)
	}
	refreshParams := url.Values{"client_id": {chatID}, "grant_type": {"refresh_token"}, "refresh_token": {refresh}, "resource": {publicMCPOrigin + "/mcp"}}
	next, rotated := f.exchange(restarted, refreshParams, 200)
	if next == access || rotated == refresh {
		t.Fatal("tokens not rotated")
	}
	reject(restarted, access)
	mcpClient(t, restarted, next)
	f.exchange(restarted, refreshParams, 400)
	reject(restarted, next)
	refreshParams.Set("refresh_token", rotated)
	f.exchange(restarted, refreshParams, 400)
}

func TestMCPOverlappingLogins(t *testing.T) {
	f := newOAuthFixture(t)
	h, closeDB, err := (config{origin: publicMCPOrigin, dir: t.TempDir(), oauth: f.config}).open()
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	jar, _ := cookiejar.New(nil)
	origin, _ := url.Parse(publicMCPOrigin)
	type login struct{ verifier, challenge, callback string }
	var tabs [2]login
	for i := range tabs {
		verifier := oauth2.GenerateVerifier()
		req := oauthRequest("POST", "/.idp/auth?"+authParams(verifier).Encode())
		for _, cookie := range jar.Cookies(origin) {
			req.AddCookie(cookie)
		}
		res := f.do(h, req, 303).Result()
		jar.SetCookies(origin, res.Cookies())
		dex, err := res.Location()
		if err != nil {
			t.Fatal(err)
		}
		tabs[i] = login{verifier, dex.Query().Get("code_challenge"), "/.auth/oidc/callback?code=dex-code&state=" + dex.Query().Get("state")}
	}
	for _, tab := range tabs {
		f.challenge = tab.challenge
		req := oauthRequest("GET", tab.callback)
		for _, cookie := range jar.Cookies(origin) {
			req.AddCookie(cookie)
		}
		res := f.do(h, req, 302).Result()
		jar.SetCookies(origin, res.Cookies())
		redirect, err := res.Location()
		if err != nil {
			t.Fatal(err)
		}
		f.exchange(h, codeParams(redirect.Query().Get("code"), tab.verifier), 200)
	}
	if len(jar.Cookies(origin)) != 0 {
		t.Fatal("completed login left cookies behind")
	}
}

func TestMCPPublicOriginConfig(t *testing.T) {
	t.Setenv("MCP_PUBLIC_ORIGIN", publicMCPOrigin)
	t.Setenv("MCP_DEX_CLIENT_ID", "test")
	t.Setenv("MCP_DEX_CLIENT_SECRET", "fixture")
	t.Setenv("MCP_DEX_ISSUER", dexOrigin)
	t.Setenv("MCP_ALLOWED_EMAIL", email)
	t.Setenv("XUNJI_BODY_KEY", "  ")
	t.Setenv("XUNJI_TRAIN_KEY", " synthetic ")
	t.Setenv("LISTEN_ADDR", "")
	t.Setenv("DATA_DIR", "")
	cfg := fromEnv()
	if cfg.keys.Body != "" || cfg.keys.Train != "synthetic" || cfg.dir != "data" || cfg.addr != ":8080" || cfg.oauth.Validate(cfg.origin) != nil {
		t.Fatal("invalid env")
	}
	cfg.dir = t.TempDir()
	cfg.addr = "127.0.0.1:0"
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := serve(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"http://xunji.example", publicMCPOrigin + "/mcp", publicMCPOrigin + "/?q=x", publicMCPOrigin + "#fragment", publicMCPOrigin + "%2f", publicMCPOrigin + "/%2f"} {
		cfg.origin = invalid
		if _, _, err := cfg.open(); err == nil || !strings.Contains(err.Error(), "MCP_PUBLIC_ORIGIN") {
			t.Fatalf("invalid origin %q: %v", invalid, err)
		}
	}
}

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
