// Package permissions decides whether a tool call may run.
// It is independent of the terminal UI. Callers supply an Approver when a
// human decision is required.
package permissions

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
)

// Mode restricts which classes of work are even eligible.
type Mode string

const (
	ModeAgent    Mode = "agent"
	ModePlan     Mode = "plan"
	ModeAsk      Mode = "ask"
	ModeReview   Mode = "review"
	ModeReadOnly Mode = "readonly"
)

// Class is the risk class of an operation.
type Class string

const (
	ClassRead        Class = "read"
	ClassWrite       Class = "write"
	ClassExec        Class = "exec"
	ClassGitWrite    Class = "git_write"
	ClassDestructive Class = "destructive"
)

// Choice is a human or policy decision.
type Choice string

const (
	ChoiceAllowOnce    Choice = "allow_once"
	ChoiceAllowSession Choice = "allow_session"
	ChoiceDeny         Choice = "deny"
)

// Request describes one operation that needs a decision.
type Request struct {
	CallID       string
	Tool         string
	Class        Class
	Summary      string
	Paths        []string
	Command      string
	Environment  string
	Destructive  bool
	Consequences string
}

// Approver asks a human, or applies a non-interactive policy.
type Approver interface {
	Approve(ctx context.Context, req Request) (Choice, error)
}

// PolicyApprover is used outside the TUI. It allows non-destructive work
// only when Auto is set, and never approves destructive work.
type PolicyApprover struct {
	Auto bool
}

// Approve implements Approver.
func (p PolicyApprover) Approve(_ context.Context, req Request) (Choice, error) {
	if req.Destructive || req.Class == ClassDestructive {
		return ChoiceDeny, nil
	}
	if p.Auto {
		return ChoiceAllowOnce, nil
	}
	return ChoiceDeny, nil
}

// Engine is the centralized permission policy.
type Engine struct {
	mu               sync.Mutex
	mode             Mode
	auto             bool
	trustReads       bool
	allowDestructive bool
	session          map[string]struct{}
}

// NewEngine returns a safe default engine: reads trusted, writes ask, no auto.
func NewEngine() *Engine {
	return &Engine{
		mode:       ModeAgent,
		trustReads: true,
		session:    map[string]struct{}{},
	}
}

// SetMode changes the operating mode.
func (e *Engine) SetMode(m Mode) {
	e.mu.Lock()
	e.mode = m
	e.mu.Unlock()
}

// Mode returns the current mode.
func (e *Engine) Mode() Mode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mode
}

// SetAuto toggles auto-approval of non-destructive operations.
func (e *Engine) SetAuto(v bool) {
	e.mu.Lock()
	e.auto = v
	e.mu.Unlock()
}

// Auto reports whether non-destructive operations are auto-approved.
func (e *Engine) Auto() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.auto
}

// SetTrustReads toggles implicit approval of workspace reads.
func (e *Engine) SetTrustReads(v bool) {
	e.mu.Lock()
	e.trustReads = v
	e.mu.Unlock()
}

// SetAllowDestructive toggles whether auto mode may also approve destructive
// operations. The default is false. The model cannot change this.
func (e *Engine) SetAllowDestructive(v bool) {
	e.mu.Lock()
	e.allowDestructive = v
	e.mu.Unlock()
}

// AllowSession remembers a specific grant.
func (e *Engine) AllowSession(key string) {
	e.mu.Lock()
	e.session[key] = struct{}{}
	e.mu.Unlock()
}

// SessionKeys returns the grants remembered for this process.
func (e *Engine) SessionKeys() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.session))
	for k := range e.session {
		out = append(out, k)
	}
	return out
}

// ResetSession drops remembered grants.
func (e *Engine) ResetSession() {
	e.mu.Lock()
	e.session = map[string]struct{}{}
	e.mu.Unlock()
}

// Decide returns the choice for req. Destructive operations are not approved
// merely because auto mode is on.
func (e *Engine) Decide(ctx context.Context, req Request, approver Approver) (Choice, error) {
	e.mu.Lock()
	if e.readOnly() && req.Class != ClassRead {
		e.mu.Unlock()
		return ChoiceDeny, nil
	}
	if e.preAllow(req) {
		e.mu.Unlock()
		return ChoiceAllowOnce, nil
	}
	e.mu.Unlock()

	if approver == nil {
		return ChoiceDeny, errors.New("approval required and no approver is configured")
	}
	choice, err := approver.Approve(ctx, req)
	if err != nil {
		return ChoiceDeny, err
	}
	if choice == ChoiceAllowSession {
		e.mu.Lock()
		e.session[SessionKey(req)] = struct{}{}
		e.mu.Unlock()
	}
	return choice, nil
}

func (e *Engine) readOnly() bool {
	switch e.mode {
	case ModePlan, ModeAsk, ModeReview, ModeReadOnly:
		return true
	default:
		return false
	}
}

func (e *Engine) preAllow(req Request) bool {
	if _, ok := e.session[SessionKey(req)]; ok {
		return true
	}
	if req.Class == ClassRead && e.trustReads {
		return true
	}
	destructive := req.Destructive || req.Class == ClassDestructive
	if e.auto && !destructive {
		return true
	}
	if e.auto && destructive && e.allowDestructive {
		return true
	}
	return false
}

// Allowed reports whether choice permits execution.
func Allowed(choice Choice) bool {
	return choice == ChoiceAllowOnce || choice == ChoiceAllowSession
}

// SessionKey identifies what an "allow for session" grant covers.
// Shell grants are the exact command. Other tools are granted by name.
func SessionKey(req Request) string {
	if req.Class == ClassExec {
		return "cmd:" + strings.TrimSpace(req.Command)
	}
	return "tool:" + req.Tool
}

var destructivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]|&&|\|\|)\s*(sudo\s+)?rm\s+`),
	regexp.MustCompile(`(?i)\b(mkfs|shutdown|reboot|poweroff|halt)\b`),
	regexp.MustCompile(`(?i)(^|[;&|])\s*(sudo\s+)?dd\s+`),
	regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`),
	regexp.MustCompile(`(?i)\bgit\s+clean\b`),
	regexp.MustCompile(`(?i)\bgit\s+checkout\s+--`),
	regexp.MustCompile(`(?i)\bgit\s+restore\b`),
	regexp.MustCompile(`(?i)\bgit\s+push\b[^\n]*--force`),
	regexp.MustCompile(`(?i)\bchmod\s+-R\s+0`),
	regexp.MustCompile(`(?i)\bshred\b`),
	regexp.MustCompile(`(?i)>\s*/dev/sd`),
	regexp.MustCompile(`(?i)\btruncate\s+`),
}

// IsDestructiveCommand reports whether a shell command matches known
// destructive patterns. This is a backstop, not a sandbox.
func IsDestructiveCommand(command string) bool {
	for _, re := range destructivePatterns {
		if re.MatchString(command) {
			return true
		}
	}
	return false
}
