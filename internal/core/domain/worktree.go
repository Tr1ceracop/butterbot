package domain

// SubagentWorktrees follows, from a chat's entries, the worktree each
// subagent with a worktree of its own works in, by the call that started it.
type SubagentWorktrees struct {
	byCall map[string]AgentWorktree
}

func NewSubagentWorktrees(entries []ChatEntry) *SubagentWorktrees {
	worktrees := &SubagentWorktrees{byCall: map[string]AgentWorktree{}}
	for _, entry := range entries {
		worktrees.Add(entry)
	}
	return worktrees
}

// Add takes the worktree a subagent is known to start in, and the one its
// finished run reports, which wins.
func (worktrees *SubagentWorktrees) Add(entry ChatEntry) {
	switch entry := entry.(type) {
	case SubagentIdentified:
		if entry.Worktree != nil {
			worktrees.byCall[entry.ToolUseID] = *entry.Worktree
		}
	case ToolFinished:
		if entry.Subagent != nil && entry.Subagent.Worktree != nil {
			worktrees.byCall[entry.ToolUseID] = *entry.Subagent.Worktree
		}
	}
}

// Of is the worktree of the subagent toolUseID started; false for a
// subagent working in the workspace.
func (worktrees *SubagentWorktrees) Of(toolUseID string) (AgentWorktree, bool) {
	worktree, known := worktrees.byCall[toolUseID]
	return worktree, known
}
