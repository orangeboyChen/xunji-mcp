package xunji

const templateNamePattern = "^[a-zA-Z0-9一-鿿 ]+$"

const templatePreviewDescription = "Sync and preview a mutation in the single Agent folder. " +
	"For simple new weighted sets, send name, a stable client_id and movements. " +
	"For native creation (bodyweight, timers, per-side settings, rest, notes or supersets), send name, client_id and movement. For a new native action, use native key and label or an exact name from synced templates or these known examples: 死虫, 平板支撑, 自重后弓步. The public name catalog cannot supply native keys. " +
	"For edits, call xunji_get_templates first; send name, template_id, current base_version and movement, preserving unchanged native fields and rules. " +
	"Send exactly one of movement or movements per upsert, never both. " +
	"Maximum 14 templates in the folder, 15 actions per template and 20 sets or rounds per action. " +
	"Do not truncate or delete another template to make room without approval. " +
	"If the folder is absent or deleted, only preview a new template when the user explicitly asked to create one."

func boundedArray(items object, min, max int) object {
	return object{"type": "array", "items": items, "minItems": min, "maxItems": max}
}

func templatePreviewSchema() object {
	name := object{"type": "string", "pattern": templateNamePattern, "description": "Nonblank name: Chinese characters, English letters, digits or ordinary spaces only"}
	folderName := object{"type": "string", "pattern": templateNamePattern, "maxLength": 32, "description": "New folder name, maximum 32 characters"}
	version := object{"type": "integer", "minimum": 0, "description": "Latest version from xunji_get_templates"}
	id := str("Template ID from xunji_get_templates")
	client := str("Stable client ID for creation; reuse for retries")
	number := object{"type": []string{"number", "string"}}
	simpleSet := schema(object{
		"reps": number, "weight": number, "unit": str("Weight unit, for example kg"),
	}, "reps")
	progression := schema(object{
		"start_reps": number, "reps_increment": number, "target_reps": number,
		"weight_increment": number, "reset_reps": number,
	})
	simpleMoves := boundedArray(schema(object{
		"name": str("Official Chinese movement name from xunji_find_movement"),
		"sets": boundedArray(simpleSet, 1, 20), "progression": progression,
	}, "name", "sets"), 1, 15)
	simpleMoves["description"] = "Simple new weighted sets only. Use movement instead to preserve rest, comments, timer, bodyweight or per-side settings."

	// Keep native objects open: edits must round-trip fields that the App may add.
	nativeSet := object{"type": "object", "description": "App-native set; preserve fields returned by the App", "properties": object{
		"reps":          object{"description": "Target reps as a numeric string; document per-side reps in comment"},
		"weight":        object{"description": "Numeric string: load, or added weight for plus_weight; use \"0\" for pure bodyweight"},
		"left_weight":   object{"description": "Left load as a numeric string when singleSide is true"},
		"unit":          object{"description": "Weight unit, e.g. kg"},
		"clock_times":   object{"description": "Target duration, integer seconds"},
		"prepare_times": object{"description": "Preparation duration, integer seconds"},
		"rest_times":    object{"description": "Timed-set rest duration, integer seconds"},
		"time":          object{"description": "Recorded time, not the target; use integer 0 for a new set"},
		"done":          object{"description": "Completion boolean; use false for a new set"},
		"comment":       object{"description": "Set note"},
	}}
	nativeMoves := func(create bool) object {
		identity := func(properties object, required ...string) object {
			properties["key"] = str("Known native key; never guess")
			properties["label"] = str("Native movement label")
			out := object{"type": "object", "properties": properties}
			if len(required) != 0 {
				out["required"] = required
			}
			if create {
				properties["name"] = str("Exact name from a synced Agent template or a documented native example; the MCP resolves it to key and label")
				out["anyOf"] = []object{
					{"required": []string{"key", "label"}},
					{"required": []string{"name"}, "not": object{"anyOf": requiredFields("key", "label", "moves")}},
				}
			} else {
				out["required"] = append(required, "key", "label")
			}
			return out
		}
		child := identity(object{"sets": nativeSet}, "sets")
		child["not"] = object{"required": []string{"moves"}}
		nativeMove := identity(object{
			"exetype":          str("Native type; plus_weight for bodyweight, record for timed work"),
			"restTime":         object{"description": "Rest between ordinary sets, in seconds"},
			"singleSide":       object{"description": "Boolean for separate left and right weights; reps are shared"},
			"timerIsCountDown": object{"description": "Boolean: count down to clock_times"},
			"sets":             boundedArray(nativeSet, 1, 20),
			"moves":            boundedArray(boundedArray(child, 1, 15), 1, 20),
		})
		nativeMove["oneOf"] = []object{{"required": []string{"sets"}}, {"required": []string{"moves"}}}
		out := boundedArray(nativeMove, 1, 15)
		out["description"] = "App-native movements. For supersets use moves[round][child].sets as one object; omit outer sets. For edits preserve all unchanged fields and rules."
		return out
	}

	upsert := schema(object{
		"name": name, "client_id": client, "template_id": id, "base_version": version,
		"movement": object{"description": "Native movements; required for edits and advanced creation"}, "movements": simpleMoves,
		"rules": object{"type": "object", "description": "Native rules; preserve unless the user requested a change"},
		"color": object{"type": "string", "description": "Optional template color"},
	}, "name")
	upsert["oneOf"] = []object{
		{"title": "Create simple weighted template", "required": []string{"client_id", "movements"}, "not": object{"anyOf": requiredFields("template_id", "base_version", "movement")}},
		{"title": "Create native template", "required": []string{"client_id", "movement"}, "properties": object{"movement": nativeMoves(true)}, "not": object{"anyOf": requiredFields("template_id", "base_version", "movements")}},
		{"title": "Edit native template", "required": []string{"template_id", "base_version", "movement"}, "properties": object{"movement": nativeMoves(false)}, "not": object{"anyOf": requiredFields("client_id", "movements")}},
	}
	return schema(object{
		"upserts":       boundedArray(upsert, 0, 14),
		"deletes":       boundedArray(schema(object{"template_id": id, "base_version": version}, "template_id", "base_version"), 0, 14),
		"folder_update": schema(object{"name": folderName, "base_version": version}, "name", "base_version"),
	})
}

func requiredFields(names ...string) []object {
	result := make([]object, 0, len(names))
	for _, name := range names {
		result = append(result, object{"required": []string{name}})
	}
	return result
}
