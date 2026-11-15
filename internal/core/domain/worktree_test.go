package domain

import "testing"

func TestSubagentWorktreesPreferTheReportedOne(t *testing.T) {
	derived := AgentWorktree{Path: "/work/.claude/worktrees/agent-a1", Branch: "worktree-agent-a1"}
	reported := AgentWorktree{Path: "/work/elsewhere", Branch: "worktree-agent-a1"}
	worktrees := NewSubagentWorktrees([]ChatEntry{
		SubagentIdentified{ToolUseID: "call1", AgentID: "a1", Worktree: &derived},
		SubagentIdentified{ToolUseID: "call2", AgentID: "a2"},
	})
	if worktree, known := worktrees.Of("call1"); !known || worktree != derived {
		t.Errorf("derived: %+v, %v", worktree, known)
	}
	if _, known := worktrees.Of("call2"); known {
		t.Error("subagent in the workspace has a worktree")
	}
	worktrees.Add(ToolFinished{ToolUseID: "call1", Subagent: &SubagentRun{Status: "completed", Worktree: &reported}})
	worktrees.Add(ToolFinished{ToolUseID: "call1", Subagent: &SubagentRun{Status: "completed"}})
	if worktree, _ := worktrees.Of("call1"); worktree != reported {
		t.Errorf("reported: %+v", worktree)
	}
}
