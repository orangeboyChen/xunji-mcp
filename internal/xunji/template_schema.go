package xunji

const templateNamePattern = "^[a-zA-Z0-9一-鿿 ]+$"

const templatePreviewDescription = "Sync and preview a mutation in the single Agent folder. " +
	"For simple templates, call xunji_list_movements without arguments and select each action from the returned official Chinese name table. Pass the chosen name unchanged; if no clear match, ask instead of guessing. For simple new weighted sets, send name, a stable client_id and movements. " +
	"For native creation (bodyweight, timers, per-side settings, rest, notes or supersets), send template name, client_id and movement. For new official movements use the exact Chinese name from xunji_list_movements and omit key and label. If absent and the user explicitly wants a custom action, use its name with custom=true, without inventing a key; the server resolves the stable key after confirmation. Pass native fields unchanged. " +
	"For edits, call xunji_get_templates first; send name, template_id, current base_version and movement, preserving existing keys, labels and rules; added actions can use name. To change double progression, edit the top-level rules entry keyed by the existing movement key; preserve all other rules and sets. " +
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
		"name": str("Exact Chinese name selected from the list returned by xunji_list_movements"),
		"sets": boundedArray(simpleSet, 1, 20), "progression": progression,
	}, "name", "sets"), 1, 15)
	simpleMoves["description"] = "Simple new weighted sets only. Use movement instead to preserve rest, comments, timer, bodyweight or per-side settings."

	// Keep native objects open: edits must round-trip fields that the App may add.
	nativeSet := object{"type": "object", "additionalProperties": true, "description": "App-native set; preserve fields returned by the App", "properties": object{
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
	// Declare both representations directly. Some clients flatten nested union
	// branches before dispatch; the server validates the exclusive choice instead.
	nativeIdentity := object{
		"key":   str("App-native movement key"),
		"label": str("App-native movement label"),
		"name":  str("For a new official movement: exact Chinese name from xunji_list_movements. Xunji resolves it; omit key and label"),
	}
	childProps := object{"sets": nativeSet}
	for k, v := range nativeIdentity {
		childProps[k] = v
	}
	child := object{"type": "object", "additionalProperties": true, "properties": childProps, "required": []string{"sets"}}
	moveProps := object{
		"custom":           object{"type": "boolean", "enum": []bool{true}, "description": "Explicit custom individual movement not present in the official catalog. Supply its name only as identity. The server assigns/reuses a key on confirmation."},
		"exetype":          str("Native type; plus_weight for bodyweight, record for timed work"),
		"restTime":         object{"description": "Rest between ordinary sets, in seconds"},
		"singleSide":       object{"description": "Boolean for separate left and right weights; reps are shared"},
		"timerIsCountDown": object{"description": "Boolean: count down to clock_times"},
		"sets":             boundedArray(nativeSet, 1, 20),
		"moves":            boundedArray(boundedArray(child, 1, 15), 1, 20),
	}
	for k, v := range nativeIdentity {
		moveProps[k] = v
	}
	nativeMoves := boundedArray(object{"type": "object", "additionalProperties": true, "properties": moveProps}, 1, 15)
	nativeMoves["description"] = "App-native movements. For new official movements send the exact Chinese name without key or label. Existing native records keep their original key and label. For supersets preserve the native container identity, use moves[round][child].sets as one object, and omit outer sets. For edits preserve all unchanged fields and rules."
	upsert := schema(object{
		"name": name, "client_id": client, "template_id": id, "base_version": version,
		"movement": nativeMoves, "movements": simpleMoves,
		"rules": object{"type": "object", "additionalProperties": true, "description": "App rules keyed by the existing native movement key from xunji_get_templates, not the display name. For double progression use startReps, repsIncrement, targetReps, weightIncrement, resetReps. Leave unrelated rules and movement fields unchanged."},
		"color": object{"type": "string", "description": "Optional template color"},
	}, "name")
	upsert["description"] = "New simple: client_id and movements. New native: client_id and movement. Edit: template_id, base_version and movement. Exactly one movement representation."

	return schema(object{
		"upserts":       boundedArray(upsert, 0, 14),
		"deletes":       boundedArray(schema(object{"template_id": id, "base_version": version}, "template_id", "base_version"), 0, 14),
		"folder_update": schema(object{"name": folderName, "base_version": version}, "name", "base_version"),
	})
}
