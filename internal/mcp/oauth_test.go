package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

func TestAuthorizeFlow(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("code") != "code-123" || r.PostForm.Get("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(Token{AccessToken: "flow-token", RefreshToken: "r"})
	}))
	defer tokenSrv.Close()
	meta := &AuthServerMetadata{AuthorizationEndpoint: "https://auth.example/authorize", TokenEndpoint: tokenSrv.URL}
	type result struct {
		tok Token
		err error
	}
	ch := make(chan result, 1)
	urlCh := make(chan string, 1)
	go func() {
		tok, err := Authorize(context.Background(), meta, AuthorizeOptions{
			ClientID: "client", HTTPClient: tokenSrv.Client(), Timeout: 5 * time.Second,
			OnURL: func(u string) { urlCh <- u },
		})
		ch <- result{tok, err}
	}()
	authURL := <-urlCh
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge") == "" || q.Get("redirect_uri") == "" || q.Get("state") == "" {
		t.Fatalf("authorization URL missing PKCE/redirect/state: %s", authURL)
	}
	resp, err := http.Get(q.Get("redirect_uri") + "?code=code-123&state=" + url.QueryEscape(q.Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	select {
	case res := <-ch:
		if res.err != nil || res.tok.AccessToken != "flow-token" {
			t.Fatalf("result: %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("flow did not finish")
	}
}

func TestAuthorizeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Authorize(ctx, &AuthServerMetadata{AuthorizationEndpoint: "https://a/x"}, AuthorizeOptions{ClientID: "c", OnURL: func(string) {}})
	if err != context.Canceled {
		t.Fatalf("err: %v", err)
	}
}

func TestRegisterClient(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"client_id": "reg-123"})
	}))
	defer srv.Close()
	id, err := RegisterClient(context.Background(), srv.Client(), &AuthServerMetadata{RegistrationEndpoint: srv.URL}, "http://127.0.0.1:9/cb", []string{"mcp:read"})
	if err != nil || id != "reg-123" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if got["client_name"] != "NimCode" {
		t.Fatalf("payload: %+v", got)
	}
	uris, _ := got["redirect_uris"].([]any)
	if len(uris) != 1 || uris[0] != "http://127.0.0.1:9/cb" {
		t.Fatalf("redirect uris: %+v", got["redirect_uris"])
	}
	if _, err := RegisterClient(context.Background(), nil, &AuthServerMetadata{}, "http://x", nil); err == nil {
		t.Fatal("missing registration endpoint accepted")
	}
}

type authResult struct {
	tok Token
	err error
}

// startAuthorize runs Authorize and returns the presented URL and its result.
func startAuthorize(t *testing.T, meta *AuthServerMetadata) (string, <-chan authResult) {
	t.Helper()
	ch := make(chan authResult, 1)
	urlCh := make(chan string, 1)
	go func() {
		tok, err := Authorize(context.Background(), meta, AuthorizeOptions{
			ClientID: "client", Timeout: 5 * time.Second,
			OnURL: func(u string) { urlCh <- u },
		})
		ch <- authResult{tok, err}
	}()
	select {
	case u := <-urlCh:
		return u, ch
	case <-time.After(5 * time.Second):
		t.Fatal("authorization URL was never presented")
		return "", nil
	}
}

func TestAuthorizeRejectsBadState(t *testing.T) {
	var exchanges atomic.Int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		json.NewEncoder(w).Encode(Token{AccessToken: "must-not-be-issued"})
	}))
	defer tokenSrv.Close()
	meta := &AuthServerMetadata{AuthorizationEndpoint: "https://auth.example/authorize", TokenEndpoint: tokenSrv.URL}
	authURL, ch := startAuthorize(t, meta)
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	redirect := u.Query().Get("redirect_uri")
	resp, err := http.Get(redirect + "?code=stolen&state=wrong")
	if err != nil {
		t.Fatalf("callback server returned no HTTP response: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "state") {
		t.Fatalf("unhelpful rejection body: %s", body)
	}
	res := <-ch
	if res.err == nil || !strings.Contains(res.err.Error(), "state") {
		t.Fatalf("err: %v", res.err)
	}
	if exchanges.Load() != 0 || res.tok.AccessToken != "" {
		t.Fatal("token exchange occurred for an invalid state")
	}
	// After the flow returns, the callback server must be shut down.
	if resp2, err := http.Get(redirect); err == nil {
		resp2.Body.Close()
		t.Fatal("callback server is still listening after shutdown")
	}
}

func TestAuthorizeCallbackErrors(t *testing.T) {
	cases := []struct {
		name  string
		query func(state string) string
		want  string
	}{
		{"missing state", func(string) string { return "code=x" }, "state"},
		{"missing code", func(st string) string { return "state=" + url.QueryEscape(st) }, "code"},
		{"provider error", func(st string) string {
			return "state=" + url.QueryEscape(st) + "&error=access_denied&error_description=user+denied"
		}, "access_denied"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var exchanges atomic.Int32
			tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				exchanges.Add(1)
				json.NewEncoder(w).Encode(Token{AccessToken: "must-not-be-issued"})
			}))
			defer tokenSrv.Close()
			meta := &AuthServerMetadata{AuthorizationEndpoint: "https://auth.example/authorize", TokenEndpoint: tokenSrv.URL}
			authURL, ch := startAuthorize(t, meta)
			u, _ := url.Parse(authURL)
			resp, err := http.Get(u.Query().Get("redirect_uri") + "?" + c.query(u.Query().Get("state")))
			if err != nil {
				t.Fatalf("no HTTP response: %v", err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status: %d", resp.StatusCode)
			}
			res := <-ch
			if res.err == nil || !strings.Contains(res.err.Error(), c.want) {
				t.Fatalf("err: %v", res.err)
			}
			if exchanges.Load() != 0 || res.tok.AccessToken != "" {
				t.Fatal("token was exchanged for an invalid callback")
			}
		})
	}
}
