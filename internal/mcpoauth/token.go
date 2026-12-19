package mcpoauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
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

var bucket = []byte("grants")

func put(b *bolt.Bucket, g grant) error {
	data, err := json.Marshal(g)
	if err != nil {
		return err
	}
	return b.Put([]byte(g.Hash), data)
}

func (s *server) save(g grant) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(bucket)
		if err != nil {
			return err
		}
		if g.Kind == "login" {
			var expired []string
			if err := b.ForEach(func(k, v []byte) error {
				var old grant
				if err := json.Unmarshal(v, &old); err != nil {
					return err
				}
				if !old.ExpiresAt.After(time.Now()) {
					expired = append(expired, string(k))
				}
				return nil
			}); err != nil {
				return err
			}
			for _, k := range expired {
				if err := b.Delete([]byte(k)); err != nil {
					return err
				}
			}
			if b.Stats().KeyN >= 1024 {
				return errors.New("grant limit reached")
			}
		}
		return put(b, g)
	})
}

func (s *server) load(b *bolt.Bucket, hash, kind string) grant {
	var g grant
	if b == nil || json.Unmarshal(b.Get([]byte(hash)), &g) != nil || g.Kind != kind || g.Binding != s.binding || !g.ExpiresAt.After(time.Now()) {
		return grant{}
	}
	return g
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
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		tokens, err = s.exchange(tx.Bucket(bucket), q)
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

func (s *server) exchange(b *bolt.Bucket, q url.Values) (map[string]any, error) {
	id := q.Get("client_id")
	var g grant
	var family string
	if q.Get("grant_type") == "authorization_code" {
		verifier := q.Get("code_verifier")
		if q.Get("redirect_uri") != callbackFor(id) || !verifierPattern.MatchString(verifier) {
			return nil, errGrant
		}
		g = s.load(b, digest(q.Get("code")), "code")
		if g.ClientID != id || g.Challenge != oauth2.S256ChallengeFromVerifier(verifier) {
			return nil, errGrant
		}
		if err := b.Delete([]byte(g.Hash)); err != nil {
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
		g = s.load(b, digest(family), "active")
		if g.ClientID != id || !g.Refresh {
			return nil, errGrant
		}
		// The first random component identifies a secret family. Reuse of an
		// earlier generation revokes the family, including its current access token.
		if g.RefreshHash != digest(token) {
			return nil, b.Delete([]byte(g.Hash))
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
	return result, put(b, g)
}
