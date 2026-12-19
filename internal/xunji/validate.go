package xunji

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

var errDate = errors.New("invalid or out-of-range date")
var namePattern = regexp.MustCompile("^[a-zA-Z0-9一-鿿 ]+$")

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
		id, client := text(item["template_id"]), text(item["client_id"])
		if id != "" {
			if client != "" || versions[id] == nil || num(versions[id]) != num(item["base_version"]) {
				return errors.New("template version conflict, sync again")
			}
		} else {
			if i < len(del) || client == "" || item["base_version"] != nil {
				return errors.New("new templates require a stable client_id")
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
			continue
		}
		moves, simple := item["movement"], item["movements"]
		if !validName(item["name"]) || (moves == nil) == (simple == nil) || client == "" && simple != nil {
			return errors.New("check name and provide one movement representation, native for edits")
		}
		if simple != nil {
			moves = simple
		}
		if err := checkMoves(moves, false); err != nil {
			return err
		}
	}
	if count > 14 {
		return errors.New("Agent folder cannot exceed 14 templates")
	}
	return nil
}
