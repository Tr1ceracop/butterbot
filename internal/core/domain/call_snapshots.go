package domain

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var (
	ErrNoSuchToolCall = errors.New("no snapshots of such a tool call")
	ErrNoAgentChanges = errors.New("the agent changed no files")
	// ErrNoWorktree reports a subagent's worktree that is gone: merged,
	// removed, or never made.
	ErrNoWorktree = errors.New("the subagent's worktree is gone")
)

// StepsConflictError reports an agent's changes that cannot be told apart
// from another agent's, as both changed the same lines.
type StepsConflictError struct {
	Repo  string
	Paths []string
}

func (conflict *StepsConflictError) Error() string {
	return fmt.Sprintf("%s: the agent's changes conflict with other changes in %s", conflict.Repo, strings.Join(conflict.Paths, ", "))
}

// ChangesFiles tells whether a tool of the kind may change the worktree.
func (kind ToolKind) ChangesFiles() bool {
	switch kind {
	case ToolRead, ToolSearch, ToolFetch, ToolWebSearch, ToolQuestion:
		return false
	}
	return true
}

// RangesBetween covers the repos snapshotted in both sets.
func RangesBetween(from, to SnapshotSet) []DiffRange {
	var diffRanges []DiffRange
	for _, repo := range slices.Sorted(maps.Keys(to)) {
		fromCommit, recorded := from[repo]
		if !recorded {
			continue
		}
		diffRanges = append(diffRanges, DiffRange{Repo: repo, From: fromCommit, To: to[repo]})
	}
	return diffRanges
}

// CallSnapshots brackets a tool call with the worktrees before and after it.
type CallSnapshots struct {
	ToolUseID string
	// Agent is the subagent call the call was made by, empty for the main agent.
	Agent  string
	Kind   ToolKind
	Before SnapshotSet
	// After is nil while the call runs.
	After SnapshotSet
	// start and end order the calls' starts and ends; end is 0 while running.
	start, end int
}

func (call CallSnapshots) Finished() bool { return call.end > 0 }

// Changed tells whether a finished call left some repo different.
func (call CallSnapshots) Changed() bool {
	for _, diffRange := range RangesBetween(call.Before, call.After) {
		if diffRange.From != diffRange.To {
			return true
		}
	}
	return false
}

// ToolSnapshots collects the snapshots of a session's tool calls from its log.
type ToolSnapshots struct {
	calls   map[string]CallSnapshots
	parents map[string]string
	clock   int
}

func NewToolSnapshots(entries []ChatEntry) *ToolSnapshots {
	snapshots := &ToolSnapshots{calls: map[string]CallSnapshots{}, parents: map[string]string{}}
	for _, entry := range entries {
		snapshots.Add(entry)
	}
	return snapshots
}

func (snapshots *ToolSnapshots) Add(entry ChatEntry) {
	switch entry := entry.(type) {
	case ToolCalled:
		snapshots.parents[entry.ID] = entry.ParentToolUseID
		if entry.Before == nil {
			return
		}
		snapshots.clock++
		snapshots.calls[entry.ID] = CallSnapshots{
			ToolUseID: entry.ID, Agent: entry.ParentToolUseID, Kind: entry.Action.Kind,
			Before: entry.Before, start: snapshots.clock,
		}
	case ToolFinished:
		call, known := snapshots.calls[entry.ToolUseID]
		if !known || call.Finished() {
			return
		}
		snapshots.clock++
		call.After = entry.After
		if call.After == nil {
			call.After = SnapshotSet{}
		}
		call.end = snapshots.clock
		snapshots.calls[entry.ToolUseID] = call
	}
}

func (snapshots *ToolSnapshots) Call(toolUseID string) (CallSnapshots, bool) {
	call, known := snapshots.calls[toolUseID]
	return call, known
}

// Overlaps lists the calls that ran at the same time as toolUseID and may
// have changed files then, in the order they started. A subagent call and
// the calls made inside it do not count: they are one piece of work.
func (snapshots *ToolSnapshots) Overlaps(toolUseID string) []string {
	call, known := snapshots.calls[toolUseID]
	if !known {
		return nil
	}
	var overlapping []CallSnapshots
	for _, other := range snapshots.calls {
		if other.ToolUseID == toolUseID || !concurrent(call, other) {
			continue
		}
		if other.Finished() && !other.Changed() {
			continue
		}
		if snapshots.within(call.ToolUseID, other.ToolUseID) || snapshots.within(other.ToolUseID, call.ToolUseID) {
			continue
		}
		overlapping = append(overlapping, other)
	}
	slices.SortFunc(overlapping, func(first, second CallSnapshots) int { return first.start - second.start })
	var toolUseIDs []string
	for _, other := range overlapping {
		toolUseIDs = append(toolUseIDs, other.ToolUseID)
	}
	return toolUseIDs
}

func concurrent(first, second CallSnapshots) bool {
	return startsBeforeEnd(first, second) && startsBeforeEnd(second, first)
}

func startsBeforeEnd(first, second CallSnapshots) bool {
	return !second.Finished() || first.start < second.end
}

// within tells whether toolUseID was made inside the subagent call outer,
// directly or by a subagent of it.
func (snapshots *ToolSnapshots) within(toolUseID, outer string) bool {
	for seen := 0; seen <= len(snapshots.parents); seen++ {
		parent := snapshots.parents[toolUseID]
		if parent == "" {
			return false
		}
		if parent == outer {
			return true
		}
		toolUseID = parent
	}
	return false
}

// AgentSteps are the finished calls of the agent that changed files, in
// the order they started; a subagent's calls belong to the subagent.
func (snapshots *ToolSnapshots) AgentSteps(agent string) []CallSnapshots {
	var steps []CallSnapshots
	for _, call := range snapshots.calls {
		if call.Agent == agent && call.Kind != ToolSubagent && call.Changed() {
			steps = append(steps, call)
		}
	}
	slices.SortFunc(steps, func(first, second CallSnapshots) int { return first.start - second.start })
	return steps
}

// Agents lists the agents with steps, the main agent ("") first, then
// subagents in the order of their first step.
func (snapshots *ToolSnapshots) Agents() []string {
	firstStep := map[string]int{}
	for _, call := range snapshots.calls {
		if call.Kind == ToolSubagent || !call.Changed() {
			continue
		}
		if first, seen := firstStep[call.Agent]; !seen || call.start < first {
			firstStep[call.Agent] = call.start
		}
	}
	agents := slices.Collect(maps.Keys(firstStep))
	slices.SortFunc(agents, func(first, second string) int {
		switch {
		case first == "":
			return -1
		case second == "":
			return 1
		}
		return firstStep[first] - firstStep[second]
	})
	return agents
}
