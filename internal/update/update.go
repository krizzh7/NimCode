// Package update checks GitHub releases for a newer NimCode version.
//
// Checks are cached (24h by default), never block startup, and fail silently.
// NIMCODE_NO_UPDATE_CHECK disables them.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultAPI is the latest-release endpoint for the NimCode repository.
const DefaultAPI = "https://api.github.com/repos/krizzh7/NimCode/releases/latest"

// Info describes the result of a check.
type Info struct {
	Current     string
	Latest      string
	URL         string
	Newer       bool
	PublishedAt time.Time
}

type release struct {
	TagName     string    `json:"tag_name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
}

type cache struct {
	CheckedAt string `json:"checked_at"`
	Latest    string `json:"latest"`
	URL       string `json:"url"`
}

// DefaultCachePath is the per-user cache file.
func DefaultCachePath(dataDir string) string {
	return filepath.Join(dataDir, "update-check.json")
}

// Check queries the release API. A 404 (no releases yet) is not an error.
func Check(ctx context.Context, client *http.Client, apiURL, current string) (Info, error) {
	info := Info{Current: current}
	if os.Getenv("NIMCODE_NO_UPDATE_CHECK") != "" {
		return info, nil
	}
	if apiURL == "" {
		apiURL = DefaultAPI
	}
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "NimCode")
	resp, err := client.Do(req)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return info, nil
	}
	if resp.StatusCode != http.StatusOK {
		return info, fmt.Errorf("update check: HTTP %d", resp.StatusCode)
	}
	var rel release
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return info, err
	}
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	if latest == "" || rel.Draft || rel.Prerelease {
		return info, nil
	}
	info.Latest = latest
	info.URL = rel.HTMLURL
	info.PublishedAt = rel.PublishedAt
	info.Newer = Compare(latest, current) > 0
	return info, nil
}

// CheckCached reuses a result younger than maxAge (default 24h) and persists
// new results. Errors are returned so callers can ignore them.
func CheckCached(ctx context.Context, client *http.Client, apiURL, current, cachePath string, maxAge time.Duration) (Info, error) {
	if os.Getenv("NIMCODE_NO_UPDATE_CHECK") != "" {
		return Info{Current: current}, nil
	}
	if maxAge <= 0 {
		maxAge = 24 * time.Hour
	}
	if c, err := loadCache(cachePath); err == nil {
		if at, err := time.Parse(time.RFC3339, c.CheckedAt); err == nil && time.Since(at) < maxAge {
			return Info{Current: current, Latest: c.Latest, URL: c.URL, Newer: Compare(c.Latest, current) > 0}, nil
		}
	}
	info, err := Check(ctx, client, apiURL, current)
	if err != nil {
		return info, err
	}
	if info.Latest != "" {
		_ = saveCache(cachePath, cache{CheckedAt: time.Now().UTC().Format(time.RFC3339), Latest: info.Latest, URL: info.URL})
	}
	return info, nil
}

func loadCache(path string) (cache, error) {
	var c cache
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(data, &c)
	return c, err
}

func saveCache(path string, c cache) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// Compare orders semantic versions: -1 if a<b, 0 if equal, 1 if a>b.
// A release ranks above a prerelease of the same base version.
func Compare(a, b string) int {
	pa, prea := parse(a)
	pb, preb := parse(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case prea == "" && preb != "":
		return 1
	case prea != "" && preb == "":
		return -1
	case prea == preb:
		return 0
	case prea < preb:
		return -1
	default:
		return 1
	}
}

func parse(v string) ([3]int, string) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	var pre string
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		pre = v[i+1:]
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	var out [3]int
	for i := 0; i < 3 && i < len(parts); i++ {
		n, _ := strconv.Atoi(strings.TrimSpace(parts[i]))
		out[i] = n
	}
	return out, pre
}
