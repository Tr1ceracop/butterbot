package app

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// The subagent works in a worktree below the repo, as Claude Code makes
// one: it commits one change and leaves another uncommitted, while the main
// agent edits the workspace.
func TestChatDiffsASubagentsWorktreeApartFromTheWorkspace(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	root := resolvedTempDir(t)
	newRepo(t, root, map[string]string{"notes.txt": "alpha\nbeta\n", "main.txt": "main\n"})
	worktreePath := filepath.Join(root, ".claude", "worktrees", "agent-a1")
	worktree := &domain.AgentWorktree{Path: worktreePath, Branch: "worktree-agent-a1"}

	agent := &scriptedAgent{events: make(chan domain.AgentEvent)}
	agent.work = func() {
		agent.events <- domain.ToolUse{ID: "agent1", Name: "Agent", Action: domain.ToolAction{Kind: domain.ToolSubagent, Subagent: &domain.SubagentCall{OwnWorktree: true}}}
		gitCommand(t, root, "worktree", "add", "-q", "-b", worktree.Branch, worktreePath)
		agent.events <- domain.SubagentStarted{ToolUseID: "agent1", AgentID: "a1", Worktree: worktree}
		writeFiles(t, worktreePath, map[string]string{"notes.txt": "alpha\nBETA\n"})
		gitCommand(t, worktreePath, "commit", "-q", "-am", "subagent")
		writeFiles(t, worktreePath, map[string]string{"new.txt": "from the worktree\n"})
		writeFiles(t, root, map[string]string{"main.txt": "main, edited\n"})
	}
	chat, err := newChat(layoutAt(t, root), agent).Open(ctx, port.ChatOptions{New: true})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	awaitTurnRecorded(t, chat)

	turnFiles := assertRenderedMatchesDiff(t, chat, port.DiffScope{Kind: port.ScopeTurn, Turn: 1})
	if got := diffSummary(turnFiles); !slices.Equal(got, []string{"main.txt -main,+main, edited"}) {
		t.Errorf("turn diff %v; want only the main agent's edit", got)
	}
	worktreeScope := port.DiffScope{Kind: port.ScopeWorktree, Agent: "agent1"}
	worktreeFiles := assertRenderedMatchesDiff(t, chat, worktreeScope)
	if got := diffSummary(worktreeFiles); !slices.Equal(got, []string{"new.txt +from the worktree", "notes.txt -beta,+BETA"}) {
		t.Errorf("worktree diff %v; want its commit and its uncommitted file", got)
	}

	gitCommand(t, root, "worktree", "remove", "--force", worktreePath)
	if _, err := chat.Diff(ctx, worktreeScope); !errors.Is(err, domain.ErrNoWorktree) {
		t.Errorf("removed worktree: %v", err)
	}
}
