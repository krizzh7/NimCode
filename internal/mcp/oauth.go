package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ResourceMetadata is protected-resource metadata (RFC 9728, subset).
type ResourceMetadata struct {
	Resource             string   `json:"resource"`
	AuthorizationServers []string `json:"authorization_servers"`
	ScopesSupported      []string `json:"scopes_supported,omitempty"`
}

// AuthServerMetadata is authorization-server metadata (RFC 8414, subset).
type AuthServerMetadata struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	ScopesSupported       []string `json:"scopes_supported,omitempty"`
}

func fetchJSON(ctx context.Context, client *http.Client, u string, v any) error {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
}

// DiscoverResource fetches protected-resource metadata for a resource URL.
func DiscoverResource(ctx context.Context, client *http.Client, resource string) (*ResourceMetadata, error) {
	u, err := url.Parse(resource)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid resource URL %q", resource)
	}
	base := u.Scheme + "://" + u.Host
	candidates := []string{base + "/.well-known/oauth-protected-resource", base + "/.well-known/oauth-protected-resource" + strings.TrimRight(u.Path, "/")}
	var last error
	for _, c := range candidates {
		var md ResourceMetadata
		if err := fetchJSON(ctx, client, c, &md); err == nil {
			return &md, nil
		} else {
			last = err
		}
	}
	return nil, last
}

// DiscoverAuthServer fetches authorization-server metadata for an issuer.
func DiscoverAuthServer(ctx context.Context, client *http.Client, issuer string) (*AuthServerMetadata, error) {
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("invalid issuer URL %q", issuer)
	}
	var md AuthServerMetadata
	endpoint := u.Scheme + "://" + u.Host + "/.well-known/oauth-authorization-server" + strings.TrimRight(u.Path, "/")
	if err := fetchJSON(ctx, client, endpoint, &md); err != nil {
		return nil, err
	}
	if md.AuthorizationEndpoint == "" || md.TokenEndpoint == "" {
		return nil, fmt.Errorf("authorization metadata is missing endpoints")
	}
	return &md, nil
}

// PKCE is a verifier and its S256 challenge (RFC 7636).
type PKCE struct{ Verifier, Challenge string }

// NewPKCE generates a random verifier and challenge.
func NewPKCE() (PKCE, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return PKCE{}, err
	}
	v := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(v))
	return PKCE{Verifier: v, Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}

// AuthorizationURL builds the browser/device authorization request.
func AuthorizationURL(meta *AuthServerMetadata, clientID, redirectURI, resource string, pkce PKCE, state string, scopes []string) (string, error) {
	if meta == nil || meta.AuthorizationEndpoint == "" {
		return "", fmt.Errorf("authorization endpoint is unknown")
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", pkce.Challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if resource != "" {
		q.Set("resource", resource)
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	return meta.AuthorizationEndpoint + "?" + q.Encode(), nil
}

// Token is an OAuth token response.
type Token struct {
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	TokenType     string    `json:"token_type,omitempty"`
	ExpiresIn     int       `json:"expires_in,omitempty"`
	Scope         string    `json:"scope,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	TokenEndpoint string    `json:"token_endpoint,omitempty"`
	ClientID      string    `json:"client_id,omitempty"`
}

// Expired reports whether the token is expired or about to expire.
func (t Token) Expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && now.Add(30*time.Second).After(t.ExpiresAt)
}

func tokenRequest(ctx context.Context, client *http.Client, endpoint string, form url.Values) (Token, error) {
	var tok Token
	if endpoint == "" {
		return tok, fmt.Errorf("token endpoint is unknown")
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tok, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return tok, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return tok, fmt.Errorf("token endpoint: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return tok, err
	}
	if tok.AccessToken == "" {
		return tok, fmt.Errorf("token endpoint returned no access token")
	}
	if tok.ExpiresIn > 0 {
		tok.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UTC()
	}
	return tok, nil
}

// RegisterClient performs OAuth dynamic client registration and returns the
// issued client id.
func RegisterClient(ctx context.Context, client *http.Client, meta *AuthServerMetadata, redirectURI string, scopes []string) (string, error) {
	if meta == nil || meta.RegistrationEndpoint == "" {
		return "", fmt.Errorf("authorization server does not support dynamic registration")
	}
	payload := map[string]any{
		"client_name":                "NimCode",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
	if len(scopes) > 0 {
		payload["scope"] = strings.Join(scopes, " ")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, meta.RegistrationEndpoint, strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("client registration: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", err
	}
	if out.ClientID == "" {
		return "", fmt.Errorf("registration response contained no client_id")
	}
	return out.ClientID, nil
}

// ExchangeCode trades an authorization code for tokens.
func ExchangeCode(ctx context.Context, client *http.Client, meta *AuthServerMetadata, clientID, redirectURI, code string, pkce PKCE, resource string) (Token, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", clientID)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", pkce.Verifier)
	if resource != "" {
		form.Set("resource", resource)
	}
	return tokenRequest(ctx, client, meta.TokenEndpoint, form)
}

// Refresh exchanges a refresh token for a new access token.
func Refresh(ctx context.Context, client *http.Client, meta *AuthServerMetadata, clientID, refreshToken, resource string) (Token, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", refreshToken)
	form.Set("client_id", clientID)
	if resource != "" {
		form.Set("resource", resource)
	}
	return tokenRequest(ctx, client, meta.TokenEndpoint, form)
}

// TokenStore persists tokens per server with 0600 permissions.
type TokenStore struct {
	path   string
	mu     sync.Mutex
	tokens map[string]Token
}

// OpenTokenStore loads or creates a token file.
func OpenTokenStore(path string) (*TokenStore, error) {
	s := &TokenStore{path: path, tokens: map[string]Token{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &s.tokens); err != nil {
		return nil, fmt.Errorf("token store %s: %w", path, err)
	}
	return s, nil
}

// Get returns a server's token.
func (s *TokenStore) Get(server string) (Token, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, ok := s.tokens[server]
	return tok, ok
}

// Put saves a server's token.
func (s *TokenStore) Put(server string, tok Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[server] = tok
	return s.saveLocked()
}

// Delete removes a server's token.
func (s *TokenStore) Delete(server string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tokens, server)
	return s.saveLocked()
}

func (s *TokenStore) saveLocked() error {
	data, err := json.MarshalIndent(s.tokens, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(s.path, data, 0o600)
}
