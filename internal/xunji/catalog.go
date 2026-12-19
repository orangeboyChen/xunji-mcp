package xunji

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const movementCatalogSource = "https://github.com/Foveluy/Xunji-movements"
const movementCatalogURL = "https://raw.githubusercontent.com/Foveluy/Xunji-movements/main/README.md"
const movementCatalogFile = "official-movement-names.txt"

var movementHeading = regexp.MustCompile("^[#]{2}[ \t]+动作中文名[（(][ \t]*([1-9][0-9]*)[ \t]*个[ \t]*[）)][ \t]*$")
var movementSeparator = regexp.MustCompile("^:?-{3,}:?$")

// RefreshMovementCatalog fetches once at startup and returns only the newly
// validated and persisted names. An old file never suppresses an error.
func RefreshMovementCatalog(ctx context.Context, dir string) ([]string, error) {
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return refreshMovementCatalog(ctx, dir, client)
}

func refreshMovementCatalog(ctx context.Context, dir string, client *http.Client) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, movementCatalogURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch official movement README: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch official movement README: HTTP %d", resp.StatusCode)
	}
	const maxReadmeBytes = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReadmeBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read official movement README: %w", err)
	}
	if len(raw) > maxReadmeBytes || !utf8.Valid(raw) {
		return nil, errors.New("official movement README is too large or is not UTF-8")
	}
	names, err := parseMovementCatalog(string(raw))
	if err != nil {
		return nil, err
	}
	if err := writeMovementCatalog(dir, names); err != nil {
		return nil, fmt.Errorf("save official movement list: %w", err)
	}
	return names, nil
}

func parseMovementCatalog(readme string) ([]string, error) {
	const maxNames = 10000
	lines := strings.Split(readme, "\n")
	for i, line := range lines {
		cols := twoMovementColumns(line)
		if len(cols) != 2 || cols[0] != "序号" || cols[1] != "动作中文名" {
			continue
		}
		if i+1 >= len(lines) {
			return nil, errors.New("missing official movement table separator")
		}
		separator := twoMovementColumns(lines[i+1])
		if len(separator) != 2 || !movementSeparator.MatchString(separator[0]) || !movementSeparator.MatchString(separator[1]) {
			return nil, errors.New("invalid official movement table separator")
		}
		// The column labels locate the table. If the preceding heading
		// advertises a total, also use it to catch a truncated table.
		declared := 0
		for j := i - 1; j >= 0; j-- {
			line := strings.TrimSpace(lines[j])
			if line == "" {
				continue
			}
			if heading := movementHeading.FindStringSubmatch(line); heading != nil {
				count, err := strconv.Atoi(heading[1])
				if err != nil || count > maxNames {
					return nil, errors.New("invalid declared movement count")
				}
				declared = count
			}
			break
		}
		seen := make(map[string]bool, declared)
		names := make([]string, 0, declared)
		for _, row := range lines[i+2:] {
			if !strings.HasPrefix(strings.TrimSpace(row), "|") {
				break
			}
			cols := twoMovementColumns(row)
			if len(cols) != 2 || cols[0] != strconv.Itoa(len(names)+1) ||
				!validCatalogField(cols[1]) || seen[cols[1]] {
				return nil, fmt.Errorf("invalid official movement table row %d", len(names)+1)
			}
			names = append(names, cols[1])
			seen[cols[1]] = true
			if len(names) > maxNames || declared > 0 && len(names) > declared {
				return nil, errors.New("official movement table exceeds the allowed or declared row count")
			}
		}
		if len(names) == 0 || declared > 0 && len(names) != declared {
			return nil, fmt.Errorf("incomplete official movement table: found %d rows, declared %d", len(names), declared)
		}
		return names, nil
	}
	return nil, errors.New("official movement table header not found")
}

func validCatalogField(s string) bool {
	return s != "" && s == strings.TrimSpace(s) && utf8.RuneCountInString(s) <= 256 &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) })
}

func twoMovementColumns(line string) []string {
	line = strings.TrimSpace(line)
	if len(line) < 2 || line[0] != '|' || line[len(line)-1] != '|' {
		return nil
	}
	cols := strings.Split(line[1:len(line)-1], "|")
	if len(cols) != 2 {
		return nil
	}
	return []string{strings.TrimSpace(cols[0]), strings.TrimSpace(cols[1])}
}

func writeMovementCatalog(dir string, names []string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".official-movements-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := io.WriteString(f, strings.Join(names, "\n")+"\n")
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, movementCatalogFile))
}

func (s *service) movements(_ context.Context, _ string, _ object) (any, error) {
	if len(s.movementNames) == 0 {
		return nil, errors.New("official movement list was not initialized")
	}
	return object{
		"names": s.movementNames, "total": len(s.movementNames), "source": movementCatalogSource,
	}, nil
}
