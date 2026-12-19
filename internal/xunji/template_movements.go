package xunji

import (
	"context"
	"fmt"
	"slices"
)

func (s *service) findNativeMovements(ctx context.Context, _ string, p object) (any, error) {
	var current object
	includeSynced := p["include_agent_templates"] == true
	if includeSynced {
		res, err := s.call(ctx, syncTpl, object{})
		if err != nil {
			return nil, err
		}
		current = obj(res)
	}
	idx := nativeMovements(s.nativeCatalog, current)
	out := make([]object, 0, len(arr(p["names"])))
	for _, v := range arr(p["names"]) {
		name := text(v)
		keys := idx[name]
		ordered := make([]string, 0, len(keys))
		for key := range keys {
			ordered = append(ordered, key)
		}
		slices.Sort(ordered)
		candidates := make([]object, 0, len(ordered))
		for _, key := range ordered {
			candidates = append(candidates, object{"key": key, "label": name, "sources": keys[key]})
		}
		status := "not_found"
		if len(candidates) == 1 {
			status = "matched"
		} else if len(candidates) > 1 {
			status = "ambiguous"
		}
		out = append(out, object{"name": name, "status": status, "matches": candidates})
	}
	return object{"results": out, "included_agent_templates": includeSynced, "local_catalog_loaded": len(s.nativeCatalog) != 0}, nil
}

func resolveNewTemplateMovements(p object, keys nativeIndex) error {
	resolve := func(m object, field string, group bool) error {
		if text(m["key"]) != "" && text(m["label"]) != "" {
			return nil
		}
		if group {
			return fmt.Errorf("%s: a native superset requires its known key and label", field)
		}
		name := text(m["name"])
		if name == "" {
			return fmt.Errorf("%s: provide native key and label or an exact name resolved by xunji_find_native_movement", field)
		}
		if len(keys[name]) != 1 {
			return fmt.Errorf("%s.name: no unique native key; use xunji_find_native_movement to check available sources; do not guess or switch to lossy simple input", field)
		}
		for key := range keys[name] {
			m["key"], m["label"] = key, name
		}
		delete(m, "name") // MCP convenience field; not part of the upstream native format.
		return nil
	}

	for i, raw := range arr(p["upserts"]) {
		item := obj(raw)
		if text(item["client_id"]) == "" {
			continue // Edits are native round-trips, never substitutions.
		}
		for j, rawMove := range arr(item["movement"]) {
			m := obj(rawMove)
			field := fmt.Sprintf("upserts[%d].movement[%d]", i, j)
			if err := resolve(m, field, m["moves"] != nil); err != nil {
				return err
			}
			for k, round := range arr(m["moves"]) {
				for l, child := range arr(round) {
					if err := resolve(obj(child), fmt.Sprintf("%s.moves[%d][%d]", field, k, l), false); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}
