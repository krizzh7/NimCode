package openai

import (
	"fmt"
	"strings"
	"testing"
)

func TestAPIErrorHints(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   string
	}{
		{401, "unauthorized", "API key"},
		{403, "forbidden", "access denied"},
		{404, "not found", "not found"},
		{408, "timeout", "timed out"},
		{429, "slow down", "rate limited"},
		{500, "boom", "server error"},
		{503, "unavailable", "server error"},
		{413, "too big", "too large"},
		{400, `{"error":{"message":"This model's maximum context length is 8192 tokens"}}`, "context window"},
		{400, "bad request", "rejected"},
		{418, "teapot", ""},
	}
	for _, c := range cases {
		e := &APIError{Status: c.status, Body: c.body}
		got := e.Error()
		if !strings.Contains(got, fmt.Sprintf("HTTP %d", c.status)) {
			t.Fatalf("status missing from %q", got)
		}
		if c.want != "" && !strings.Contains(got, c.want) {
			t.Fatalf("status %d: %q does not contain %q", c.status, got, c.want)
		}
		if c.want == "" && strings.Contains(got, "(") {
			t.Fatalf("status %d should have no hint: %q", c.status, got)
		}
	}
}

func TestAPIErrorBodyTruncated(t *testing.T) {
	e := &APIError{Status: 500, Body: strings.Repeat("x", 2000)}
	if got := e.Error(); len(got) > 400 {
		t.Fatalf("body not truncated: %d bytes", len(got))
	}
}
