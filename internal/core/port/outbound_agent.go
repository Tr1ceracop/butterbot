package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// AgentLauncher starts a coding agent; each agent has its own adapter,
// which turns the launch into its command line and its output into
// domain events.
type AgentLauncher interface {
	Capabilities() domain.AgentCapabilities
	// Launch runs the agent in dir; cancelling ctx stops it.
	Launch(ctx context.Context, dir string, launch domain.AgentLaunch) (AgentSession, error)
}

// AgentSession is a running agent that takes one message at a time.
type AgentSession interface {
	// Events ends with domain.AgentExited and is then closed.
	Events() <-chan domain.AgentEvent
	Send(ctx context.Context, text string) error
	// Interrupt stops the current turn; the session stays usable.
	Interrupt(ctx context.Context) error
	AnswerPermission(ctx context.Context, requestID string, decision domain.PermissionDecision) error
	// AnswerReviewTool answers a domain.ReviewToolCalled; needs the
	// ReviewTools capability.
	AnswerReviewTool(ctx context.Context, callID string, answer domain.ReviewToolAnswer) error
	// Models lists the models SetModel takes; needs the ModelChoice
	// capability.
	Models(ctx context.Context) ([]domain.AgentModel, error)
	// SetModel switches the model for the turns that follow and returns the
	// model the agent resolved it to.
	SetModel(ctx context.Context, model string) (string, error)
	// MCPServers, ReconnectMCPServer, SignInMCPServer and FinishMCPSignIn
	// need the MCPServers capability.
	MCPServers(ctx context.Context) ([]domain.MCPServer, error)
	// ReconnectMCPServer reads the server's configuration anew and
	// connects it.
	ReconnectMCPServer(ctx context.Context, name string) error
	SignInMCPServer(ctx context.Context, name string) (domain.MCPSignIn, error)
	// FinishMCPSignIn hands the agent the URL the browser was redirected
	// to, for when the redirect cannot reach the agent's local port.
	FinishMCPSignIn(ctx context.Context, name, redirectURL string) error
	// Close ends the agent's input and waits for it to exit, which may take
	// until work it runs is done.
	Close() error
	// Kill stops the agent at once, mid-turn or not; Events still ends with
	// domain.AgentExited.
	Kill() error
}
