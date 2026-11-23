package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// scriptedAgent runs work on every message, as if it had made the edits, and
// ends the turn. With unbuffered events, the work runs only after the chat
// handled TurnBegan and so took the turn's Before snapshot.
type scriptedAgent struct {
	work      func()
	events    chan domain.AgentEvent
	closeOnce sync.Once
}

func (agent *scriptedAgent) Launch(context.Context, string, domain.AgentLaunch) (port.AgentSession, error) {
	return agent, nil
}

func (agent *scriptedAgent) Capabilities() domain.AgentCapabilities {
	return domain.AgentCapabilities{Resume: true, PermissionPrompts: true, Interrupt: true}
}

func (agent *scriptedAgent) Events() <-chan domain.AgentEvent { return agent.events }

func (agent *scriptedAgent) Send(context.Context, string) error {
	go func() {
		agent.events <- domain.TurnBegan{}
		agent.events <- domain.MessageTaken{}
		agent.work()
		agent.events <- domain.TurnEnded{Status: domain.TurnSucceeded}
	}()
	return nil
}

func (agent *scriptedAgent) Interrupt(context.Context) error { return nil }

func (agent *scriptedAgent) AnswerPermission(context.Context, string, domain.PermissionDecision) error {
	return nil
}

func (agent *scriptedAgent) Models(context.Context) ([]domain.AgentModel, error) { return nil, nil }

func (agent *scriptedAgent) SetModel(context.Context, string) (string, error) { return "", nil }
func (agent *scriptedAgent) MCPServers(context.Context) ([]domain.MCPServer, error) {
	return nil, nil
}
func (agent *scriptedAgent) ReconnectMCPServer(context.Context, string) error { return nil }
func (agent *scriptedAgent) SignInMCPServer(context.Context, string) (domain.MCPSignIn, error) {
	return domain.MCPSignIn{}, nil
}
func (agent *scriptedAgent) FinishMCPSignIn(context.Context, string, string) error { return nil }

func (agent *scriptedAgent) Close() error {
	agent.closeOnce.Do(func() { close(agent.events) })
	return nil
}

func (agent *scriptedAgent) Kill() error { return agent.Close() }

func TestChatRendersTurnAndBranchDiffs(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	root := resolvedTempDir(t)
	newRepo(t, root, map[string]string{"keep.txt": "1\n\n3\n4\n"})
	writeFiles(t, root, map[string]string{"early.txt": "before the chat\n"})
	// Would print the blank context line as "" instead of " " and break parsing.
	setHostGitConfig(t, "diff.suppressBlankEmpty", "true")

	agent := &scriptedAgent{
		work:   func() { writeFiles(t, root, map[string]string{"keep.txt": "1\n\n3\nvier\n"}) },
		events: make(chan domain.AgentEvent),
	}
	chat, err := newChat(layoutAt(t, root), agent).Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	repoName := filepath.Base(root)
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	awaitTurnRecorded(t, chat)

	turnFiles := assertRenderedMatchesDiff(t, chat, port.DiffScope{Kind: port.ScopeTurn, Turn: 1})
	if got := diffSummary(turnFiles); !reflect.DeepEqual(got, []string{"keep.txt -4,+vier"}) {
		t.Errorf("turn diff %v", got)
	}
	branchFiles := assertRenderedMatchesDiff(t, chat, port.DiffScope{})
	if got := diffSummary(branchFiles); !reflect.DeepEqual(got, []string{"early.txt +before the chat", "keep.txt -4,+vier"}) {
		t.Errorf("branch diff %v", got)
	}

	oneFile, err := chat.RenderDiff(ctx, port.DiffScope{}, port.DiffTarget{Repo: repoName, Path: "early.txt"})
	if err != nil || len(oneFile) != 1 || len(oneFile[0].Files) != 1 || oneFile[0].Files[0].Path() != "early.txt" {
		t.Errorf("one file %+v, %v", oneFile, err)
	}

	command, err := chat.HostDiffView(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 1}, port.DiffTarget{Repo: repoName}, false)
	if err != nil {
		t.Fatal(err)
	}
	hostDiff := exec.Command(command.Argv[0], command.Argv[1:]...)
	hostDiff.Dir = command.Dir
	hostDiff.Env = append(append(os.Environ(), command.Env...), "GIT_PAGER=cat")
	output, err := hostDiff.Output()
	if err != nil || !strings.Contains(string(output), "+vier") || strings.Contains(string(output), "early.txt") {
		t.Errorf("host view %v:\n%s", err, output)
	}

	preview, err := chat.RenderChange(ctx, domain.FileChange{Path: "keep.txt", Before: "1\n", After: "2\n"})
	if err != nil || len(preview.Files) != 1 || preview.Files[0].Path() != "keep.txt" {
		t.Errorf("preview %+v, %v", preview, err)
	}
}

func awaitTurnRecorded(t *testing.T, chat port.ChatSession) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case update := <-chat.Updates():
			switch update := update.(type) {
			case domain.EntryAdded:
				if _, recorded := update.Entry.(domain.TurnRecorded); recorded {
					return
				}
			case domain.ChatWarning:
				t.Errorf("warning: %s", update.Text)
			}
		case <-timeout:
			t.Fatal("no turn recorded")
		}
	}
}

func assertRenderedMatchesDiff(t *testing.T, chat port.ChatSession, scope port.DiffScope) []domain.FileDiff {
	t.Helper()
	ctx := context.Background()
	files, err := chat.Diff(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := chat.RenderDiff(ctx, scope, port.DiffTarget{})
	if err != nil {
		t.Fatal(err)
	}
	var renderedFiles []domain.FileDiff
	for _, repoDiff := range rendered {
		renderedFiles = append(renderedFiles, repoDiff.Files...)
		if repoDiff.Coloring != domain.DiffColoredByGit {
			t.Errorf("scope %+v coloured %v: %s", scope, repoDiff.Coloring, repoDiff.Fallback)
		}
	}
	if !reflect.DeepEqual(renderedFiles, files) {
		t.Errorf("scope %+v rendered files\n%+v\ndiff\n%+v", scope, renderedFiles, files)
	}
	return files
}

func TestChatSnapshotsEveryRepoOfAMultiRepoWorkspace(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	root := resolvedTempDir(t)
	newRepo(t, filepath.Join(root, "api"), map[string]string{"api.txt": "a\n"})
	newRepo(t, filepath.Join(root, "web"), map[string]string{"web.txt": "w\n"})
	writeFiles(t, root, map[string]string{"notes/readme.txt": "not a repo\n"})

	agent := &scriptedAgent{
		work: func() {
			writeFiles(t, root, map[string]string{"api/api.txt": "b\n", "web/new.txt": "n\n"})
		},
		events: make(chan domain.AgentEvent),
	}
	var warnings strings.Builder
	chat, err := newChat(layoutAt(t, root), agent).Open(ctx, port.ChatOptions{Warnings: &warnings})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	if warnings.Len() != 0 {
		t.Errorf("warnings %q", warnings.String())
	}
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	awaitTurnRecorded(t, chat)
	turns := chat.Turns()
	if len(turns) != 1 || len(turns[0].Before) != 2 {
		t.Fatalf("turns %+v", turns)
	}
	files, err := chat.Diff(ctx, port.DiffScope{Kind: port.ScopeTurn, Turn: 1})
	if err != nil {
		t.Fatal(err)
	}
	var repoFiles []string
	for _, file := range files {
		repoFiles = append(repoFiles, file.Repo+"/"+file.Path())
	}
	if !reflect.DeepEqual(repoFiles, []string{"api/api.txt", "web/new.txt"}) {
		t.Errorf("turn files %v", repoFiles)
	}
}

func TestChatWarnsAboutAWorkspaceWithoutRepos(t *testing.T) {
	isolateGitConfig(t)
	root := resolvedTempDir(t)
	agent := &scriptedAgent{work: func() {}, events: make(chan domain.AgentEvent, 8)}
	var warnings strings.Builder
	chat, err := newChat(layoutAt(t, root), agent).Open(context.Background(), port.ChatOptions{Warnings: &warnings})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	if !strings.Contains(warnings.String(), "no git repo") {
		t.Errorf("warnings %q", warnings.String())
	}
}

func TestChatDiffsToolCallsAndAgentsApart(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	root := resolvedTempDir(t)
	newRepo(t, root, map[string]string{"main.txt": "1\n2\n3\n4\n5\n6\n"})
	agent := &scriptedAgent{events: make(chan domain.AgentEvent)}
	// The pump takes events one at a time: once the next one is taken, the
	// snapshot of the previous one is done.
	settle := func() { agent.events <- domain.TextDelta{} }
	call := func(toolUseID, parent string, kind domain.ToolKind, work func()) {
		agent.events <- domain.ToolUse{ID: toolUseID, ParentToolUseID: parent, Action: domain.ToolAction{Kind: kind}}
		settle()
		work()
		agent.events <- domain.ToolResult{ToolUseID: toolUseID, ParentToolUseID: parent}
		settle()
	}
	// Claude may run a call before it reports it.
	ranBeforeReported := func(toolUseID string, work func()) {
		work()
		agent.events <- domain.ToolUse{ID: toolUseID, Action: domain.ToolAction{Kind: domain.ToolWrite}}
		agent.events <- domain.ToolResult{ToolUseID: toolUseID}
		settle()
	}
	agent.work = func() {
		ranBeforeReported("write1", func() { writeFiles(t, root, map[string]string{"new.txt": "fresh\n"}) })
		call("edit1", "", domain.ToolEdit, func() { writeFiles(t, root, map[string]string{"main.txt": "one\n2\n3\n4\n5\n6\n"}) })
		agent.events <- domain.ToolUse{ID: "agent1", Action: domain.ToolAction{Kind: domain.ToolSubagent}}
		settle()
		call("sub1", "agent1", domain.ToolCommand, func() { writeFiles(t, root, map[string]string{"sub.txt": "by the subagent\n"}) })
		agent.events <- domain.ToolResult{ToolUseID: "agent1"}
		call("edit2", "", domain.ToolEdit, func() { writeFiles(t, root, map[string]string{"main.txt": "one\n2\n3\n4\n5\nsix\n"}) })
	}
	chat, err := newChat(layoutAt(t, root), agent).Open(ctx, port.ChatOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer chat.Close()
	if err := chat.Send(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	awaitTurnRecorded(t, chat)
	writeFiles(t, root, map[string]string{"later.txt": "by hand\n"})

	for _, check := range []struct {
		scope port.DiffScope
		want  []string
	}{
		{port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: "write1"}, []string{"new.txt +fresh"}},
		{port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: "edit1"}, []string{"main.txt -1,+one"}},
		{port.DiffScope{Kind: port.ScopeToolCall, ToolUseID: "agent1"}, []string{"sub.txt +by the subagent"}},
		{port.DiffScope{Kind: port.ScopeAgent}, []string{"main.txt -1,+one,-6,+six", "new.txt +fresh"}},
		{port.DiffScope{Kind: port.ScopeAgent, Agent: "agent1"}, []string{"sub.txt +by the subagent"}},
		{port.DiffScope{Kind: port.ScopeTurn, Turn: 1}, []string{"later.txt +by hand", "main.txt -1,+one,-6,+six", "new.txt +fresh", "sub.txt +by the subagent"}},
	} {
		files := assertRenderedMatchesDiff(t, chat, check.scope)
		if got := diffSummary(files); !reflect.DeepEqual(got, check.want) {
			t.Errorf("%+v: %v, want %v", check.scope, got, check.want)
		}
	}
}
