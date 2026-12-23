package mcpoauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// A grant stores only digests of opaque credentials. Each login and authorization
// code is consumed once. An active grant represents one refresh token family.
type grant struct {
	Hash                                string
	Kind, Binding, ClientID             string
	ExpiresAt                           time.Time
	BrowserHash, ClientState, Challenge string
	Refresh                             bool
	RefreshHash                         string
	AccessHash                          string
	AccessUntil                         time.Time
}

func (s *server) save(ctx context.Context, g grant) error {
	return s.db.update(ctx, s.binding, func(tx grantTx) error {
		if g.Kind == "login" {
			n, err := tx.prune(time.Now())
			if err != nil {
				return err
			}
			if n >= 1024 {
				return errors.New("grant limit reached")
			}
		}
		return tx.put(g)
	})
}

func (s *server) load(tx grantTx, hash, kind string) (grant, error) {
	g, err := tx.get(hash)
	if err != nil {
		return grant{}, err
	}
	if g.Kind != kind || g.Binding != s.binding || !g.ExpiresAt.After(time.Now()) {
		return grant{}, nil
	}
	return g, nil
}

func digest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
var errGrant = errors.New("invalid grant")

func (s *server) token(w http.ResponseWriter, r *http.Request) {
	fail := func(code string) { writeJSON(w, 400, map[string]string{"error": code}) }
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" || r.ParseForm() != nil || !s.validParams(r.PostForm) {
		fail("invalid_request")
		return
	}
	q := r.PostForm
	id := q.Get("client_id")
	if callbackFor(id) == "" || r.Header.Get("Authorization") != "" || q.Has("client_secret") || q.Has("client_assertion") {
		fail("invalid_client")
		return
	}
	if q.Get("grant_type") != "authorization_code" && q.Get("grant_type") != "refresh_token" {
		fail("unsupported_grant_type")
		return
	}
	var tokens map[string]any
	err := s.db.update(r.Context(), s.binding, func(tx grantTx) error {
		var err error
		tokens, err = s.exchange(tx, q)
		return err
	})
	switch {
	case errors.Is(err, errGrant), err == nil && tokens == nil:
		fail("invalid_grant")
	case err != nil:
		writeJSON(w, 503, map[string]string{"error": "temporarily_unavailable"})
	default:
		writeJSON(w, 200, tokens)
	}
}

func (s *server) exchange(tx grantTx, q url.Values) (map[string]any, error) {
	id := q.Get("client_id")
	var g grant
	var family string
	if q.Get("grant_type") == "authorization_code" {
		verifier := q.Get("code_verifier")
		if q.Get("redirect_uri") != callbackFor(id) || !verifierPattern.MatchString(verifier) {
			return nil, errGrant
		}
		var err error
		g, err = s.load(tx, digest(q.Get("code")), "code")
		if err != nil {
			return nil, err
		}
		if g.ClientID != id || g.Challenge != oauth2.S256ChallengeFromVerifier(verifier) {
			return nil, errGrant
		}
		if err := tx.delete(g.Hash); err != nil {
			return nil, err
		}
		family = rand.Text()
		g.Hash = digest(family)
		g.Kind = "active"
		g.Challenge = ""
		g.ExpiresAt = time.Now().Add(30 * 24 * time.Hour)
	} else {
		token := q.Get("refresh_token")
		var ok bool
		family, _, ok = strings.Cut(token, ".")
		if !ok {
			return nil, errGrant
		}
		var err error
		g, err = s.load(tx, digest(family), "active")
		if err != nil {
			return nil, err
		}
		if g.ClientID != id || !g.Refresh {
			return nil, errGrant
		}
		// The first random component identifies a secret family. Reuse of an
		// earlier generation revokes the family, including its current access token.
		if g.RefreshHash != digest(token) {
			return nil, tx.delete(g.Hash)
		}
	}
	lifetime := min(time.Hour, time.Until(g.ExpiresAt))
	access := rand.Text()
	g.AccessHash = digest(access)
	g.AccessUntil = time.Now().Add(lifetime)
	result := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": int(lifetime.Seconds())}
	if g.Refresh {
		token := family + "." + rand.Text()
		g.RefreshHash = digest(token)
		result["refresh_token"] = token
	}
	return result, tx.put(g)
}
