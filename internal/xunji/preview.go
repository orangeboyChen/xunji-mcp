package xunji

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"reflect"
	"time"
)

type preview struct {
	owner, endpoint string
	body            object
	expires         time.Time
	busy            bool
	customKeys      map[string]string
}

func (s *service) stage(ctx context.Context, owner, endpoint string, p object) (any, error) {
	id := rand.Text()
	var check any
	var customKeys map[string]string
	var err error
	switch endpoint {
	case putTrain:
		if err := s.checkTraining(p["trains"]); err != nil {
			return nil, err
		}
		p = object{"schema_version": "train_open_api_v2", "res": p["trains"], "include_full_data": true}
	case putBody:
		for _, v := range arr(p["records"]) {
			if !validDate(obj(v)["datestr"]) {
				return nil, errDate
			}
		}
		p["schema_version"] = "body_open_api_v1"
	case putFood:
		for _, v := range arr(p["foods"]) {
			if !s.mealDate(obj(v)["date"]) {
				return nil, errDate
			}
		}
	case custom:
		food := obj(p["food"])
		ntr := obj(food["ntr"])
		if units, ok := ntr["foodUnit"]; ok && !reflect.DeepEqual(units, food["units"]) {
			return nil, errors.New("food units disagree")
		}
		ntr["foodUnit"] = food["units"]
	case applyMeal:
		p = obj(p["application"])
		for _, field := range []string{"dry_run", "confirmed", "client_request_id", "authorization", "api_key", "key"} {
			if _, ok := p[field]; ok {
				return nil, errors.New("reserved application field")
			}
		}
	case mutate:
		if err := validateTemplateInputs(p); err != nil {
			return nil, err
		}
		current, err := s.call(ctx, syncTpl, object{})
		if err != nil {
			return nil, err
		}
		if err := validateTemplates(p, obj(current)); err != nil {
			return nil, err
		}
		customKeys, err = s.planCustomMovements(p, obj(current))
		if err != nil {
			return nil, err
		}

	default:
		return nil, errors.New("unsupported write")
	}
	// These two APIs do not document a dry run. Do not call them before consent.
	if endpoint != mutate && endpoint != applyMeal {
		dry := maps.Clone(p)
		dry["client_request_id"] = id + "-dry"
		dry["dry_run"] = true
		check, err = s.call(ctx, endpoint, dry)
		if err != nil {
			return nil, err
		}
	}
	now := s.now()
	expires := now.Add(15 * time.Minute)
	v := &preview{owner: owner, endpoint: endpoint, body: p, expires: expires, customKeys: customKeys}
	if s.shared != nil {
		if err := s.shared.save(ctx, id, v, now); err != nil {
			return nil, err
		}
	} else {
		s.mu.Lock()
		for k, v := range s.pending {
			if !v.expires.After(now) && !v.busy {
				delete(s.pending, k)
			}
		}
		if len(s.pending) >= 32 {
			s.mu.Unlock()
			return nil, errors.New("too many pending previews")
		}
		s.pending[id] = v
		s.mu.Unlock()
	}
	return object{"preview_id": id, "expires_at": expires, "changes": p, "dry_run_result": check, "status": "pending user confirmation"}, nil
}

func (s *service) confirm(ctx context.Context, owner string, input object) (any, error) {
	id := text(input["preview_id"])
	if input["confirmed"] != true {
		return nil, errApproval
	}
	if s.shared != nil {
		return s.shared.confirm(ctx, id, owner, s.now(), func(v *preview) (any, error) { return s.applyPreview(ctx, id, v) })
	}
	s.mu.Lock()
	v := s.pending[id]
	if v == nil || v.busy || v.owner != owner || !v.expires.After(s.now()) {
		s.mu.Unlock()
		return nil, errApproval
	}
	v.busy = true
	s.mu.Unlock()
	data, err := s.applyPreview(ctx, id, v)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		v.busy = false
		return nil, err
	}
	delete(s.pending, id)
	return data, nil
}

func (s *service) applyPreview(ctx context.Context, id string, v *preview) (any, error) {
	body := maps.Clone(v.body)
	if v.endpoint == mutate {
		body["mutation_id"] = id
	} else {
		body["client_request_id"] = id
		body["dry_run"] = false
	}
	if v.endpoint == putBody || v.endpoint == mutate {
		body["confirmed"] = true
	}
	var data any
	var err error
	if len(v.customKeys) != 0 {
		if s.customDB == nil {
			return nil, errors.New("custom movement registry is unavailable")
		}
		var keys map[string]string
		keys, err = s.customDB.resolve(ctx, v.customKeys)
		if err == nil {
			body = bindCustomMovements(body, keys)
		}
	}
	if err == nil {
		data, err = s.call(ctx, v.endpoint, body)
	}

	return data, err
}
