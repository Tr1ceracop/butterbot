// Package ask holds the use case of a single prompt to the agent, answered
// without anybody watching.
package ask

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

const deniedReason = "nobody is there to approve tool calls; do without this one"

var ErrNoReply = errors.New("the agent exited without finishing its reply")

type Service struct {
	launcher port.AgentLauncher
}

var _ port.Ask = (*Service)(nil)

func New(launcher port.AgentLauncher) *Service {
	return &Service{launcher: launcher}
}

func (service *Service) Ask(ctx context.Context, request port.AskRequest) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	session, err := service.launcher.Launch(ctx, request.Dir, domain.AgentLaunch{
		SkipPermissions: request.Yolo,
		ReadOnly:        request.ReadOnly,
		Cost:            request.Cost,
		ExtraArgs:       request.AgentArgs,
	})
	if err != nil {
		return "", err
	}
	if err := session.Send(ctx, request.Prompt); err != nil {
		_ = session.Kill()
		return "", err
	}
	reply, err := awaitReply(ctx, session, request.Warnings)
	if err != nil {
		_ = session.Kill()
		drain(session.Events())
		return "", err
	}
	if err := session.Close(); err != nil {
		return "", err
	}
	return reply, nil
}

func awaitReply(ctx context.Context, session port.AgentSession, warnings io.Writer) (string, error) {
	var lastText string
	for event := range session.Events() {
		switch event := event.(type) {
		case domain.AgentText:
			if event.ParentToolUseID == "" {
				lastText = event.Text
			}
		case domain.PermissionRequested:
			decision := domain.PermissionDecision{Reason: deniedReason}
			if err := session.AnswerPermission(ctx, event.RequestID, decision); err != nil {
				return "", err
			}
		case domain.AgentWarning:
			if warnings != nil {
				_, _ = fmt.Fprintln(warnings, event.Text)
			}
		case domain.TurnEnded:
			if event.Status != domain.TurnSucceeded {
				return "", fmt.Errorf("the agent's turn failed: %s", event.Result)
			}
			if result := strings.TrimSpace(event.Result); result != "" {
				return result, nil
			}
			return strings.TrimSpace(lastText), nil
		case domain.AgentExited:
			if event.Err != nil {
				return "", fmt.Errorf("%w: %w", ErrNoReply, event.Err)
			}
			return "", ErrNoReply
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", ErrNoReply
}

func drain(events <-chan domain.AgentEvent) {
	for range events {
	}
}
