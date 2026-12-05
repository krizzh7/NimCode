package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"3.1.0", "3.0.0", 1},
		{"3.1.0", "3.1.0", 0},
		{"3.0.9", "3.1.0", -1},
		{"3.2.0-dev", "3.1.0", 1},
		{"3.1.0", "3.1.0-dev", 1},
		{"v3.1.0", "3.1.0", 0},
		{"2.9.9", "10.0.0", -1},
	}
	for _, c := range cases {
		if got := Compare(c.a, c.b); got != c.want {
			t.Fatalf("Compare(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func releaseServer(t *testing.T, status int, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
}

func TestCheckNewer(t *testing.T) {
	srv := releaseServer(t, 200, `{"tag_name":"v9.9.9","html_url":"https://example.com/rel","published_at":"2026-01-02T03:04:05Z"}`)
	defer srv.Close()
	info, err := Check(context.Background(), srv.Client(), srv.URL, "3.2.0-dev")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Newer || info.Latest != "9.9.9" || info.URL != "https://example.com/rel" {
		t.Fatalf("info: %+v", info)
	}
}

func TestCheckOlderOrSame(t *testing.T) {
	srv := releaseServer(t, 200, `{"tag_name":"v3.1.0","html_url":"https://example.com"}`)
	defer srv.Close()
	info, err := Check(context.Background(), srv.Client(), srv.URL, "3.2.0-dev")
	if err != nil || info.Newer {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestCheckNoRelease(t *testing.T) {
	srv := releaseServer(t, 404, `{"message":"Not Found"}`)
	defer srv.Close()
	info, err := Check(context.Background(), srv.Client(), srv.URL, "3.2.0-dev")
	if err != nil {
		t.Fatalf("404 must not be an error: %v", err)
	}
	if info.Newer || info.Latest != "" {
		t.Fatalf("info: %+v", info)
	}
}

func TestCheckPrereleaseIgnored(t *testing.T) {
	srv := releaseServer(t, 200, `{"tag_name":"v9.9.9","prerelease":true}`)
	defer srv.Close()
	info, _ := Check(context.Background(), srv.Client(), srv.URL, "3.2.0-dev")
	if info.Newer {
		t.Fatal("prerelease offered as an update")
	}
}

func TestCheckErrors(t *testing.T) {
	srv := releaseServer(t, 500, `oops`)
	defer srv.Close()
	if _, err := Check(context.Background(), srv.Client(), srv.URL, "1.0.0"); err == nil {
		t.Fatal("500 should be an error")
	}
	bad := releaseServer(t, 200, `{not json`)
	defer bad.Close()
	if _, err := Check(context.Background(), bad.Client(), bad.URL, "1.0.0"); err == nil {
		t.Fatal("malformed body should be an error")
	}
}

func TestDisabledByEnv(t *testing.T) {
	t.Setenv("NIMCODE_NO_UPDATE_CHECK", "1")
	info, err := Check(context.Background(), nil, "http://127.0.0.1:1", "1.0.0")
	if err != nil || info.Newer {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

func TestCheckCached(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"tag_name":"v2.0.0","html_url":"https://example.com"}`))
	}))
	defer srv.Close()
	cachePath := filepath.Join(t.TempDir(), "update.json")
	ctx := context.Background()

	info, err := CheckCached(ctx, srv.Client(), srv.URL, "1.0.0", cachePath, time.Hour)
	if err != nil || !info.Newer || hits.Load() != 1 {
		t.Fatalf("first: %+v hits=%d err=%v", info, hits.Load(), err)
	}
	info, err = CheckCached(ctx, srv.Client(), srv.URL, "1.5.0", cachePath, time.Hour)
	if err != nil || !info.Newer || hits.Load() != 1 {
		t.Fatalf("cached: %+v hits=%d err=%v", info, hits.Load(), err)
	}
	// Expire the cache entry.
	if err := saveCache(cachePath, cache{CheckedAt: time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339), Latest: "2.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckCached(ctx, srv.Client(), srv.URL, "1.0.0", cachePath, time.Hour); err != nil || hits.Load() != 2 {
		t.Fatalf("expired cache did not refresh: hits=%d err=%v", hits.Load(), err)
	}
	if _, err := os.Stat(cachePath); err != nil {
		t.Fatal("cache not persisted")
	}
}
