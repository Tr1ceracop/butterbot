package port

import "git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"

// ConversationStore persists each chat session's log. The agent keeps its
// own transcript; this log holds what only the chat knows: snapshots,
// comments and how to render the history.
type ConversationStore interface {
	// Sessions lists the logged sessions, most recently used first.
	Sessions() ([]domain.SessionSummary, error)
	// Lock claims a session for this process until release; while another
	// process holds it, Lock fails with domain.ErrSessionInUse.
	Lock(sessionID string) (release func() error, err error)
	Load(sessionID string) ([]domain.ChatEntry, error)
	Append(sessionID string, entry domain.ChatEntry) error
}
