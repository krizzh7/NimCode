// Package openai implements an OpenAI-compatible chat client used by NVIDIA
// NIM, OpenAI, OpenRouter, Ollama, and custom endpoints.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/redact"
	"github.com/nimcode/nimcode/internal/version"
)

// APIError is a non-success HTTP response from a provider.
type APIError struct {
	Status int
	Body   string
}

// Hint returns an actionable explanation for common provider failures.
// It never includes credentials.
func (e *APIError) Hint() string {
	low := strings.ToLower(e.Body)
	switch {
	case strings.Contains(low, "context_length_exceeded"),
		strings.Contains(low, "maximum context length"),
		strings.Contains(low, "context window"),
		strings.Contains(low, "too many tokens"):
		return "the request exceeds the model's context window; run /compact or lower context_budget"
	}
	switch e.Status {
	case http.StatusBadRequest:
		return "the provider rejected the request; check the model name and parameters"
	case http.StatusUnauthorized:
		return "authentication failed; check the API key environment variable"
	case http.StatusForbidden:
		return "access denied for this model or account"
	case http.StatusNotFound:
		low := strings.ToLower(e.Body)
		trimmed := strings.TrimSpace(e.Body)
		if strings.HasPrefix(trimmed, "<") || (!strings.Contains(low, "model") && !strings.HasPrefix(trimmed, "{")) {
			return "endpoint not found: check base_url and the API path"
		}
		if strings.Contains(low, "model") {
			return "model not found: check the model name (/model)"
		}
		return "model or endpoint not found; check the model name and base_url"
	case http.StatusRequestTimeout:
		return "the provider timed out; retry the request"
	case http.StatusRequestEntityTooLarge:
		return "the request is too large; compact the conversation or reduce context_budget"
	case http.StatusTooManyRequests:
		return "rate limited; wait and retry"
	}
	if e.Status >= 500 {
		return "provider server error; retry later"
	}
	return ""
}

func (e *APIError) Error() string {
	body := e.Body
	if len(body) > 300 {
		body = body[:300]
	}
	msg := fmt.Sprintf("provider returned HTTP %d: %s", e.Status, strings.TrimSpace(body))
	if hint := e.Hint(); hint != "" {
		msg += " (" + hint + ")"
	}
	return msg
}

// Options configures the shared OpenAI-compatible client.
type Options struct {
	Name         string
	BaseURL      string
	APIKey       string
	KeyEnv       string
	Model        string
	RequireKey   bool
	HTTP         *http.Client
	MaxRetries   int
	ExtraHeaders map[string]string
	OnRetry      func()
	// KeySource resolves the API key for each request, enabling multi-key
	// selection and rotation. It must not return the key in errors.
	KeySource func() (string, error)
}

// Client performs chat completions against an OpenAI-compatible endpoint.
type Client struct {
	name         string
	baseURL      string
	apiKey       string
	keyEnv       string
	requireKey   bool
	http         *http.Client
	maxRetries   int
	extraHeaders map[string]string
	onRetry      func()
	keySource    func() (string, error)
	secrets      []string

	mu            sync.Mutex
	model         string
	streamOptions bool
	caps          provider.Capabilities
}

// New builds a client. The API key is kept in memory and is not logged.
func New(opt Options) (*Client, error) {
	if strings.TrimSpace(opt.BaseURL) == "" {
		return nil, errors.New("base URL is required")
	}
	if opt.MaxRetries <= 0 {
		opt.MaxRetries = 4
	}
	ht := opt.HTTP
	if ht == nil {
		ht = &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          32,
				MaxIdleConnsPerHost:   8,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: 60 * time.Second,
				ExpectContinueTimeout: time.Second,
			},
		}
	}
	name := opt.Name
	if name == "" {
		name = "openai-compatible"
	}
	secrets := []string{}
	if len(opt.APIKey) >= 8 {
		secrets = append(secrets, opt.APIKey)
	}
	return &Client{
		name:          name,
		baseURL:       strings.TrimRight(opt.BaseURL, "/"),
		apiKey:        opt.APIKey,
		keyEnv:        opt.KeyEnv,
		requireKey:    opt.RequireKey,
		http:          ht,
		maxRetries:    opt.MaxRetries,
		extraHeaders:  opt.ExtraHeaders,
		onRetry:       opt.OnRetry,
		keySource:     opt.KeySource,
		secrets:       secrets,
		model:         opt.Model,
		streamOptions: true,
		caps: provider.Capabilities{
			Streaming:  true,
			Tools:      true,
			Structured: true,
		},
	}, nil
}

func (c *Client) Name() string { return c.name }
func (c *Client) Model() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.model
}
func (c *Client) SetModel(m string) {
	c.mu.Lock()
	c.model = m
	c.mu.Unlock()
}
func (c *Client) BaseURL() string { return c.baseURL }
func (c *Client) Capabilities() provider.Capabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

func (c *Client) disableTools() {
	c.mu.Lock()
	c.caps.Tools = false
	c.mu.Unlock()
}

func (c *Client) disableStreamOptions() {
	c.mu.Lock()
	c.streamOptions = false
	c.mu.Unlock()
}

func (c *Client) disableStructured() {
	c.mu.Lock()
	c.caps.Structured = false
	c.mu.Unlock()
}

// Chat starts a streaming completion. Retries apply to connection setup and
// HTTP 429/5xx responses before any event is delivered. A stream that breaks
// after the first byte is returned as an error and is not replayed.
func (c *Client) Chat(ctx context.Context, req provider.Request) (provider.Stream, error) {
	key := c.apiKey
	if c.keySource != nil {
		resolved, err := c.keySource()
		if err != nil {
			return nil, err
		}
		key = resolved
	}
	if c.requireKey && key == "" {
		env := c.keyEnv
		if env == "" {
			env = "the configured API key variable"
		}
		return nil, fmt.Errorf("API key is not set; export %s", env)
	}
	model := req.Model
	if model == "" {
		model = c.Model()
	}
	if model == "" {
		return nil, errors.New("model is empty")
	}
	useTools := len(req.Tools) > 0 && c.Capabilities().Tools
	useStreamOpts := true
	c.mu.Lock()
	useStreamOpts = c.streamOptions
	c.mu.Unlock()
	useStructured := req.ResponseFormat != nil && c.Capabilities().Structured
	stripped := false
	for pass := 0; pass < 4; pass++ {
		body, contentType, err := c.post(ctx, model, req, useTools, useStreamOpts, useStructured, key)
		if err != nil {
			var api *APIError
			if errors.As(err, &api) && api.Status == http.StatusBadRequest {
				low := strings.ToLower(api.Body)
				if useStreamOpts && strings.Contains(low, "stream_options") {
					useStreamOpts = false
					c.disableStreamOptions()
					continue
				}
				if useStructured && strings.Contains(low, "response_format") {
					useStructured = false
					c.disableStructured()
					continue
				}
				if useTools && (strings.Contains(low, "tool") || strings.Contains(low, "function")) {
					useTools = false
					stripped = true
					c.disableTools()
					continue
				}
			}
			return nil, err
		}
		stream, err := newHTTPStream(ctx, body, contentType, stripped)
		if err != nil {
			return nil, err
		}
		return stream, nil
	}
	return nil, errors.New("provider request failed after capability fallbacks")
}

func (c *Client) post(ctx context.Context, model string, req provider.Request, useTools, useStreamOpts, useStructured bool, key string) (io.ReadCloser, string, error) {
	payload, err := c.payload(model, req, useTools, useStreamOpts, useStructured)
	if err != nil {
		return nil, "", err
	}
	endpoint := c.endpoint()
	var last error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, "", err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream, application/json")
		httpReq.Header.Set("User-Agent", "NimCode/"+version.Version)
		if key != "" {
			httpReq.Header.Set("Authorization", "Bearer "+key)
		}
		for k, v := range c.extraHeaders {
			httpReq.Header.Set(k, v)
		}
		resp, err := c.http.Do(httpReq)
		if err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			last = err
			if attempt == c.maxRetries-1 {
				return nil, "", err
			}
			c.noteRetry()
			if err := sleep(ctx, backoff(attempt, 0)); err != nil {
				return nil, "", err
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.Body, resp.Header.Get("Content-Type"), nil
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		apiErr := &APIError{Status: resp.StatusCode, Body: redact.String(string(b), c.secrets)}
		if retryable(resp.StatusCode) && attempt < c.maxRetries-1 {
			c.noteRetry()
			wait := backoff(attempt, retryAfter(resp.Header))
			if err := sleep(ctx, wait); err != nil {
				return nil, "", err
			}
			last = apiErr
			continue
		}
		return nil, "", apiErr
	}
	if last == nil {
		last = errors.New("provider request failed")
	}
	return nil, "", last
}

func (c *Client) endpoint() string {
	base := c.baseURL
	if strings.Contains(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

func (c *Client) payload(model string, req provider.Request, useTools, useStreamOpts, useStructured bool) ([]byte, error) {
	msgs := make([]map[string]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		item := map[string]any{
			"role":    m.Role,
			"content": m.Content,
		}
		if m.Role == conv.RoleTool {
			item["tool_call_id"] = m.ToolCallID
			if m.Name != "" {
				item["name"] = m.Name
			}
		}
		if m.Role == conv.RoleAssistant && len(m.ToolCalls) > 0 {
			calls := make([]map[string]any, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				calls = append(calls, map[string]any{
					"id":   tc.ID,
					"type": "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				})
			}
			item["tool_calls"] = calls
		}
		msgs = append(msgs, item)
	}
	body := map[string]any{
		"model":    model,
		"messages": msgs,
		"stream":   true,
	}
	if req.Temperature > 0 {
		body["temperature"] = req.Temperature
	}
	if useStreamOpts {
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	if useStructured {
		body["response_format"] = req.ResponseFormat
	}
	if useTools {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        t.Name,
					"description": t.Description,
					"parameters":  params,
				},
			})
		}
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	return json.Marshal(body)
}

func (c *Client) noteRetry() {
	if c.onRetry != nil {
		c.onRetry()
	}
}

func retryable(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500
}

func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	if when, err := http.ParseTime(v); err == nil {
		d := time.Until(when)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}

func backoff(attempt int, hinted time.Duration) time.Duration {
	if hinted > 0 {
		if hinted > 30*time.Second {
			return 30 * time.Second
		}
		return hinted
	}
	base := 300 * time.Millisecond
	for i := 0; i < attempt; i++ {
		base *= 2
		if base > 8*time.Second {
			base = 8 * time.Second
			break
		}
	}
	jitter := time.Duration(rand.IntN(100)) * time.Millisecond
	return base + jitter
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type httpStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	body   io.ReadCloser
	ch     chan streamItem
	once   sync.Once
	mu     sync.Mutex
	err    error
	notice string
}

type streamItem struct {
	ev provider.Event
}

func newHTTPStream(ctx context.Context, body io.ReadCloser, contentType string, stripped bool) (*httpStream, error) {
	sctx, cancel := context.WithCancel(ctx)
	s := &httpStream{
		ctx:    sctx,
		cancel: cancel,
		body:   body,
		ch:     make(chan streamItem, 32),
	}
	if stripped {
		s.notice = "This provider does not support tool calling. Continuing without tools."
	}
	go func() {
		<-sctx.Done()
		_ = body.Close()
	}()
	go s.read(contentType)
	return s, nil
}

func (s *httpStream) read(contentType string) {
	defer s.body.Close()
	if s.notice != "" {
		if !s.send(provider.Event{Notice: s.notice}) {
			return
		}
	}
	if strings.Contains(strings.ToLower(contentType), "application/json") && !strings.Contains(strings.ToLower(contentType), "text/event-stream") {
		b, err := io.ReadAll(io.LimitReader(s.body, 8<<20))
		if err != nil {
			s.finish(err)
			return
		}
		ev, err := decodeEnvelope(string(b))
		if err != nil {
			s.finish(err)
			return
		}
		if !s.send(ev) {
			return
		}
		s.finish(io.EOF)
		return
	}
	err := ParseSSE(s.body, func(ev provider.Event) error {
		if !s.send(ev) {
			return io.EOF
		}
		return nil
	})
	if err == nil {
		err = io.EOF
	}
	s.finish(err)
}

func (s *httpStream) send(ev provider.Event) bool {
	select {
	case <-s.ctx.Done():
		s.finish(s.ctx.Err())
		return false
	case s.ch <- streamItem{ev: ev}:
		return true
	}
}

func (s *httpStream) finish(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		s.err = err
		s.mu.Unlock()
		close(s.ch)
	})
}

func (s *httpStream) Recv() (provider.Event, error) {
	select {
	case <-s.ctx.Done():
		_ = s.body.Close()
		return provider.Event{}, s.ctx.Err()
	case item, ok := <-s.ch:
		if !ok {
			s.mu.Lock()
			err := s.err
			s.mu.Unlock()
			if err == nil || errors.Is(err, io.EOF) {
				return provider.Event{}, io.EOF
			}
			return provider.Event{}, err
		}
		return item.ev, nil
	}
}

func (s *httpStream) Close() error {
	s.cancel()
	return s.body.Close()
}
