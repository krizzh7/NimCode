// Package portability moves session context between models without losing the
// original conversation.
//
// Context is explicit data: conversation records, checkpoints, decisions, and
// project memory. Nothing here pretends to transfer a provider's private
// internal reasoning.
package portability

import (
	"fmt"
	"strings"
	"time"

	"github.com/nimcode/nimcode/internal/continuity"
	"github.com/nimcode/nimcode/internal/conv"
)

// Layer classifies context material.
type Layer string

const (
	LayerGlobal  Layer = "global-project"
	LayerSession Layer = "session"
	LayerModel   Layer = "model-execution"
)

// Item is one piece of packed context.
type Item struct {
	Layer    Layer
	Source   string
	Text     string
	Priority int
	Tokens   int
}

// Snapshot is a versioned, portable view of a session's context.
type Snapshot struct {
	Version       int
	SessionID     string
	SourceModel   string
	Objective     string
	Messages      []conv.Message
	Checkpoint    *continuity.Checkpoint
	ProjectMemory string
	Decisions     []string
	CreatedAt     time.Time
}

// Package is the context prepared for a target model.
type Package struct {
	TargetModel string
	Items       []Item
	Retained    []string
	Summarized  []string
	Excluded    []string
	UsedTokens  int
	Budget      int
	CreatedAt   time.Time
}

// Build versions a snapshot. Messages are copied.
func Build(s SessionSnapshot) Snapshot {
	version := s.Version
	if version <= 0 {
		version = 1
	}
	return Snapshot{
		Version: version, SessionID: s.SessionID, SourceModel: s.SourceModel,
		Objective: s.Objective, Messages: append([]conv.Message(nil), s.Messages...),
		Checkpoint: s.Checkpoint, ProjectMemory: s.ProjectMemory,
		Decisions: append([]string(nil), s.Decisions...), CreatedAt: time.Now().UTC(),
	}
}

// SessionSnapshot is the input to Build.
type SessionSnapshot struct {
	Version       int
	SessionID     string
	SourceModel   string
	Objective     string
	Messages      []conv.Message
	Checkpoint    *continuity.Checkpoint
	ProjectMemory string
	Decisions     []string
}

// NextVersion returns the next snapshot version.
func NextVersion(prev int) int {
	if prev < 0 {
		return 1
	}
	return prev + 1
}

func estimate(s string) int { return len(s)/4 + 1 }

// Pack fits a snapshot into the target model's budget.
//
// effective budget = the smaller positive value of budgetTokens and
// contextWindow. Zero means unbounded. The original snapshot is not modified.
// Every turn is either retained, summarized (truncated), or excluded, and the
// lists report which.
func Pack(s Snapshot, targetModel string, budgetTokens, contextWindow int) Package {
	budget := 0
	for _, b := range []int{budgetTokens, contextWindow} {
		if b > 0 && (budget == 0 || b < budget) {
			budget = b
		}
	}
	pkg := Package{TargetModel: targetModel, Budget: budget, CreatedAt: time.Now().UTC()}
	used := 0
	fits := func(tokens int) bool { return budget == 0 || used+tokens <= budget }
	add := func(layer Layer, source, text string, priority int) bool {
		tokens := estimate(text)
		if !fits(tokens) {
			return false
		}
		pkg.Items = append(pkg.Items, Item{Layer: layer, Source: source, Text: text, Priority: priority, Tokens: tokens})
		used += tokens
		return true
	}

	// 1. Current objective is always first.
	if strings.TrimSpace(s.Objective) != "" {
		add(LayerModel, "objective", "Current objective: "+s.Objective, 1)
		pkg.Retained = append(pkg.Retained, "objective")
	}
	// 2. Task state and decisions from the latest checkpoint.
	if s.Checkpoint != nil {
		var b strings.Builder
		fmt.Fprintf(&b, "Task state: %s\nNext action: %s", s.Checkpoint.TaskState, s.Checkpoint.NextAction)
		if len(s.Checkpoint.Decisions) > 0 {
			b.WriteString("\nDecisions: " + strings.Join(s.Checkpoint.Decisions, "; "))
		}
		if add(LayerSession, "checkpoint", b.String(), 2) {
			pkg.Retained = append(pkg.Retained, fmt.Sprintf("checkpoint v%d", s.Checkpoint.Version))
		} else {
			pkg.Excluded = append(pkg.Excluded, "checkpoint")
		}
	}
	if len(s.Decisions) > 0 {
		text := "Session decisions: " + strings.Join(s.Decisions, "; ")
		if !add(LayerSession, "decisions", text, 3) {
			pkg.Excluded = append(pkg.Excluded, "decisions")
		}
	}
	// 3. Shared project memory.
	if strings.TrimSpace(s.ProjectMemory) != "" {
		if add(LayerGlobal, "project-memory", s.ProjectMemory, 4) {
			pkg.Retained = append(pkg.Retained, "project memory")
		} else {
			pkg.Excluded = append(pkg.Excluded, "project memory")
		}
	}

	// 4. Conversation, newest first, preserving assistant/tool pairing.
	groups := groupTurns(s.Messages)
	kept := 0
	for i := len(groups) - 1; i >= 0; i-- {
		g := groups[i]
		if fits(g.tokens) {
			for _, msg := range g.msgs {
				add(messageLayer(msg), "message", renderMessage(msg), 10)
			}
			pkg.Retained = append(pkg.Retained, g.label)
			kept++
			continue
		}
		// Try a truncated version of the newest message in the group.
		last := g.msgs[len(g.msgs)-1]
		remaining := 0
		if budget > 0 {
			remaining = budget - used
		}
		text := renderMessage(last)
		if remaining > 32 && len(text) > remaining*4 {
			cut := remaining*4 - 16
			if cut > 16 {
				add(messageLayer(last), "message", text[:cut]+"\n... (truncated for "+targetModel+")", 10)
				pkg.Summarized = append(pkg.Summarized, g.label+" (truncated)")
				kept++
				continue
			}
		}
		pkg.Excluded = append(pkg.Excluded, g.label)
	}
	if len(pkg.Excluded) > 0 {
		summary := fmt.Sprintf("%d older turn(s) excluded by the %s context budget.", len(pkg.Excluded), targetModel)
		if add(LayerSession, "compaction-summary", summary, 8) {
			pkg.Summarized = append(pkg.Summarized, "older-turn summary")
		}
	}
	pkg.UsedTokens = used
	return pkg
}

// Report is a human-readable account of what happened to the context.
func (p Package) Report() string {
	clip := func(list []string, n int) string {
		if len(list) > n {
			list = append(list[:n:n], fmt.Sprintf("… +%d", len(list)-n))
		}
		return strings.Join(list, ", ")
	}
	return fmt.Sprintf("context for %s: %d/%s tokens\nretained: %s\nsummarized: %s\nexcluded: %s",
		p.TargetModel, p.UsedTokens, budgetText(p.Budget),
		clip(p.Retained, 8), clip(p.Summarized, 8), clip(p.Excluded, 8))
}

func budgetText(n int) string {
	if n == 0 {
		return "unlimited"
	}
	return fmt.Sprintf("%d", n)
}

type turnGroup struct {
	msgs   []conv.Message
	tokens int
	label  string
}

// groupTurns keeps an assistant tool call with its tool results.
func groupTurns(msgs []conv.Message) []turnGroup {
	var out []turnGroup
	for i := 0; i < len(msgs); {
		start := i
		if msgs[i].Role == conv.RoleAssistant && len(msgs[i].ToolCalls) > 0 {
			i++
			for i < len(msgs) && msgs[i].Role == conv.RoleTool {
				i++
			}
		} else {
			i++
		}
		group := msgs[start:i]
		tokens := 0
		for _, msg := range group {
			tokens += estimate(renderMessage(msg))
		}
		out = append(out, turnGroup{msgs: group, tokens: tokens, label: fmt.Sprintf("%s #%d-%d", group[0].Role, start, i-1)})
	}
	return out
}

func messageLayer(msg conv.Message) Layer {
	if msg.Role == conv.RoleUser {
		return LayerModel
	}
	return LayerSession
}

func renderMessage(msg conv.Message) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s", msg.Role, msg.Content)
	for _, call := range msg.ToolCalls {
		fmt.Fprintf(&b, "\n  tool_call %s(%s)", call.Name, call.Arguments)
	}
	if msg.Role == conv.RoleTool {
		fmt.Fprintf(&b, "\n  tool_result for %s", msg.ToolCallID)
	}
	return b.String()
}
