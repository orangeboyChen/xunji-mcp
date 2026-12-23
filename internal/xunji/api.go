// Package xunji exposes a fixed set of Open API operations. Tool arguments
// can never select a host, supply credentials or bypass a write preview.
package xunji

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type Keys struct{ Train, Food, Search, Body, Template string }
type object = map[string]any

const (
	trains    = "https://trains.xunjiapp.cn"
	api       = "https://api.xunjiapp.cn"
	meals     = "https://eatings.xunjiapp.cn/open/food"
	getTrain  = trains + "/api_trains_for_llm_v2"
	putTrain  = trains + "/api_upsert_trains_for_llm_v2"
	plans     = api + "/open/plan/query_gzip"
	search    = api + "/open_agent/food/search_gzip"
	getFood   = meals + "/query_gzip"
	putFood   = meals + "/upsert_gzip"
	custom    = meals + "/custom/upsert_gzip"
	listMeals = meals + "/templates/list_gzip"
	applyMeal = meals + "/templates/apply_gzip"
	getBody   = api + "/open/body/query_gzip"
	putBody   = api + "/open/body/upsert_gzip"
	syncTpl   = trains + "/api_agent_templates_sync_for_llm_v2"
	mutate    = trains + "/api_agent_templates_mutate_for_llm_v1"
)

type entry struct {
	data  any
	until time.Time
}

type service struct {
	keys          Keys
	movementNames []string
	client        *http.Client
	logger        *slog.Logger
	customDB      *CustomRegistry
	shared        *PostgresPreviewStore
	now           func() time.Time
	mu            sync.Mutex
	next          map[string]time.Time
	cache         map[[32]byte]entry
	generation    uint64
	pending       map[string]*preview
}

func newService(keys Keys) *service {
	return &service{keys: keys, logger: slog.Default(), now: time.Now, next: make(map[string]time.Time), cache: make(map[[32]byte]entry), pending: make(map[string]*preview),
		client: &http.Client{Timeout: 18 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (s *service) credential(endpoint string) string {
	switch endpoint {
	case getTrain, putTrain, plans:
		return s.keys.Train
	case search:
		return s.keys.Search
	case getFood, putFood, custom, listMeals, applyMeal:
		return s.keys.Food
	case getBody, putBody:
		return s.keys.Body
	case syncTpl, mutate:
		return s.keys.Template
	}
	return ""
}

func quota(endpoint string, p object) (string, time.Duration) {
	interval := 15 * time.Second
	switch endpoint {
	case getTrain:
		if p["include_full_data"] == true {
			interval *= 2
		}
		return fmt.Sprint(endpoint, p["datestr"], p["include_full_data"]), interval
	case putTrain:
		return endpoint + text(first(p["res"])["datestr"]), 45 * time.Second
	case plans:
		return fmt.Sprint(endpoint, p["action"], p["plan_ref"]), interval
	case syncTpl, mutate:
		interval = 5 * time.Second
	}
	return endpoint, interval
}

// Wait once for the local quota. Never retry a network request implicitly.
func (s *service) call(ctx context.Context, endpoint string, p object) (any, error) {
	key := s.credential(endpoint)
	if key == "" {
		return nil, errors.New("feature disabled")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	bucket, interval := quota(endpoint, p)
	cacheable := s.shared == nil && (endpoint == getTrain || endpoint == getFood || endpoint == getBody || endpoint == plans || endpoint == search || endpoint == listMeals)
	hash := sha256.Sum256(append([]byte(endpoint), body...))
	if s.shared != nil {
		wait, err := s.shared.reserve(ctx, bucket, interval)
		if err != nil {
			return nil, err
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		result, retry, err := s.fetch(req, endpoint)
		if retry > 0 {
			if rateErr := s.shared.deferQuota(ctx, bucket, retry); rateErr != nil {
				return nil, rateErr
			}
		}
		return result, err
	}
	s.mu.Lock()
	now := s.now()
	if hit := s.cache[hash]; hit.until.After(now) {
		s.mu.Unlock()
		return hit.data, nil
	}
	for name, until := range s.next {
		if !until.After(now) {
			delete(s.next, name)
		}
	}
	start := s.next[bucket]
	if start.Before(now) {
		start = now
	}
	if start.Sub(now) > 45*time.Second {
		s.mu.Unlock()
		return nil, errors.New("rate limited, wait before retrying")
	}
	s.next[bucket] = start.Add(interval)
	generation := s.generation
	s.mu.Unlock()
	if wait := start.Sub(now); wait > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	result, retry, err := s.fetch(req, endpoint)
	s.mu.Lock()
	defer s.mu.Unlock()
	if retry > 0 && s.next[bucket].Before(s.now().Add(retry)) {
		s.next[bucket] = s.now().Add(retry)
	}
	if cacheable && err == nil && generation == s.generation {
		if len(s.cache) >= 32 {
			clear(s.cache)
		}
		s.cache[hash] = entry{result, s.now().Add(60 * time.Second)}
	} else if !cacheable && endpoint != syncTpl && p["dry_run"] != true {
		// A lost response may still mean that the change was committed.
		clear(s.cache)
		s.generation++
	}
	return result, err
}

func (s *service) fetch(req *http.Request, endpoint string) (data any, retryDelay time.Duration, err error) {
	began := time.Now()
	status := 0
	failure := ""
	defer func() {
		level, outcome := slog.LevelDebug, "ok"
		if err != nil {
			level, outcome = slog.LevelWarn, "failed"
		}
		// The path is a compile-time API choice; never log headers, query
		// parameters, payloads or even raw transport errors.
		attrs := []any{"path", req.URL.Path, "http_status", status, "outcome", outcome, "duration_ms", time.Since(began).Milliseconds()}
		if failure != "" {
			attrs = append(attrs, "failure", failure)
		}
		s.logger.Log(req.Context(), level, "xunji upstream request", attrs...)
	}()
	res, err := s.client.Do(req)
	if err != nil {
		failure = "transport"
		return nil, 0, errors.New("Xunji connection failed, outcome unknown")
	}
	status = res.StatusCode
	defer res.Body.Close()
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(raw) > limit {
		failure = "response_body"
		return nil, 0, errors.New("incomplete or oversized response")
	}
	var doc object
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if !json.Valid(raw) || dec.Decode(&doc) != nil || len(doc) == 0 {
		failure = "invalid_response"
		return nil, 0, fmt.Errorf("invalid Xunji response (HTTP %d)", res.StatusCode)
	}
	data = doc["res"]
	retry := num(doc["retry_after_ms"])
	if retry == 0 {
		retry = num(obj(data)["retry_after_ms"])
	}
	if retry > 0 {
		failure = "rate_limited"
		return nil, time.Duration(min(retry, 86400000)) * time.Millisecond, fmt.Errorf("Xunji rate limit, retry_after_ms=%d", retry)
	}
	template := endpoint == syncTpl || endpoint == mutate
	if template && data == nil {
		data = doc
	}
	strict := !template && endpoint != getTrain && endpoint != putTrain && endpoint != plans
	if res.StatusCode/100 != 2 || doc["success"] == false || (strict && doc["success"] != true) || data == nil || doc["error"] != nil && doc["error"] != false && doc["error"] != "" {
		failure = "upstream_rejected"
		// Only allow known error labels through. Upstreams may echo credentials.
		for _, label := range []string{"apikey invalid", "apikey missing", "仅VIP可用", "too frequent", "version conflict", "content safety rejected", "movement not found", "user confirmation required", "template limit exceeded", "sets invalid", "movements invalid"} {
			if bytes.Contains(raw, []byte(label)) {
				return nil, 0, errors.New("Xunji: " + label)
			}
		}
		return nil, 0, fmt.Errorf("Xunji rejected the operation (HTTP %d)", res.StatusCode)
	}
	for _, k := range []string{s.keys.Train, s.keys.Body, s.keys.Food, s.keys.Template, s.keys.Search} {
		if k != "" && bytes.Contains(raw, []byte(k)) {
			failure = "unsafe_response"
			return nil, 0, errors.New("unsafe upstream response")
		}
	}
	return data, 0, nil
}

func obj(v any) object { m, _ := v.(object); return m }
func arr(v any) []any  { a, _ := v.([]any); return a }
func first(v any) object {
	a := arr(v)
	if len(a) == 0 {
		return nil
	}
	return obj(a[0])
}
func text(v any) string { a, _ := v.(string); return a }
func num(v any) int     { i, _ := strconv.Atoi(fmt.Sprint(v)); return i }
