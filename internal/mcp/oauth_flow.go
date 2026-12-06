package mcp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"time"
)

// AuthorizeOptions configures the loopback authorization-code flow.
type AuthorizeOptions struct {
	ClientID   string
	Scopes     []string
	Resource   string
	HTTPClient *http.Client
	// OnURL receives the authorization URL to open. Required.
	OnURL func(string)
	// Timeout bounds the wait for the callback (default 5 minutes).
	Timeout time.Duration
}

type callbackResult struct {
	code string
	err  error
}

// Authorize runs an interactive OAuth authorization-code flow with PKCE on a
// loopback redirect. It returns the exchanged token. The user opens the URL
// (for example in a browser) while the local server waits for the callback.
func Authorize(ctx context.Context, meta *AuthServerMetadata, opts AuthorizeOptions) (Token, error) {
	var zero Token
	if opts.OnURL == nil {
		return zero, fmt.Errorf("OnURL is required to present the authorization URL")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Minute
	}
	pkce, err := NewPKCE()
	if err != nil {
		return zero, err
	}
	stateBytes := make([]byte, 24)
	if _, err := rand.Read(stateBytes); err != nil {
		return zero, err
	}
	state := base64.RawURLEncoding.EncodeToString(stateBytes)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return zero, err
	}
	redirectURI := "http://" + listener.Addr().String() + "/callback"
	clientID := opts.ClientID
	if clientID == "" {
		if meta == nil || meta.RegistrationEndpoint == "" {
			listener.Close()
			return zero, fmt.Errorf("client id is required (the server does not support dynamic registration)")
		}
		clientID, err = RegisterClient(ctx, opts.HTTPClient, meta, redirectURI, opts.Scopes)
		if err != nil {
			listener.Close()
			return zero, err
		}
	}
	authURL, err := AuthorizationURL(meta, clientID, redirectURI, opts.Resource, pkce, state, opts.Scopes)
	if err != nil {
		listener.Close()
		return zero, err
	}

	results := make(chan callbackResult, 1)
	respond := func(w http.ResponseWriter, status int, text string) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		fmt.Fprintln(w, text)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	finish := func(w http.ResponseWriter, status int, text string, res callbackResult) {
		respond(w, status, text)
		select {
		case results <- res:
		default:
		}
	}
	srv := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/callback" {
				respond(w, http.StatusNotFound, "not found")
				return
			}
			q := r.URL.Query()
			if q.Get("state") != state {
				finish(w, http.StatusBadRequest, "authorization rejected: state mismatch",
					callbackResult{err: fmt.Errorf("authorization state mismatch")})
				return
			}
			if e := q.Get("error"); e != "" {
				desc := q.Get("error_description")
				finish(w, http.StatusBadRequest, "authorization failed: "+e,
					callbackResult{err: fmt.Errorf("authorization failed: %s %s", e, desc)})
				return
			}
			code := q.Get("code")
			if code == "" {
				finish(w, http.StatusBadRequest, "authorization rejected: missing code",
					callbackResult{err: fmt.Errorf("authorization callback is missing a code")})
				return
			}
			respond(w, http.StatusOK, "NimCode authorization complete. You can close this window.")
			select {
			case results <- callbackResult{code: code}:
			default:
			}
		}),
	}
	go func() { _ = srv.Serve(listener) }()
	// Shutdown (not Close) lets an in-flight callback response flush before
	// the listener and connections are torn down.
	defer func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutdownCancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	opts.OnURL(authURL)
	timeout := time.NewTimer(opts.Timeout)
	defer timeout.Stop()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-timeout.C:
		return zero, fmt.Errorf("authorization timed out after %s", opts.Timeout)
	case res := <-results:
		if res.err != nil {
			return zero, res.err
		}
		tok, err := ExchangeCode(ctx, opts.HTTPClient, meta, clientID, redirectURI, res.code, pkce, opts.Resource)
		if err != nil {
			return zero, err
		}
		tok.TokenEndpoint = meta.TokenEndpoint
		tok.ClientID = clientID
		return tok, nil
	}
}
