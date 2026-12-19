package xunji

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const catalogURL = "https://raw.githubusercontent.com/Foveluy/Xunji-movements/main/README.md"

var movementRow = regexp.MustCompile("(?m)^\\| *[0-9]+ *\\| *([^|]+?) *\\| *\\r?$")

// The search term stays local. This anonymous request carries no user data.
func (s *service) movements(ctx context.Context, _ string, p object) (any, error) {
	key := sha256.Sum256([]byte(catalogURL))
	s.mu.Lock()
	hit := s.cache[key]
	s.mu.Unlock()
	names, _ := hit.data.([]string)
	if !hit.until.After(s.now()) {
		req, _ := http.NewRequestWithContext(ctx, "GET", catalogURL, nil)
		res, err := s.client.Do(req)
		if err != nil {
			return nil, errors.New("movement catalog unavailable")
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if err != nil || res.StatusCode != 200 {
			return nil, errors.New("cannot read movement catalog")
		}
		names = nil
		for _, row := range movementRow.FindAllSubmatch(data, -1) {
			names = append(names, strings.TrimSpace(string(row[1])))
		}
		if len(names) == 0 {
			return nil, errors.New("unexpected catalog format")
		}
		s.mu.Lock()
		s.cache[key] = entry{names, s.now().Add(7 * 24 * time.Hour)}
		s.mu.Unlock()
	}
	matches := []string{}
	for _, name := range names {
		if strings.Contains(name, text(p["keyword"])) {
			matches = append(matches, name)
		}
	}
	limit := num(p["limit"])
	if limit < 1 || limit > 100 {
		limit = 30
	}
	start := min(max(num(p["offset"]), 0), len(matches))
	end := min(start+limit, len(matches))
	out := object{
		"names": matches[start:end], "total": len(matches), "offset": start,
		"source": "https://github.com/Foveluy/Xunji-movements",
	}
	if end < len(matches) {
		out["next_offset"] = end
	}
	return out, nil
}
