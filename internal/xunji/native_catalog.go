package xunji

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// NativeMovement is an explicit App key/label pair. It is never derived from a
// name, a search ranking or the row number of the public Chinese name catalog.
type NativeMovement struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// LoadNativeCatalog reads an optional, administrator-provided local JSON array.
// No arbitrary URL, account credential, notes or template metadata is accepted.
func LoadNativeCatalog(path string) ([]NativeMovement, error) {
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open XUNJI_NATIVE_MOVEMENT_CATALOG_FILE")
	}
	defer f.Close()
	return readNativeCatalog(f)
}

func readNativeCatalog(r io.Reader) ([]NativeMovement, error) {
	const maxBytes = 2 << 20
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil || len(data) > maxBytes || !utf8.Valid(data) {
		return nil, errors.New("native movement catalog is unreadable, too large or not UTF-8")
	}
	var records []NativeMovement
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if err := d.Decode(&records); err != nil || records == nil || d.Decode(new(any)) != io.EOF || len(records) > 10000 {
		return nil, errors.New("native movement catalog must be one JSON array of up to 10000 key/label pairs")
	}
	for i, m := range records {
		if !validCatalogField(m.Key) || !validCatalogField(m.Label) {
			return nil, fmt.Errorf("native movement catalog row %d: expected nonblank key and label without control characters", i+1)
		}
	}
	return records, nil
}

func validCatalogField(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && utf8.RuneCountInString(s) <= 256 &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

type nativeIndex map[string]map[string][]string

func (idx nativeIndex) add(m NativeMovement, source string) {
	if !validCatalogField(m.Key) || !validCatalogField(m.Label) {
		return
	}
	if idx[m.Label] == nil {
		idx[m.Label] = map[string][]string{}
	}
	sources := idx[m.Label][m.Key]
	if !slices.Contains(sources, source) {
		idx[m.Label][m.Key] = append(sources, source)
	}
}

func nativeMovements(local []NativeMovement, current object) nativeIndex {
	idx := nativeIndex{}
	// Only the concrete key/label pairs in the Xunji Agent Template Skill.
	// The superset example's outer key is a placeholder; do not import it.
	for _, m := range []NativeMovement{
		{Key: "02761201-Dead-Bug_Waist", Label: "死虫"},
		{Key: "plan-king", Label: "平板支撑"},
		{Key: "f_s_f172", Label: "自重后弓步"},
		{Key: "benchpress", Label: "杠铃卧推"},
		{Key: "weight_pullup", Label: "引体向上"},
	} {
		idx.add(m, "xunji_skill_example")
	}
	for _, m := range local {
		idx.add(m, "local_catalog")
	}
	if current["folder_deleted"] == true {
		return idx
	}
	add := func(m object) {
		idx.add(NativeMovement{Key: text(m["key"]), Label: text(m["label"])}, "agent_template")
	}
	for _, t := range arr(current["templates"]) {
		for _, item := range arr(obj(t)["movement"]) {
			m := obj(item)
			if m["moves"] == nil {
				add(m)
			}
			for _, round := range arr(m["moves"]) {
				for _, child := range arr(round) {
					add(obj(child))
				}
			}
		}
	}
	return idx
}
