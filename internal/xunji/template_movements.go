package xunji

import "fmt"

// The public movement catalog has names only. Resolve native identifiers from the
// current Agent folder and the three explicit native examples in the Xunji Skill.
func resolveNewTemplateMovements(p, current object) error {
	keys := map[string]map[string]bool{}
	add := func(label, key string) {
		if label == "" || key == "" {
			return
		}
		if keys[label] == nil {
			keys[label] = map[string]bool{}
		}
		keys[label][key] = true
	}
	add("死虫", "02761201-Dead-Bug_Waist")
	add("平板支撑", "plan-king")
	add("自重后弓步", "f_s_f172")
	for _, t := range arr(current["templates"]) {
		for _, item := range arr(obj(t)["movement"]) {
			m := obj(item)
			if m["moves"] == nil {
				add(text(m["label"]), text(m["key"]))
			}
			for _, round := range arr(m["moves"]) {
				for _, child := range arr(round) {
					c := obj(child)
					add(text(c["label"]), text(c["key"]))
				}
			}
		}
	}

	resolve := func(m object, field string, group bool) error {
		if text(m["key"]) != "" && text(m["label"]) != "" {
			return nil
		}
		if group {
			return fmt.Errorf("%s: a native superset requires its known key and label", field)
		}
		name := text(m["name"])
		if name == "" {
			return fmt.Errorf("%s: provide native key and label or an exact name from xunji_get_templates", field)
		}
		if len(keys[name]) != 1 {
			return fmt.Errorf("%s.name: no unique native key; use a known key and label or use movements only for simple weighted sets", field)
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
