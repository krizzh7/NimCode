// Package gemini implements the Google Gemini API provider.
//
// Gemini has no tool-call IDs and streams complete functionCall parts, so the
// adapter synthesizes stable IDs and maps tool results back by function name.
package gemini

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nimcode/nimcode/internal/conv"
	"github.com/nimcode/nimcode/internal/provider"
	"github.com/nimcode/nimcode/internal/redact"
)

// Options configures the client.
type Options struct {
	Name       string
	BaseURL    string
	APIKey     string
	KeyEnv     string
	Model      string
	RequireKey bool
	HTTP       *http.Client
	MaxRetries int
	OnRetry    func()
}

// Client talks to the Gemini API.
type Client struct {
	name       string
	baseURL    string
	apiKey     string
	keyEnv     string
	requireKey bool
	http       *http.Client
	maxRetries int
	onRetry    func()
	secrets    []string

	mu    sync.Mutex
	model string
}

// New builds a client. The model may be supplied later by a stage.
func New(opt Options) (*Client, error) {
	if strings.TrimSpace(opt.BaseURL) == "" {
		return nil, errors.New("base URL is required")
	}
	if opt.MaxRetries <= 0 {
		opt.MaxRetries = 4
	}
	ht := opt.HTTP
	if ht == nil {
		ht = &http.Client{Timeout: 5 * time.Minute}
	}
	var secrets []string
	if len(opt.APIKey) >= 8 {
		secrets = append(secrets, opt.APIKey)
	}
	name := opt.Name
	if name == "" {
		name = "gemini"
	}
	return &Client{
		name: name, baseURL: strings.TrimRight(opt.BaseURL, "/"), apiKey: opt.APIKey,
		keyEnv: opt.KeyEnv, requireKey: opt.RequireKey, http: ht, maxRetries: opt.MaxRetries,
		onRetry: opt.OnRetry, secrets: secrets, model: opt.Model,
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

// Capabilities: streaming and tools; structured output translation is not
// implemented, so it is reported as false rather than assumed.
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
	case strings.Contains(strings.ToLower(body), "token") && (strings.Contains(strings.ToLower(body), "exceed") || strings.Contains(strings.ToLower(body), "limit")):
		hint = "the request may exceed the model's context window; compact the conversation"
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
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

// Chat starts a streaming generateContent request.
func (c *Client) Chat(ctx context.Context, req provider.Request) (provider.Stream, error) {
	key := c.apiKey
	if c.requireKey && key == "" {
		return nil, fmt.Errorf("API key is not set; export %s", c.keyEnv)
	}
	model := req.Model
	if model == "" {
		model = c.Model()
	}
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("model is empty")
	}
	payload, err := c.payload(req)
	if err != nil {
		return nil, err
	}
	endpoint := c.endpoint(model)
	var lastErr error
	for attempt := 0; attempt < c.maxRetries; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		if key != "" {
			httpReq.Header.Set("x-goog-api-key", key)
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
			if err := sleep(ctx, backoff(attempt)); err != nil {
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
			if err := sleep(ctx, backoff(attempt)); err != nil {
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

func (c *Client) endpoint(model string) string {
	return c.baseURL + "/models/" + url.PathEscape(model) + ":streamGenerateContent?alt=sse"
}

// convert maps the conversation to Gemini contents. Tool results are matched
// to their function name through the preceding tool call IDs.
func convert(messages []conv.Message) (system string, contents []map[string]any) {
	var systems []string
	nameByCall := map[string]string{}
	appendPart := func(role string, part map[string]any) {
		if n := len(contents); n > 0 && contents[n-1]["role"] == role {
			contents[n-1]["parts"] = append(contents[n-1]["parts"].([]any), part)
			return
		}
		contents = append(contents, map[string]any{"role": role, "parts": []any{part}})
	}
	for _, m := range messages {
		switch m.Role {
		case conv.RoleSystem:
			systems = append(systems, m.Content)
		case conv.RoleUser:
			appendPart("user", map[string]any{"text": m.Content})
		case conv.RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				appendPart("model", map[string]any{"text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				nameByCall[tc.ID] = tc.Name
				var args map[string]any
				if strings.TrimSpace(tc.Arguments) != "" {
					if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
						args = map[string]any{"input": tc.Arguments}
					}
				}
				if args == nil {
					args = map[string]any{}
				}
				appendPart("model", map[string]any{"functionCall": map[string]any{"name": tc.Name, "args": args}})
			}
		case conv.RoleTool:
			name := nameByCall[m.ToolCallID]
			if name == "" {
				name = m.Name
			}
			appendPart("user", map[string]any{"functionResponse": map[string]any{
				"name": name, "response": map[string]any{"result": m.Content},
			}})
		}
	}
	return strings.Join(systems, "\n\n"), contents
}

func (c *Client) payload(req provider.Request) ([]byte, error) {
	system, contents := convert(req.Messages)
	body := map[string]any{"contents": contents}
	if system != "" {
		body["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": system}}}
	}
	if len(req.Tools) > 0 {
		var decls []any
		for _, t := range req.Tools {
			params := t.Parameters
			if params == nil {
				params = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			decls = append(decls, map[string]any{"name": t.Name, "description": t.Description, "parameters": params})
		}
		body["tools"] = []any{map[string]any{"functionDeclarations": decls}}
	}
	if req.Temperature > 0 {
		body["generationConfig"] = map[string]any{"temperature": req.Temperature}
	}
	return json.Marshal(body)
}

func retryable(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500
}

func backoff(attempt int) time.Duration {
	base := 300 * time.Millisecond
	for i := 0; i < attempt; i++ {
		base *= 2
		if base > 8*time.Second {
			base = 8 * time.Second
			break
		}
	}
	return base
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type rawChunk struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text         string `json:"text"`
				FunctionCall *struct {
					Name string         `json:"name"`
					Args map[string]any `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
			Role string `json:"role"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
	} `json:"usageMetadata"`
}

// stream decodes Gemini SSE chunks.
type stream struct {
	ctx    context.Context
	cancel context.CancelFunc
	body   io.ReadCloser
	br     *bufio.Reader
	once   sync.Once
	tool   int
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
		var chunk rawChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return provider.Event{}, fmt.Errorf("malformed provider chunk: %w", err)
		}
		ev := provider.Event{}
		for _, cand := range chunk.Candidates {
			for _, part := range cand.Content.Parts {
				if part.Text != "" {
					ev.Text += part.Text
				}
				if part.FunctionCall != nil {
					args, _ := json.Marshal(part.FunctionCall.Args)
					ev.ToolDeltas = append(ev.ToolDeltas, provider.ToolDelta{
						Index: s.tool, ID: fmt.Sprintf("gemini_%d", s.tool),
						Name: part.FunctionCall.Name, Arguments: string(args),
					})
					s.tool++
				}
			}
			if cand.FinishReason != "" {
				ev.Finish = mapFinish(cand.FinishReason)
				ev.Usage = &provider.Usage{
					InputTokens:  chunk.UsageMetadata.PromptTokenCount,
					OutputTokens: chunk.UsageMetadata.CandidatesTokenCount,
					TotalTokens:  chunk.UsageMetadata.TotalTokenCount,
				}
			}
		}
		if ev.Text != "" || len(ev.ToolDeltas) > 0 || ev.Finish != "" {
			return ev, nil
		}
	}
}

func mapFinish(reason string) string {
	switch reason {
	case "STOP":
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT":
		return "content_filter"
	default:
		return strings.ToLower(reason)
	}
}

func (s *stream) Close() error {
	s.once.Do(s.cancel)
	return s.body.Close()
}

var _ = strconv.Itoa
