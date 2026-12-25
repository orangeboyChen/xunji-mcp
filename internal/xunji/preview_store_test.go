package xunji

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func pgPreviewFixture(t *testing.T) (*PostgresPreviewStore, *PostgresPreviewStore) {
	t.Helper()
	dsn := os.Getenv("XUNJI_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	other, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(other.Close)
	sum := sha256.Sum256([]byte(rand.Text()))
	scope := hex.EncodeToString(sum[:])
	a, err := OpenPostgresPreviewStore(ctx, pool, scope)
	if err != nil {
		t.Fatal(err)
	}
	b, err := OpenPostgresPreviewStore(ctx, other, scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		pool.Exec(ctx, "DELETE FROM xunji_pending_previews WHERE scope=$1", scope)
		pool.Exec(ctx, "DELETE FROM xunji_upstream_quota WHERE scope=$1", scope)
	})
	return a, b
}

func TestSharedPreviewAcrossReplicas(t *testing.T) {
	a, b := pgPreviewFixture(t)
	left, right := newService(Keys{Template: "fixture"}), newService(Keys{Template: "fixture"})
	left.shared = a
	right.shared = b
	left.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != syncTpl {
			t.Fatal("preview attempted to mutate")
		}
		return response(`{"template_versions":{}}`), nil
	})
	started, release := make(chan struct{}), make(chan struct{})
	bodyCh := make(chan object, 1)
	right.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != mutate {
			return nil, fmt.Errorf("unexpected endpoint")
		}
		var body object
		d := json.NewDecoder(r.Body)
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			return nil, err
		}
		bodyCh <- body
		close(started)
		<-release
		return response(`{"applied":[]}`), nil
	})
	p := object{"upserts": []any{object{"client_id": "fixture", "name": "训练 A", "movement": []any{object{"key": "benchpress", "label": "杠铃卧推", "sets": []any{object{"reps": "10", "weight": "40", "app_number": json.Number("9007199254740993")}}}}, "rules": object{}}}}
	staged, err := left.stage(t.Context(), "owner", mutate, p)
	if err != nil {
		t.Fatal(err)
	}
	id := text(obj(staged)["preview_id"])
	input := object{"preview_id": id, "confirmed": true}
	if _, err = right.confirm(t.Context(), "wrong-owner", input); !errors.Is(err, errApproval) {
		t.Fatal("wrong owner accepted", err)
	}
	if _, err = right.confirm(t.Context(), "owner", object{"preview_id": id}); !errors.Is(err, errApproval) {
		t.Fatal("unconfirmed accepted", err)
	}
	done := make(chan error, 1)
	go func() { _, err := right.confirm(t.Context(), "owner", input); done <- err }()
	<-started
	if _, err = left.confirm(t.Context(), "owner", input); !errors.Is(err, errApproval) {
		t.Error("duplicate concurrent confirmation accepted", err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	got := <-bodyCh
	want := mapsCopyForTest(p)
	want["mutation_id"] = id
	want["confirmed"] = true
	expected, _ := json.Marshal(want)
	actual, _ := json.Marshal(got)
	if !bytes.Equal(expected, actual) {
		t.Fatalf("body changed: %s != %s", actual, expected)
	}
	if _, err = left.confirm(t.Context(), "owner", input); !errors.Is(err, errApproval) {
		t.Fatal("consumed confirmation accepted", err)
	}
}

func mapsCopyForTest(in object) object {
	out := object{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestSharedPreviewRetryExpiryQuota(t *testing.T) {
	a, b := pgPreviewFixture(t)
	ctx := t.Context()
	now := time.Now()
	v := &preview{owner: "owner", endpoint: putBody, body: object{"records": []any{}}, expires: now.Add(time.Minute), customKeys: map[string]string{"exercise": "key"}}
	if err := a.save(ctx, "retry", v, now); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("upstream unreachable")
	if _, err := b.confirm(ctx, "retry", "owner", now, func(*preview) (any, error) { return nil, boom }); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := a.confirm(ctx, "retry", "owner", now, func(p *preview) (any, error) {
		if p.customKeys["exercise"] != "key" {
			t.Fatal("custom plan lost")
		}
		return "ok", nil
	}); err != nil {
		t.Fatal(err)
	}
	v.expires = now.Add(-time.Second)
	if err := a.save(ctx, "expired", v, now); err != nil {
		t.Fatal(err)
	}
	if _, err := b.confirm(ctx, "expired", "owner", now, func(*preview) (any, error) { t.Fatal("expired applied"); return nil, nil }); !errors.Is(err, errApproval) {
		t.Fatal(err)
	}
	if err := b.Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	v.expires = now.Add(time.Minute)
	for i := 0; i < 32; i++ {
		if err := a.save(ctx, fmt.Sprint(i), v, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.save(ctx, "over-limit", v, now); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatal(err)
	}
	if err := a.Prune(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := b.save(ctx, "new", v, now); err != nil {
		t.Fatal(err)
	}

	// Two replicas share the same reservation and retry-after windows.
	var wg sync.WaitGroup
	waits := make(chan time.Duration, 2)
	errs := make(chan error, 2)
	for _, s := range []*PostgresPreviewStore{a, b} {
		wg.Add(1)
		go func(s *PostgresPreviewStore) {
			defer wg.Done()
			w, e := s.reserve(ctx, "quota", 5*time.Second)
			waits <- w
			errs <- e
		}(s)
	}
	wg.Wait()
	close(waits)
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	first, second := <-waits, <-waits
	if min(first, second) > time.Second || max(first, second) < 4*time.Second {
		t.Fatalf("reservations not serialized: %v %v", first, second)
	}
	if err := a.deferQuota(ctx, "quota", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := b.reserve(ctx, "quota", 5*time.Second); err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatal(err)
	}
	if err := a.Prune(ctx, time.Now().Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if wait, err := b.reserve(ctx, "quota", 5*time.Second); err != nil || wait > time.Second {
		t.Fatalf("quota prune: %v %v", wait, err)
	}
}

func TestSharedStateFailures(t *testing.T) {
	a, b := pgPreviewFixture(t)
	ctx := t.Context()
	now := time.Now()
	if _, err := OpenPostgresPreviewStore(ctx, a.pool, "bad"); err == nil {
		t.Fatal("invalid scope accepted")
	}
	cfg := a.pool.Config()
	cfg.MaxConns = 1
	narrow, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer narrow.Close()
	if _, err = OpenPostgresPreviewStore(ctx, narrow, a.scope); err == nil {
		t.Fatal("one connection pool accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = OpenPostgresPreviewStore(cancelled, a.pool, a.scope); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
	if err = a.Prune(cancelled, now); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
	v := &preview{owner: "owner", endpoint: mutate, body: object{}, expires: now.Add(time.Minute)}
	if err = a.save(cancelled, "fixture", v, now); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
	if err = a.save(ctx, "bad", &preview{body: object{"unserializable": make(chan int)}}, now); err == nil {
		t.Fatal("invalid payload accepted")
	}
	if _, err = a.reserve(cancelled, "quota", time.Second); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
	if err = a.deferQuota(cancelled, "quota", time.Second); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
	for i := 0; i < cap(a.confirmSlots); i++ {
		a.confirmSlots <- struct{}{}
	}
	if _, err = a.confirm(cancelled, "fixture", "owner", now, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for i := 0; i < cap(a.confirmSlots); i++ {
		<-a.confirmSlots
	}
	// Persisted corruption must never become an upstream write.
	if err = a.save(ctx, "corrupt", v, now); err != nil {
		t.Fatal(err)
	}
	if _, err = a.pool.Exec(ctx, "UPDATE xunji_pending_previews SET body=$1 WHERE scope=$2 AND id='corrupt'", []byte("{"), a.scope); err != nil {
		t.Fatal(err)
	}
	if _, err = b.confirm(ctx, "corrupt", "owner", now, func(*preview) (any, error) { t.Fatal("corrupt preview applied"); return nil, nil }); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
	s := newService(Keys{Template: "fixture"})
	s.shared = a
	s.client.Transport = transport(func(*http.Request) (*http.Response, error) { return response(`{"retry_after_ms":60000}`), nil })
	if _, err = s.call(ctx, mutate, object{}); err == nil || !strings.Contains(err.Error(), "retry_after_ms") {
		t.Fatal(err)
	}
	if _, err = s.call(ctx, mutate, object{}); err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatal(err)
	}
	if _, err = s.call(cancelled, syncTpl, object{}); !errors.Is(err, errPreviewDB) {
		t.Fatal(err)
	}
}

func TestShareQuotaAcrossAuthenticationScopes(t *testing.T) {
	original, _ := pgPreviewFixture(t)
	other := sha256.Sum256([]byte(rand.Text()))
	replacement, err := OpenPostgresPreviewStore(t.Context(), original.pool, hex.EncodeToString(other[:]))
	if err != nil {
		t.Fatal(err)
	}
	if err = replacement.SetQuotaScope(original.scope); err != nil {
		t.Fatal(err)
	}
	if err = replacement.SetQuotaScope("invalid-scope"); err == nil {
		t.Fatal("invalid quota scope accepted")
	}
	const bucket = "fixture-cutover"
	if err = original.deferQuota(t.Context(), bucket, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	wait, err := replacement.reserve(t.Context(), bucket, time.Second)
	if err != nil || wait < 5*time.Second {
		t.Fatalf("existing cooldown was lost: %v %v", wait, err)
	}
	if replacement.scope == original.scope {
		t.Fatal("quota override changed preview ownership scope")
	}
}
