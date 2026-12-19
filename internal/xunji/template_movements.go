package xunji

import "fmt"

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
			return fmt.Errorf("%s: provide native key and label or an exact name already known to the server", field)
		}
		if len(keys[name]) != 1 {
			return fmt.Errorf("%s.name: no unique native key; use verified native movement data; do not guess or switch to lossy simple input", field)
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
