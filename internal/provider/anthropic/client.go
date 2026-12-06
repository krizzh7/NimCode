// Package anthropic implements the Anthropic Messages API provider.
package anthropic

import (
	"bufio"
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
)

const apiVersion = "2023-06-01"

// Options configures the client.
type Options struct {
	Name       string
	BaseURL    string
	APIKey     string
	KeyEnv     string
	Model      string
	RequireKey bool
	HTTP       *http.Client
	MaxTokens  int
	MaxRetries int
	OnRetry    func()
}

// Client talks to the Anthropic Messages API.
type Client struct {
	name       string
	baseURL    string
	apiKey     string
	keyEnv     string
	requireKey bool
	http       *http.Client
	maxTokens  int
	maxRetries int
	onRetry    func()
	secrets    []string

	mu    sync.Mutex
	model string
}

// New builds a client.
func New(opt Options) (*Client, error) {
	if strings.TrimSpace(opt.BaseURL) == "" {
		return nil, errors.New("base URL is required")
	}
	if strings.TrimSpace(opt.Model) == "" {
		return nil, errors.New("model is required")
	}
	if opt.MaxTokens <= 0 {
		opt.MaxTokens = 8192
	}
	if opt.MaxRetries <= 0 {
		opt.MaxRetries = 4
	}
	ht := opt.HTTP
	if ht == nil {
		ht = &http.Client{Timeout: 5 * time.Minute}
	}
	secrets := []string{}
	if len(opt.APIKey) >= 8 {
		secrets = append(secrets, opt.APIKey)
	}
	name := opt.Name
	if name == "" {
		name = "anthropic"
	}
	return &Client{
		name: name, baseURL: strings.TrimRight(opt.BaseURL, "/"), apiKey: opt.APIKey,
		keyEnv: opt.KeyEnv, requireKey: opt.RequireKey, http: ht, maxTokens: opt.MaxTokens,
		maxRetries: opt.MaxRetries, onRetry: opt.OnRetry, secrets: secrets, model: opt.Model,
	}, nil
}

// Name returns the provider name.
func (c *Client) Name() string { return c.name }

// Model returns the active model.
func (c *Client) Model() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.model
}

// SetModel changes the active model.
func (c *Client) SetModel(m string) {
	c.mu.Lock()
	c.model = m
	c.mu.Unlock()
}

// BaseURL returns the configured endpoint.
func (c *Client) BaseURL() string { return c.baseURL }

// Capabilities reports what this provider supports. Anthropic has no
// OpenAI-style response_format, so structured output is false.
func (c *Client) Capabilities() provider.Capabilities {
	return provider.Capabilities{Streaming: true, Tools: true, Structured: false}
}

// APIError is a non-success HTTP response.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	body := e.Body
	if len(body) > 300 {
		body = body[:300]
	}
	hint := ""
	switch {
	case strings.Contains(strings.ToLower(body), "prompt is too long"), strings.Contains(strings.ToLower(body), "context"):
		hint = "the request exceeds the model's context window; compact the conversation"
	case e.Status == http.StatusUnauthorized:
		hint = "authentication failed; check the API key environment variable"
	case e.Status == http.StatusTooManyRequests:
		hint = "rate limited; retry later"
	case e.Status >= 500:
		hint = "provider server error; retry later"
	}
	if hint != "" {
		return fmt.Sprintf("provider returned HTTP %d: %s (%s)", e.Status, strings.TrimSpace(body), hint)
	}
	return fmt.Sprintf("provider returned HTTP %d: %s", e.Status, strings.TrimSpace(body))
}

// Chat starts a streaming Messages request.
func (c *Client) Chat(ctx context.Context, req provider.Request) (provider.Stream, error) {
	key := c.apiKey
	if c.requireKey && key == "" {
		return nil, fmt.Errorf("API key is not set; export %s", c.keyEnv)
	}
	model := req.Model
	if model == "" {
		model = c.Model()
	}
	payload, err := c.payload(model, req)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		httpReq.Header.Set("anthropic-version", apiVersion)
		if key != "" {
			httpReq.Header.Set("x-api-key", key)
		}
		resp, err := c.http.Do(httpReq)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = err
			if attempt == c.maxRetries-1 {
				return nil, err
			}
			if err := sleep(ctx, backoff(attempt, 0)); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			sctx, cancel := context.WithCancel(ctx)
			return &stream{ctx: sctx, cancel: cancel, body: resp.Body, br: bufio.NewReaderSize(resp.Body, 64*1024)}, nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		apiErr := &APIError{Status: resp.StatusCode, Body: redact.String(string(body), c.secrets)}
		if retryable(resp.StatusCode) && attempt < c.maxRetries-1 {
			lastErr = apiErr
			if c.onRetry != nil {
				c.onRetry()
			}
			if err := sleep(ctx, backoff(attempt, retryAfter(resp.Header))); err != nil {
				return nil, err
			}
			continue
		}
		return nil, apiErr
	}
	if lastErr == nil {
		lastErr = errors.New("provider request failed")
	}
	return nil, lastErr
}

func (c *Client) endpoint() string {
	if strings.HasSuffix(c.baseURL, "/messages") {
		return c.baseURL
	}
	return c.baseURL + "/messages"
}

type anthMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

type anthTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// convert maps NimCode's OpenAI-style conversation to Anthropic messages.
func convert(messages []conv.Message) (system string, out []anthMessage) {
	var systems []string
	appendBlock := func(role string, block any) {
		if n := len(out); n > 0 && out[n-1].Role == role {
			out[n-1].Content = append(out[n-1].Content, block)
			return
		}
		out = append(out, anthMessage{Role: role, Content: []any{block}})
	}
	for _, m := range messages {
		switch m.Role {
		case conv.RoleSystem:
			systems = append(systems, m.Content)
		case conv.RoleUser:
			appendBlock("user", map[string]any{"type": "text", "text": m.Content})
		case conv.RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				appendBlock("assistant", map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				if strings.TrimSpace(tc.Arguments) != "" {
					if err := json.Unmarshal([]byte(tc.Arguments), &input); err != nil {
						input = map[string]any{"input": tc.Arguments}
					}
				}
				appendBlock("assistant", map[string]any{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": input})
			}
		case conv.RoleTool:
			appendBlock("user", map[string]any{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content})
		}
	}
	return strings.Join(systems, "\n\n"), out
}

func (c *Client) payload(model string, req provider.Request) ([]byte, error) {
	system, msgs := convert(req.Messages)
	body := map[string]any{
		"model":      model,
		"max_tokens": c.maxTokens,
		"messages":   msgs,
		"stream":     true,
	}
	if system != "" {
		body["system"] = system
	}
	if req.Temperature > 0 {
		body["temperature"] = req.Temperature
	}
	if len(req.Tools) > 0 {
		list := make([]anthTool, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			list = append(list, anthTool{Name: t.Name, Description: t.Description, InputSchema: params})
		}
		body["tools"] = list
	}
	return json.Marshal(body)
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
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

func backoff(attempt int, hinted time.Duration) time.Duration {
	if hinted > 0 {
		if hinted > 30*time.Second {
			hinted = 30 * time.Second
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
	return base + time.Duration(rand.IntN(100))*time.Millisecond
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

type rawEvent struct {
	Type         string `json:"type"`
	Index        int    `json:"index"`
	ContentBlock struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Message struct {
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	Usage struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// stream decodes Anthropic SSE events into provider events.
type stream struct {
	ctx    context.Context
	cancel context.CancelFunc
	body   io.ReadCloser
	br     *bufio.Reader
	once   sync.Once
}

func (s *stream) Recv() (provider.Event, error) {
	for {
		line, err := s.br.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return provider.Event{}, io.EOF
			}
			return provider.Event{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		var ev rawEvent
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			return provider.Event{}, fmt.Errorf("malformed provider event: %w", err)
		}
		switch ev.Type {
		case "content_block_start":
			if ev.ContentBlock.Type == "tool_use" {
				return provider.Event{ToolDeltas: []provider.ToolDelta{{Index: ev.Index, ID: ev.ContentBlock.ID, Name: ev.ContentBlock.Name}}}, nil
			}
		case "content_block_delta":
			switch ev.Delta.Type {
			case "text_delta":
				return provider.Event{Text: ev.Delta.Text}, nil
			case "input_json_delta":
				return provider.Event{ToolDeltas: []provider.ToolDelta{{Index: ev.Index, Arguments: ev.Delta.PartialJSON}}}, nil
			}
		case "message_start":
			return provider.Event{Usage: &provider.Usage{InputTokens: ev.Message.Usage.InputTokens}}, nil
		case "message_delta":
			return provider.Event{Usage: &provider.Usage{OutputTokens: ev.Usage.OutputTokens}, Finish: ev.Delta.StopReason}, nil
		case "message_stop":
			return provider.Event{}, io.EOF
		case "error":
			return provider.Event{}, fmt.Errorf("provider error: %s: %s", ev.Error.Type, ev.Error.Message)
		}
	}
}

func (s *stream) Close() error {
	s.once.Do(s.cancel)
	return s.body.Close()
}
