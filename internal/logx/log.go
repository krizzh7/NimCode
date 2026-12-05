// Package logx configures structured logging that redacts credentials.
package logx

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/nimcode/nimcode/internal/redact"
)

var secrets []string

// Setup writes JSON logs to path. When alsoStderr is set, records are also
// written to stderr. The TUI leaves alsoStderr false so logs do not corrupt
// the screen.
func Setup(path, level string, alsoStderr bool) error {
	var lvl slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "info":
		lvl = slog.LevelInfo
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		return fmt.Errorf("unknown log level %q", level)
	}
	var w io.Writer = io.Discard
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("open log file: %w", err)
		}
		w = f
	}
	if alsoStderr {
		w = io.MultiWriter(w, os.Stderr)
	}
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lvl})
	slog.SetDefault(slog.New(redactHandler{h: h}))
	return nil
}

// SetSecrets registers secret values that must never appear in logs.
func SetSecrets(values ...string) {
	secrets = append([]string(nil), values...)
}

// Info writes an informational log line.
func Info(msg string, args ...any) {
	slog.Info(redact.String(msg, secrets), redactArgs(args)...)
}

// Warn writes a warning.
func Warn(msg string, args ...any) {
	slog.Warn(redact.String(msg, secrets), redactArgs(args)...)
}

// Error writes an error log.
func Error(msg string, args ...any) {
	slog.Error(redact.String(msg, secrets), redactArgs(args)...)
}

// Debug writes a debug log.
func Debug(msg string, args ...any) {
	slog.Debug(redact.String(msg, secrets), redactArgs(args)...)
}

func redactArgs(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		if s, ok := a.(string); ok {
			out[i] = redact.String(s, secrets)
			continue
		}
		out[i] = a
	}
	return out
}

type redactHandler struct{ h slog.Handler }

func (r redactHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return r.h.Enabled(ctx, level)
}

func (r redactHandler) Handle(ctx context.Context, rec slog.Record) error {
	rec.Message = redact.String(rec.Message, secrets)
	var attrs []slog.Attr
	rec.Attrs(func(a slog.Attr) bool {
		attrs = append(attrs, redactAttr(a))
		return true
	})
	cloned := slog.NewRecord(rec.Time, rec.Level, rec.Message, rec.PC)
	cloned.AddAttrs(attrs...)
	return r.h.Handle(ctx, cloned)
}

func (r redactHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = redactAttr(a)
	}
	return redactHandler{h: r.h.WithAttrs(clean)}
}

func (r redactHandler) WithGroup(name string) slog.Handler {
	return redactHandler{h: r.h.WithGroup(name)}
}

func redactAttr(a slog.Attr) slog.Attr {
	if a.Value.Kind() == slog.KindString {
		a.Value = slog.StringValue(redact.String(a.Value.String(), secrets))
	}
	return a
}
