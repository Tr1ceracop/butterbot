package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// AgentLauncher starts the coding agent.
type AgentLauncher interface {
	// Launch runs the agent in workspaceRoot, where it keeps its sessions;
	// cancelling ctx interrupts it.
	Launch(ctx context.Context, workspaceRoot string, launch domain.AgentLaunch) (AgentSession, error)
}

// AgentSession is a running agent that takes one message at a time.
type AgentSession interface {
	// Events ends with domain.AgentExited and is then closed.
	Events() <-chan domain.AgentEvent
	Send(ctx context.Context, text string) error
	// Interrupt stops the current turn; the session stays usable.
	Interrupt(ctx context.Context) error
	AnswerPermission(ctx context.Context, requestID string, decision domain.PermissionDecision) error
	// Close ends the session and waits for the agent to exit.
	Close() error
}
