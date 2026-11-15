package domain

import "time"

// ContextUsage is how much of an agent's context window its latest request
// filled. WindowTokens is 0 while the agent has not reported its window.
type ContextUsage struct {
	UsedTokens   int
	WindowTokens int
}

func (usage ContextUsage) WindowKnown() bool {
	return usage.WindowTokens > 0
}

// Percent is the share of the window used, 0 for an unknown window.
func (usage ContextUsage) Percent() int {
	if !usage.WindowKnown() {
		return 0
	}
	return usage.UsedTokens * 100 / usage.WindowTokens
}

// RateLimit is how much of the account's allowance for a rolling window
// is used; Utilization runs from 0 to 1.
type RateLimit struct {
	Window      time.Duration
	Utilization float64
	ResetsAt    time.Time
}

// ContextUsed reports how full an agent's context is after a request; an
// empty ParentToolUseID is the main agent.
type ContextUsed struct {
	ParentToolUseID string
	Usage           ContextUsage
}

// RateLimitsReported carries the account's rate limits after a change.
type RateLimitsReported struct {
	Limits []RateLimit
}

// ContextChanged reports an agent's context usage; Agent is the subagent's
// call, empty for the main agent.
type ContextChanged struct {
	Agent string
	Usage ContextUsage
}

type RateLimitsChanged struct {
	Limits []RateLimit
}

func (ContextUsed) agentEvent()        {}
func (RateLimitsReported) agentEvent() {}

func (ContextChanged) chatUpdate()    {}
func (RateLimitsChanged) chatUpdate() {}
