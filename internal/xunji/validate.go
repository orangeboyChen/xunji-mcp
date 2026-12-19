package xunji

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var errDate = errors.New("invalid or out-of-range date")
var namePattern = regexp.MustCompile(templateNamePattern)

func validDate(v any) bool { _, err := time.Parse(time.DateOnly, text(v)); return err == nil }
func (s *service) within(v any, monthsBefore, monthsAfter int) bool {
	today := s.now().In(time.FixedZone("CST", 8*3600))
	return validDate(v) && text(v) >= today.AddDate(0, -monthsBefore, 0).Format(time.DateOnly) && text(v) <= today.AddDate(0, monthsAfter, 0).Format(time.DateOnly)
}
func (s *service) mealDate(v any) bool { return s.within(v, 12, 3) }

func (s *service) prepareRead(endpoint string, p object) error {
	switch endpoint {
	case getTrain:
		if !validDate(p["datestr"]) {
			return errDate
		}
		p["schema_version"] = "train_open_api_v2"
		p["include_full_data"] = p["include_full_data"] == true
	case plans:
		p["schema_version"] = "plan_open_api_v1"
		p["action"] = "list"
		if p["plan_ref"] != nil {
			p["action"] = "get"
		}
	case getFood:
		if !s.mealDate(p["start_date"]) || !s.mealDate(p["end_date"]) {
			return errDate
		}
	}
	if p["start_date"] != nil || p["end_date"] != nil {
		start, e1 := time.Parse(time.DateOnly, text(p["start_date"]))
		end, e2 := time.Parse(time.DateOnly, text(p["end_date"]))
		if e1 != nil || e2 != nil || end.Before(start) || endpoint == plans && end.Sub(start) >= 92*24*time.Hour {
			return errDate
		}
	}
	return nil
}

func (s *service) checkTraining(v any) error {
	day := first(v)["datestr"]
	if !s.within(day, 6, 6) || len(arr(v)) > 4 {
		return errors.New("send 1-4 workouts on one day within six months")
	}
	for _, record := range arr(v) {
		t := obj(record)
		if t["datestr"] != day {
			return errDate
		}
		if t["localid"] != nil && (t["start"] == nil || t["end"] == nil) {
			return errors.New("preserve start and end for training edits")
		}
		if err := checkMoves(t["movements"], true); err != nil {
			return err
		}
	}
	return nil
}

func checkMoves(v any, training bool) error {
	count := 0
	for _, item := range arr(v) {
		m := obj(item)
		width := 1
		sets := arr(m["sets"])
		rounds := arr(m["moves"])
		if training && (m["key"] != nil || m["moves"] != nil) {
			return errors.New("use Chinese names and sets[].items for training")
		}
		if training && m["cardio"] == true {
			if len(arr(v)) != 1 || m["sets"] != nil {
				return errors.New("native cardio requires one movement without sets")
			}
		} else if (len(sets) == 0) == (len(rounds) == 0) || len(sets) > 20 || len(rounds) > 20 {
			return errors.New("provide 1-20 sets or rounds")
		}
		for _, round := range rounds {
			width = max(width, len(arr(round)))
			for _, child := range arr(round) {
				if obj(child)["moves"] != nil || obj(obj(child)["sets"]) == nil {
					return errors.New("each superset child needs one set object")
				}
			}
		}
		for _, set := range sets {
			children := arr(obj(set)["items"])
			width = max(width, len(children))
			for _, child := range children {
				if obj(obj(child)["set"]) == nil || obj(obj(child)["set"])["items"] != nil {
					return errors.New("invalid nested superset")
				}
			}
		}
		count += width
	}
	if count < 1 || count > 15 {
		return errors.New("expected 1-15 movements including superset children")
	}
	return nil
}

func validName(v any) bool {
	return strings.TrimSpace(text(v)) != "" && namePattern.MatchString(text(v))
}

func validateTemplateInputs(p object) error {
	for i, raw := range arr(p["upserts"]) {
		item := obj(raw)
		field := fmt.Sprintf("upserts[%d]", i)
		create := text(item["template_id"]) == ""
		if create && (text(item["client_id"]) == "" || item["base_version"] != nil) {
			return fmt.Errorf("%s: new templates require a stable client_id and no base_version", field)
		}
		if !create && (text(item["client_id"]) != "" || item["base_version"] == nil) {
			return fmt.Errorf("%s: edits require template_id and base_version, without client_id", field)
		}
		moves, simple := item["movement"], item["movements"]
		switch {
		case !validName(item["name"]):
			return fmt.Errorf("%s.name: use a nonblank name with Chinese characters, English letters, digits or ordinary spaces only", field)
		case moves == nil && simple == nil:
			return fmt.Errorf("%s: provide movement for native data or movements for simple new weighted sets", field)
		case moves != nil && simple != nil:
			return fmt.Errorf("%s: provide exactly one of movement or movements", field)
		case !create && simple != nil:
			return fmt.Errorf("%s.movements: edits require native movement from xunji_get_templates", field)
		}
		field += ".movement"
		if simple != nil {
			moves = simple
			field += "s"
		}
		if simple == nil {
			if err := checkNativeIdentities(moves, field); err != nil {
				return err
			}
		}
		if err := checkMoves(moves, false); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	return nil
}

func checkNativeIdentities(moves any, field string) error {
	check := func(m object, path string, allowName, allowCustom bool) error {
		if m["custom"] != nil && (!allowCustom || m["custom"] != true || m["key"] != nil ||
			m["label"] != nil || !validCatalogField(strings.TrimSpace(text(m["name"])))) {
			return fmt.Errorf("%s: custom requires a named individual action without key or label", path)
		}
		key, label := text(m["key"]), text(m["label"])
		if key != "" && label != "" {
			return nil
		}
		if allowName && m["key"] == nil && m["label"] == nil && strings.TrimSpace(text(m["name"])) != "" {
			return nil
		}
		return fmt.Errorf("%s: provide both key and label, or an exact name for a new individual action", path)
	}
	for i, item := range arr(moves) {
		m := obj(item)
		path := fmt.Sprintf("%s[%d]", field, i)
		if err := check(m, path, m["moves"] == nil, m["moves"] == nil); err != nil {
			return err
		}
		for j, round := range arr(m["moves"]) {
			for k, child := range arr(round) {
				if err := check(obj(child), fmt.Sprintf("%s.moves[%d][%d]", path, j, k), true, false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func walkNativeActions(moves any, visit func(object)) {
	for _, item := range arr(moves) {
		m := obj(item)
		visit(m)
		for _, round := range arr(m["moves"]) {
			for _, child := range arr(round) {
				visit(obj(child))
			}
		}
	}
}

// Name-only input can add actions, not erase the identity of an existing one.
func checkNamedAdditions(item, current object, field string) error {
	namelessKey := map[string]bool{}
	walkNativeActions(item["movement"], func(m object) {
		if m["key"] == nil && m["label"] == nil {
			namelessKey[normalizedMovementName(text(m["name"]))] = true
		}
	})
	if len(namelessKey) == 0 {
		return nil
	}
	for _, raw := range arr(current["templates"]) {
		template := obj(raw)
		if text(template["template_id"]) != text(item["template_id"]) {
			continue
		}
		conflict := false
		walkNativeActions(template["movement"], func(m object) {
			conflict = conflict || namelessKey[normalizedMovementName(text(m["label"]))] || namelessKey[normalizedMovementName(text(m["name"]))]
		})
		if conflict {
			return fmt.Errorf("%s.movement: retain key and label for existing actions; name-only input is for additions", field)
		}
		return nil
	}
	return fmt.Errorf("%s.movement: the synced template is missing; cannot distinguish new actions", field)
}

func validateTemplates(p, current object) error {
	versions := obj(current["template_versions"])
	up, del := arr(p["upserts"]), arr(p["deletes"])
	folder := obj(p["folder_update"])
	if versions == nil || len(up) > 14 || len(del) > 14 || len(up)+len(del) == 0 && folder == nil {
		return errors.New("missing sync or invalid mutation size")
	}
	if folder != nil {
		f := obj(current["folder"])
		if f == nil || num(folder["base_version"]) != num(f["version"]) || !validName(folder["name"]) || utf8.RuneCountInString(text(folder["name"])) > 32 {
			return errors.New("invalid folder name or stale folder version")
		}
	}
	count := len(versions)
	seen := map[string]bool{}
	for i, raw := range append(append([]any{}, del...), up...) {
		item := obj(raw)
		field := fmt.Sprintf("upserts[%d]", i-len(del))
		if i < len(del) {
			field = fmt.Sprintf("deletes[%d]", i)
		}
		id, client := text(item["template_id"]), text(item["client_id"])
		if id != "" {
			if client != "" {
				return fmt.Errorf("%s.client_id: omit for edits or deletes", field)
			}
			if item["base_version"] == nil || versions[id] == nil || num(versions[id]) != num(item["base_version"]) {
				return fmt.Errorf("%s.base_version: template version conflict; sync again", field)
			}
			if i >= len(del) {
				if err := checkNamedAdditions(item, current, field); err != nil {
					return err
				}
			}
		} else {
			if i < len(del) {
				return fmt.Errorf("%s.template_id: required for deletes", field)
			}
			if client == "" || item["base_version"] != nil {
				return fmt.Errorf("%s: new templates require a stable client_id and no base_version", field)
			}
			id = "create:" + client
			count++
		}
		if seen[id] {
			return errors.New("duplicate template")
		}
		seen[id] = true
		if i < len(del) {
			count--
		}
	}
	if count > 14 {
		return errors.New("Agent folder cannot exceed 14 templates")
	}
	return nil
}
