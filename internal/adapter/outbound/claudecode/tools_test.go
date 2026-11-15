package claudecode

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestFixtureToolsGetTheirKinds(t *testing.T) {
	wantKinds := map[string]domain.ToolKind{
		"Bash":             domain.ToolCommand,
		"Edit":             domain.ToolEdit,
		"Write":            domain.ToolWrite,
		"Read":             domain.ToolRead,
		"Agent":            domain.ToolSubagent,
		"SubagentHandback": domain.ToolOther,
	}
	seen := map[string]bool{}
	for _, fixture := range []string{"turns.jsonl", "tools.jsonl", "subagents.jsonl", "permission.jsonl", "interrupt.jsonl"} {
		events, _ := decodeFixture(t, fixture)
		kindOfCall := map[string]domain.ToolKind{}
		for _, toolUse := range eventsOf[domain.ToolUse](events) {
			want, known := wantKinds[toolUse.Name]
			if !known {
				t.Errorf("%s: unexpected tool %s", fixture, toolUse.Name)
				continue
			}
			seen[toolUse.Name] = true
			if toolUse.Action.Kind != want {
				t.Errorf("%s: %s is %q, want %q", fixture, toolUse.Name, toolUse.Action.Kind, want)
			}
			kindOfCall[toolUse.ID] = toolUse.Action.Kind
		}
		for _, result := range eventsOf[domain.ToolResult](events) {
			if want, known := kindOfCall[result.ToolUseID]; known && result.Kind != want {
				t.Errorf("%s: result of %s is %q, want %q", fixture, result.ToolUseID, result.Kind, want)
			}
		}
		for _, request := range eventsOf[domain.PermissionRequested](events) {
			if request.Action.Kind != wantKinds[request.Tool] {
				t.Errorf("%s: permission for %s is %q", fixture, request.Tool, request.Action.Kind)
			}
		}
	}
	for name := range wantKinds {
		if !seen[name] {
			t.Errorf("no %s call in the fixtures", name)
		}
	}
}

func TestFixtureActionsCarryTheInput(t *testing.T) {
	events, _ := decodeFixture(t, "turns.jsonl")
	uses := eventsOf[domain.ToolUse](events)
	write, edit, bash := uses[0].Action, uses[1].Action, uses[2].Action
	if write.Path != "/box/m1/SPIKE.md" || write.Change == nil || write.Change.Content != "alpha\nbeta\n" {
		t.Errorf("write %+v", write)
	}
	if edit.Change == nil || !reflect.DeepEqual(edit.Change.Edits, []domain.TextEdit{{Old: "beta", New: "gamma"}}) {
		t.Errorf("edit %+v", edit)
	}
	if bash.Command == nil || bash.Command.Command == "" {
		t.Errorf("bash %+v", bash)
	}

	events, _ = decodeFixture(t, "subagent_edits.jsonl")
	var replaceAll []bool
	for _, toolUse := range eventsOf[domain.ToolUse](events) {
		if toolUse.Name == "Edit" {
			replaceAll = append(replaceAll, toolUse.Action.Change.Edits[0].ReplaceAll)
		}
	}
	if !reflect.DeepEqual(replaceAll, []bool{false, true}) {
		t.Errorf("replace_all %v", replaceAll)
	}

	events, _ = decodeFixture(t, "subagents.jsonl")
	for _, toolUse := range eventsOf[domain.ToolUse](events) {
		action := toolUse.Action
		switch toolUse.Name {
		case "Agent":
			if action.Subagent == nil || action.Subagent.AgentType != "Explore" || action.Subagent.Prompt == "" {
				t.Errorf("agent %+v", action.Subagent)
			}
		case "Read":
			if action.Path == "" {
				t.Errorf("read %+v", action)
			}
		}
	}
}

func TestDescribeTool(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		input map[string]any
		want  domain.ToolAction
	}{
		{"Read", map[string]any{"file_path": "/w/a.go", "offset": 10.0, "limit": 5.0},
			domain.ToolAction{Kind: domain.ToolRead, Path: "/w/a.go", Lines: &domain.LineRange{Offset: 10, Limit: 5}}},
		{"Read", map[string]any{"file_path": "/w/a.go"},
			domain.ToolAction{Kind: domain.ToolRead, Path: "/w/a.go"}},
		{"MultiEdit", map[string]any{"file_path": "/w/a.go", "edits": []any{
			map[string]any{"old_string": "one", "new_string": "1"},
			map[string]any{"old_string": "two", "new_string": "2"},
		}}, domain.ToolAction{Kind: domain.ToolEdit, Path: "/w/a.go", Change: &domain.ProposedChange{Edits: []domain.TextEdit{{Old: "one", New: "1"}, {Old: "two", New: "2"}}}}},
		{"NotebookEdit", map[string]any{"notebook_path": "/w/n.ipynb", "new_source": "x"},
			domain.ToolAction{Kind: domain.ToolEdit, Path: "/w/n.ipynb"}},
		{"Bash", map[string]any{"command": "ls", "description": "List", "cwd": "/w/api"},
			domain.ToolAction{Kind: domain.ToolCommand, Command: &domain.CommandCall{Command: "ls", Description: "List", WorkDir: "/w/api"}}},
		{"Grep", map[string]any{"pattern": "TODO", "path": "/w/api", "glob": "*.go", "output_mode": "content"},
			domain.ToolAction{Kind: domain.ToolSearch, Path: "/w/api", Search: &domain.SearchCall{Pattern: "TODO", Filters: map[string]string{"glob": "*.go", "output_mode": "content"}}}},
		{"Glob", map[string]any{"pattern": "**/*.go"},
			domain.ToolAction{Kind: domain.ToolSearch, Search: &domain.SearchCall{Pattern: "**/*.go"}}},
		{"WebFetch", map[string]any{"url": "https://example.com", "prompt": "summarise"},
			domain.ToolAction{Kind: domain.ToolFetch, Web: &domain.WebCall{URL: "https://example.com"}}},
		{"WebSearch", map[string]any{"query": "go 1.26"},
			domain.ToolAction{Kind: domain.ToolWebSearch, Web: &domain.WebCall{Query: "go 1.26"}}},
		{"Task", map[string]any{"subagent_type": "Explore", "description": "Find", "prompt": "look", "run_in_background": true},
			domain.ToolAction{Kind: domain.ToolSubagent, Subagent: &domain.SubagentCall{AgentType: "Explore", Description: "Find", Prompt: "look", Background: true}}},
		{"mcp__atlassian__getJiraIssue", map[string]any{"issueKey": "X-1"},
			domain.ToolAction{Kind: domain.ToolMCP, MCP: &domain.MCPCall{Server: "atlassian", Tool: "getJiraIssue"}}},
		{"mcp__", nil, domain.ToolAction{Kind: domain.ToolOther}},
		{"TodoWrite", map[string]any{"todos": []any{}}, domain.ToolAction{Kind: domain.ToolOther}},
	} {
		if got := DescribeTool(testCase.name, testCase.input); !reflect.DeepEqual(got, testCase.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", testCase.name, got, testCase.want)
		}
	}
}

// The subagents' edits come without a patch; replaying them on the file's
// content shows they can be located from their input alone.
func TestFixtureSubagentEditsCanBeLocated(t *testing.T) {
	for _, fixture := range []string{"subagent_edits.jsonl", "background_edits.jsonl"} {
		events, _ := decodeFixture(t, fixture)
		content := "alpha\nbeta\ngamma\ndelta\ngamma\n"
		actions := map[string]domain.ToolAction{}
		var located []string
		for _, event := range events {
			switch event := event.(type) {
			case domain.ToolUse:
				actions[event.ID] = event.Action
			case domain.ToolResult:
				action := actions[event.ToolUseID]
				if event.ParentToolUseID == "" || (action.Kind != domain.ToolEdit && action.Kind != domain.ToolWrite) {
					continue
				}
				if event.Edit != nil {
					t.Errorf("%s: %s reports a patch now; locating may be unnecessary", fixture, event.ToolUseID)
				}
				if action.Kind == domain.ToolWrite {
					written := domain.WrittenFile(action.Path, action.Change.Content)
					located = append(located, fmt.Sprintf("write %s %d lines", filepath.Base(written.Path), written.Hunks[0].NewLines))
					continue
				}
				edit := action.Change.Edits[0]
				count := 1
				if edit.ReplaceAll {
					count = -1
				}
				content = strings.Replace(content, edit.Old, edit.New, count)
				fileEdit, found := domain.LocateEdits(action.Path, content, action.Change.Edits)
				if !found {
					t.Fatalf("%s: %s not located", fixture, event.ToolUseID)
				}
				var changed []string
				for _, line := range fileEdit.Hunks[0].Lines {
					if line.Kind == domain.LineAdded {
						changed = append(changed, fmt.Sprintf("+%d %s", line.NewNo, line.Text))
					}
				}
				located = append(located, strings.Join(changed, ","))
			}
		}
		want := []string{"+2 BETA", "+3 GAMMA,+5 GAMMA", "write new.txt 2 lines"}
		if !reflect.DeepEqual(located, want) {
			t.Errorf("%s: located %q, want %q", fixture, located, want)
		}
	}
}
