package openai

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nimcode/nimcode/internal/provider"
)

const maxSSELine = 8 << 20

type rawChoice struct {
	Delta struct {
		Content          json.RawMessage `json:"content"`
		ToolCalls        []rawToolCall   `json:"tool_calls"`
		ReasoningContent string          `json:"reasoning_content"`
		Reasoning        string          `json:"reasoning"`
	} `json:"delta"`
	Message struct {
		Content   json.RawMessage `json:"content"`
		ToolCalls []rawToolCall   `json:"tool_calls"`
	} `json:"message"`
	FinishReason *string `json:"finish_reason"`
}

type rawToolCall struct {
	Index    *int   `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type rawUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
}

type rawEnvelope struct {
	Choices []rawChoice `json:"choices"`
	Usage   *rawUsage   `json:"usage"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (u *rawUsage) usage() *provider.Usage {
	if u == nil {
		return nil
	}
	in, out := u.PromptTokens, u.CompletionTokens
	if in == 0 && u.InputTokens > 0 {
		in = u.InputTokens
	}
	if out == 0 && u.OutputTokens > 0 {
		out = u.OutputTokens
	}
	total := u.TotalTokens
	if total == 0 {
		total = in + out
	}
	if in == 0 && out == 0 && total == 0 {
		return nil
	}
	return &provider.Usage{InputTokens: in, OutputTokens: out, TotalTokens: total}
}

func decodeContent(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("unsupported message content shape: %w", err)
	}
	return s, nil
}

func toolDeltas(calls []rawToolCall) []provider.ToolDelta {
	out := make([]provider.ToolDelta, 0, len(calls))
	for i, c := range calls {
		idx := i
		if c.Index != nil {
			idx = *c.Index
		}
		out = append(out, provider.ToolDelta{
			Index:     idx,
			ID:        c.ID,
			Name:      c.Function.Name,
			Arguments: c.Function.Arguments,
		})
	}
	return out
}

func decodeEnvelope(payload string) (provider.Event, error) {
	var env rawEnvelope
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		return provider.Event{}, fmt.Errorf("malformed provider response: %w", err)
	}
	if env.Error != nil && env.Error.Message != "" {
		return provider.Event{}, fmt.Errorf("provider error: %s", env.Error.Message)
	}
	ev := provider.Event{Usage: env.Usage.usage()}
	if len(env.Choices) == 0 {
		return ev, nil
	}
	ch := env.Choices[0]
	if ch.FinishReason != nil {
		ev.Finish = *ch.FinishReason
	}
	contentRaw := ch.Delta.Content
	tools := ch.Delta.ToolCalls
	if len(contentRaw) == 0 && len(tools) == 0 {
		contentRaw = ch.Message.Content
		tools = ch.Message.ToolCalls
	}
	text, err := decodeContent(contentRaw)
	if err != nil {
		return provider.Event{}, err
	}
	ev.Text = text
	if ch.Delta.ReasoningContent != "" {
		ev.Reasoning = ch.Delta.ReasoningContent
	} else {
		ev.Reasoning = ch.Delta.Reasoning
	}
	ev.ToolDeltas = toolDeltas(tools)
	return ev, nil
}

// ParseSSE reads an SSE body and invokes fn for each event.
// It returns io.EOF for a completed stream and io.ErrUnexpectedEOF when the
// body ends before [DONE] or a finish reason.
func ParseSSE(r io.Reader, fn func(provider.Event) error) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var data bytes.Buffer
	sawDone := false
	sawFinish := false
	dispatch := func() error {
		if data.Len() == 0 {
			return nil
		}
		payload := strings.TrimSpace(data.String())
		data.Reset()
		if payload == "" {
			return nil
		}
		if payload == "[DONE]" {
			sawDone = true
			return nil
		}
		ev, err := decodeEnvelope(payload)
		if err != nil {
			return err
		}
		if ev.Finish != "" {
			sawFinish = true
		}
		if ev.Text == "" && ev.Reasoning == "" && len(ev.ToolDeltas) == 0 && ev.Usage == nil && ev.Finish == "" {
			return nil
		}
		return fn(ev)
	}
	for {
		line, err := readLine(br, maxSSELine)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if derr := dispatch(); derr != nil {
					return derr
				}
				if sawDone || sawFinish {
					return io.EOF
				}
				if data.Len() == 0 && !sawDone && !sawFinish {
					return io.ErrUnexpectedEOF
				}
				return io.ErrUnexpectedEOF
			}
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if err := dispatch(); err != nil {
				return err
			}
			if sawDone {
				return io.EOF
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimPrefix(line, "data:")
			payload = strings.TrimPrefix(payload, " ")
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(payload)
		}
	}
}

func readLine(r *bufio.Reader, max int) (string, error) {
	var buf bytes.Buffer
	for {
		frag, err := r.ReadSlice('\n')
		buf.Write(frag)
		if buf.Len() > max {
			return "", fmt.Errorf("provider stream line exceeded %d bytes", max)
		}
		if err == nil {
			return buf.String(), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if buf.Len() == 0 {
				return "", io.EOF
			}
			return buf.String(), nil
		}
		return "", err
	}
}
