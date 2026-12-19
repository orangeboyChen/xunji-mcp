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

// The anonymous catalog request carries no user data.
func (s *service) movements(ctx context.Context, _ string, _ object) (any, error) {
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
		const maxCatalogBytes = 1 << 20
		data, err := io.ReadAll(io.LimitReader(res.Body, maxCatalogBytes+1))
		if err != nil || len(data) > maxCatalogBytes || res.StatusCode != 200 {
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
	return object{"names": names, "total": len(names), "source": "https://github.com/Foveluy/Xunji-movements"}, nil
}
