package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPKCEKnownVector(t *testing.T) {
	// RFC 7636 Appendix B.
	v := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	got := PKCE{Verifier: v}
	// Recompute the challenge the same way NewPKCE does.
	if c := challengeOf(v); c != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge: %s", c)
	}
	if got.Verifier != v {
		t.Fatal("verifier changed")
	}
	p, err := NewPKCE()
	if err != nil || p.Verifier == "" || p.Challenge == "" || p.Verifier == p.Challenge {
		t.Fatalf("pkce: %+v %v", p, err)
	}
}

func challengeOf(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func TestDiscovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			json.NewEncoder(w).Encode(ResourceMetadata{Resource: "http://res", AuthorizationServers: []string{"http://issuer"}})
		case "/.well-known/oauth-authorization-server":
			json.NewEncoder(w).Encode(AuthServerMetadata{Issuer: "http://issuer", AuthorizationEndpoint: "http://issuer/auth", TokenEndpoint: "http://issuer/token"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	rm, err := DiscoverResource(context.Background(), srv.Client(), srv.URL+"/mcp")
	if err != nil || len(rm.AuthorizationServers) != 1 {
		t.Fatalf("resource: %+v %v", rm, err)
	}
	am, err := DiscoverAuthServer(context.Background(), srv.Client(), srv.URL)
	if err != nil || am.TokenEndpoint == "" {
		t.Fatalf("auth server: %+v %v", am, err)
	}
}

func TestAuthorizationURL(t *testing.T) {
	meta := &AuthServerMetadata{AuthorizationEndpoint: "https://auth.example/authorize"}
	pkce := PKCE{Verifier: "v", Challenge: "challenge"}
	u, err := AuthorizationURL(meta, "client-1", "http://127.0.0.1:9999/callback", "https://mcp.example", pkce, "state-1", []string{"mcp:read"})
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(u)
	q := parsed.Query()
	for k, want := range map[string]string{"response_type": "code", "client_id": "client-1", "code_challenge": "challenge", "code_challenge_method": "S256", "state": "state-1", "resource": "https://mcp.example", "scope": "mcp:read"} {
		if q.Get(k) != want {
			t.Fatalf("%s: %q", k, q.Get(k))
		}
	}
	if _, err := AuthorizationURL(nil, "c", "r", "", pkce, "", nil); err == nil {
		t.Fatal("nil metadata accepted")
	}
}

func TestExchangeAndRefresh(t *testing.T) {
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form = r.PostForm
		if r.PostForm.Get("grant_type") == "refresh_token" {
			json.NewEncoder(w).Encode(Token{AccessToken: "new", ExpiresIn: 3600})
			return
		}
		json.NewEncoder(w).Encode(Token{AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 3600})
	}))
	defer srv.Close()
	meta := &AuthServerMetadata{TokenEndpoint: srv.URL}
	pkce := PKCE{Verifier: "verifier-1"}
	tok, err := ExchangeCode(context.Background(), srv.Client(), meta, "client", "http://cb", "code-1", pkce, "resource-1")
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "access" || tok.RefreshToken != "refresh" || tok.ExpiresAt.IsZero() {
		t.Fatalf("token: %+v", tok)
	}
	if form.Get("code_verifier") != "verifier-1" || form.Get("code") != "code-1" || form.Get("resource") != "resource-1" {
		t.Fatalf("form: %v", form)
	}
	if tok.Expired(tok.ExpiresAt.Add(-time.Hour)) {
		t.Fatal("fresh token reported expired")
	}
	if !tok.Expired(tok.ExpiresAt.Add(time.Minute)) {
		t.Fatal("expired token not detected")
	}
	refreshed, err := Refresh(context.Background(), srv.Client(), meta, "client", "refresh", "resource-1")
	if err != nil || refreshed.AccessToken != "new" {
		t.Fatalf("refresh: %+v %v", refreshed, err)
	}
}

func TestTokenStore(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tokens.json")
	s, err := OpenTokenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("server-a"); ok {
		t.Fatal("empty store returned a token")
	}
	if err := s.Put("server-a", Token{AccessToken: "a", RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions: %v %v", info.Mode(), err)
	}
	s2, err := OpenTokenStore(p)
	if err != nil {
		t.Fatal(err)
	}
	tok, ok := s2.Get("server-a")
	if !ok || tok.AccessToken != "a" || tok.RefreshToken != "r" {
		t.Fatalf("roundtrip: %+v", tok)
	}
	if err := s2.Delete("server-a"); err != nil {
		t.Fatal(err)
	}
	s3, _ := OpenTokenStore(p)
	if _, ok := s3.Get("server-a"); ok {
		t.Fatal("delete did not persist")
	}
}
