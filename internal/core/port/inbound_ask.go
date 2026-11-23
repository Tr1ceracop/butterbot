package port

import (
	"context"
	"io"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type AskRequest struct {
	// Dir is where the agent runs.
	Dir    string
	Prompt string
	// ReadOnly limits the agent to tools that read Dir.
	ReadOnly bool
	// Yolo runs every tool without asking; otherwise every permission
	// request is denied, as nobody is there to answer it.
	Yolo bool
	Cost domain.Cost
	// AgentArgs go to the agent's command line.
	AgentArgs []string
	// Warnings receives what the agent writes to stderr; nil drops it.
	Warnings io.Writer
}

// Ask runs the agent on a single prompt without a chat or saved session.
type Ask interface {
	// Ask returns the agent's final reply.
	Ask(ctx context.Context, request AskRequest) (string, error)
}
