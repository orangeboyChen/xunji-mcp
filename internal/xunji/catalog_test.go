package xunji

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const movementTableHeader = "## 动作中文名（2 个）\n\n| 序号 | 动作中文名 |\n| ---: | --- |\n"
const movementTableFixture = "| 1 | 杠铃卧推 |\n| 2 | 箭步跳-Tabata |\n"

func TestOfficialMovementCatalogLoadsOnceAndListsLocally(t *testing.T) {
	dir := t.TempDir()
	s := newService(Keys{Template: "synthetic-key"})
	fetches := 0
	s.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != movementCatalogURL || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
			return nil, fmt.Errorf("unexpected catalog request")
		}
		fetches++
		return response("| 1 | 无关表格 |\n\n" + movementTableHeader + movementTableFixture), nil
	})
	names, err := refreshMovementCatalog(t.Context(), dir, s.client)
	if err != nil {
		t.Fatal(err)
	}
	s.movementNames = names
	file, err := os.ReadFile(filepath.Join(dir, movementCatalogFile))
	if err != nil || string(file) != "杠铃卧推\n箭步跳-Tabata\n" {
		t.Fatalf("incorrect data on disk: %q, %v", file, err)
	}
	c := client(t, s)
	for i := 0; i < 2; i++ {
		got := call(t, c, "list_movements", object{}, false)
		list := arr(got["names"])
		if got["source"] != movementCatalogSource || num(got["total"]) != 2 || len(list) != 2 ||
			list[0] != "杠铃卧推" || list[1] != "箭步跳-Tabata" {
			t.Fatalf("wrong movement list: %v", got)
		}
	}
	if fetches != 1 {
		t.Fatalf("made %d catalog requests, want one", fetches)
	}
}

func TestMovementTableLocatedByColumnNames(t *testing.T) {
	readme := "| 序号 | 说明 |\n| --- | --- |\n| 1 | 不该解析 |\n\n" +
		"## Changed heading\n\n| 序号 | 动作中文名 |\n| ---: | --- |\n" + movementTableFixture
	names, err := parseMovementCatalog(strings.ReplaceAll(readme, "\n", "\r\n"))
	if err != nil || len(names) != 2 || names[1] != "箭步跳-Tabata" {
		t.Fatalf("failed to read table by exact column names: %v %v", names, err)
	}
}

func TestRejectBrokenMovementCatalog(t *testing.T) {
	for _, bad := range []string{
		"no official section\n" + movementTableFixture,
		movementTableHeader + "| 1 | 杠铃卧推 |\n",
		movementTableHeader + movementTableFixture + "| 3 | 额外动作 |\n",
		movementTableHeader + "| 1 | 杠铃卧推 |\n| 3 | 自重深蹲 |\n",
		movementTableHeader + "| 1 | 杠铃卧推 |\n| 2 | 杠铃卧推 |\n",
		strings.Replace(movementTableHeader, "动作中文名 |", "动作名 |", 1) + movementTableFixture,
		strings.Replace(movementTableHeader, "2 个", "30000 个", 1),
		"## 动作中文名（2 个）\n",
		"| 序号 | 动作中文名 |",
		"| 序号 | 动作中文名 |\n| --- | --- |\n",
		movementTableHeader + "| 1 | 杠铃卧推\n",
	} {
		if names, err := parseMovementCatalog(bad); err == nil || names != nil {
			t.Fatalf("accepted broken fixture: %v", names)
		}
	}
}

func TestCatalogRefreshDoesNotUseOldFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, movementCatalogFile)
	if err := os.WriteFile(path, []byte("旧动作\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []transport{
		func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") },
		func(*http.Request) (*http.Response, error) {
			r := response("unavailable")
			r.StatusCode = http.StatusServiceUnavailable
			return r, nil
		},
		func(*http.Request) (*http.Response, error) { return response("bad markdown"), nil },
		func(*http.Request) (*http.Response, error) { return response(strings.Repeat(" ", (1<<20)+1)), nil },
	} {
		names, err := refreshMovementCatalog(t.Context(), dir, &http.Client{Transport: tr})
		if err == nil || names != nil {
			t.Fatalf("used stale file after refresh failed: %v", names)
		}
	}
	old, err := os.ReadFile(path)
	if err != nil || string(old) != "旧动作\n" {
		t.Fatalf("failed refresh overwrote old file: %q %v", old, err)
	}
	tr := transport(func(*http.Request) (*http.Response, error) {
		return response(movementTableHeader + movementTableFixture), nil
	})
	if names, err := refreshMovementCatalog(t.Context(), path, &http.Client{Transport: tr}); err == nil || names != nil {
		t.Fatalf("reported success without persistence: %v %v", names, err)
	}
}
