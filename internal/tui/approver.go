package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/nimcode/nimcode/internal/permissions"
)

// Approver bridges the permission engine (which runs inside the agent
// goroutine) to the Bubble Tea event loop.
type Approver struct {
	requests  chan permissions.Request
	decisions chan permissions.Choice
}

// NewApprover creates the bridge. The channel is buffered so a request is
// never lost between UI ticks.
func NewApprover() *Approver {
	return &Approver{
		requests:  make(chan permissions.Request),
		decisions: make(chan permissions.Choice),
	}
}

// Approve implements permissions.Approver. It blocks until the user decides or
// the context is cancelled.
func (a *Approver) Approve(ctx context.Context, req permissions.Request) (permissions.Choice, error) {
	select {
	case a.requests <- req:
	case <-ctx.Done():
		return permissions.ChoiceDeny, ctx.Err()
	}
	select {
	case c := <-a.decisions:
		return c, nil
	case <-ctx.Done():
		return permissions.ChoiceDeny, ctx.Err()
	}
}

func (a *Approver) wait() tea.Cmd {
	return func() tea.Msg {
		req, ok := <-a.requests
		if !ok {
			return approvalClosedMsg{}
		}
		return approvalMsg{req: req}
	}
}

func (a *Approver) decide(c permissions.Choice) {
	a.decisions <- c
}

type approvalMsg struct{ req permissions.Request }

type approvalClosedMsg struct{}
