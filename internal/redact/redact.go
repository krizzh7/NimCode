// Package redact removes credential material from text that may be logged,
// persisted, or shown in errors.
package redact

import (
	"regexp"
	"strings"
)

var (
	skKey     = regexp.MustCompile(`\bsk-[A-Za-z0-9]{16,}\b`)
	nvKey     = regexp.MustCompile(`\bnvapi-[A-Za-z0-9_-]{16,}\b`)
	bearer    = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._\-]{12,}`)
	assignKey = regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?token|secret|password)\b(\s*[:=]\s*["']?)([^\s"']{8,})`)
)

// String redacts known secret values and common credential shapes.
// Short secret values are ignored so ordinary words are not blanked out.
func String(s string, secrets []string) string {
	for _, secret := range secrets {
		if len(secret) < 8 {
			continue
		}
		s = strings.ReplaceAll(s, secret, "[REDACTED]")
	}
	s = skKey.ReplaceAllString(s, "[REDACTED]")
	s = nvKey.ReplaceAllString(s, "[REDACTED]")
	s = bearer.ReplaceAllString(s, "Bearer [REDACTED]")
	s = assignKey.ReplaceAllString(s, "${1}${2}[REDACTED]")
	return s
}
