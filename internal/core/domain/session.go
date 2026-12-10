package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNoSuchSession     = errors.New("no such session")
	ErrAmbiguousSession  = errors.New("several sessions match")
	ErrCannotResume      = errors.New("the agent cannot resume sessions")
	ErrNoSessionToResume = errors.New("no session to continue")
)

// SessionSummary describes a logged session, to choose one to resume.
type SessionSummary struct {
	ID       string
	LastUsed time.Time
	// FirstMessage is the user's first text, "" before one was sent.
	FirstMessage string
	Turns        int
	// InUse is set while a butterbot holds the session, this one included.
	InUse bool
	// AgentDir is where the session began; "" for logs older than that
	// record, which all began in the workspace root.
	AgentDir string
}

// StartedIn is the directory the session began in.
func (summary SessionSummary) StartedIn(root string) string {
	if summary.AgentDir == "" {
		return root
	}
	return summary.AgentDir
}

// FindSession picks the session named id, else the only one whose ID
// starts with it, e.g. the short ID the status bar shows.
func FindSession(sessions []SessionSummary, id string) (SessionSummary, error) {
	if id == "" {
		return SessionSummary{}, ErrNoSuchSession
	}
	var matches []SessionSummary
	for _, summary := range sessions {
		if summary.ID == id {
			return summary, nil
		}
		if strings.HasPrefix(summary.ID, id) {
			matches = append(matches, summary)
		}
	}
	switch len(matches) {
	case 0:
		return SessionSummary{}, fmt.Errorf("%s: %w", id, ErrNoSuchSession)
	case 1:
		return matches[0], nil
	}
	return SessionSummary{}, fmt.Errorf("%s: %w", id, ErrAmbiguousSession)
}
