package xunji

import (
	"errors"
	"maps"
	"strings"
)

func normalizedMovementName(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func (s *service) planCustomMovements(p, current object) (map[string]string, error) {
	planned := map[string]string{}
	for _, raw := range arr(p["upserts"]) {
		for _, action := range arr(obj(raw)["movement"]) {
			m := obj(action)
			if m["custom"] == true {
				if s.customDB == nil {
					return nil, errors.New("custom movements are disabled")
				}
				normalized := normalizedMovementName(text(m["name"]))
				for _, official := range s.movementNames {
					if normalizedMovementName(official) == normalized {
						return nil, errors.New("use the exact official movement name without custom")
					}
				}
				planned[normalized] = ""
			}
		}
	}
	if len(planned) == 0 {
		return nil, nil
	}
	// Adopt identities already confirmed in upstream templates, including
	// custom keys from deployments without a persisted registry yet.
	for _, template := range arr(current["templates"]) {
		for _, action := range arr(obj(template)["movement"]) {
			m := obj(action)
			n := normalizedMovementName(text(m["label"]))
			preferred, wanted := planned[n]
			key := text(m["key"])
			if !wanted || !validCatalogField(key) || (!strings.HasPrefix(key, "mcp-custom-") && !strings.HasPrefix(key, "agent-custom-")) {
				continue
			}
			if preferred != "" && preferred != key {
				return nil, errors.New("existing templates contain conflicting custom keys for the requested movement")
			}
			planned[n] = key
		}
	}
	return planned, nil
}

func bindCustomMovements(body object, keys map[string]string) object {
	if len(keys) == 0 {
		return body
	}
	next := maps.Clone(body)
	upserts := make([]any, 0, len(arr(body["upserts"])))
	for _, raw := range arr(body["upserts"]) {
		item := maps.Clone(obj(raw))
		if item["movement"] != nil {
			moves := make([]any, 0, len(arr(item["movement"])))
			for _, action := range arr(item["movement"]) {
				m := obj(action)
				if m["custom"] == true {
					m = maps.Clone(m)
					label := text(m["name"])
					m["key"], m["label"] = keys[normalizedMovementName(label)], label
					delete(m, "custom")
					delete(m, "name")
				}
				moves = append(moves, m)
			}
			item["movement"] = moves
		}
		upserts = append(upserts, item)
	}
	next["upserts"] = upserts
	return next
}
