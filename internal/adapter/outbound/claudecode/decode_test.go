package claudecode

import (
	"bufio"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// decodeFixture runs a recorded stdout through one decoder. The fixtures
// come from Claude Code 2.1.318 in a sandbox, scrubbed.
func decodeFixture(t *testing.T, name string) ([]domain.AgentEvent, []any) {
	t.Helper()
	file, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var decoder decoder
	var events []domain.AgentEvent
	var replies []any
	scanner := bufio.NewScanner(file)
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		lineEvents, reply, err := decoder.decode(scanner.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, lineEvents...)
		if reply != nil {
			replies = append(replies, reply)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return events, replies
}

func eventsOf[T domain.AgentEvent](events []domain.AgentEvent) []T {
	var matching []T
	for _, event := range events {
		if typed, ok := event.(T); ok {
			matching = append(matching, typed)
		}
	}
	return matching
}

func TestDecodeTwoTurnsWithTools(t *testing.T) {
	events, replies := decodeFixture(t, "turns.jsonl")

	sessions := eventsOf[domain.SessionStarted](events)
	if len(sessions) != 1 || sessions[0].SessionID != "23f19692-c2ab-4b71-a568-3c1580a24cec" || sessions[0].Model != "haiku-5-5" {
		t.Errorf("sessions %+v", sessions)
	}
	var toolNames []string
	for _, toolUse := range eventsOf[domain.ToolUse](events) {
		toolNames = append(toolNames, toolUse.Name)
	}
	if strings.Join(toolNames, ",") != "Write,Edit,Bash" {
		t.Errorf("tools %v", toolNames)
	}
	edit := eventsOf[domain.ToolUse](events)[1]
	if edit.Input["old_string"] != "beta" || edit.Input["new_string"] != "gamma" {
		t.Errorf("edit input %v", edit.Input)
	}
	results := eventsOf[domain.ToolResult](events)
	if len(results) != 3 || results[2].ToolUseID != eventsOf[domain.ToolUse](events)[2].ID || results[2].IsError {
		t.Errorf("results %+v", results)
	}
	if !strings.HasPrefix(results[2].Text, "2 ") {
		t.Errorf("bash result %q", results[2].Text)
	}

	var streamed strings.Builder
	for _, delta := range eventsOf[domain.TextDelta](events) {
		streamed.WriteString(delta.Text)
	}
	var complete strings.Builder
	for _, text := range eventsOf[domain.AgentText](events) {
		complete.WriteString(text.Text)
	}
	if streamed.String() == "" || streamed.String() != complete.String() {
		t.Errorf("deltas %q do not add up to the texts %q", streamed.String(), complete.String())
	}

	turns := eventsOf[domain.TurnEnded](events)
	if len(turns) != 2 || turns[0].Status != domain.TurnSucceeded || turns[1].Status != domain.TurnSucceeded {
		t.Errorf("turns %+v", turns)
	}
	if !closeTo(turns[0].CostUSD, 0.00497245) || !closeTo(turns[1].CostUSD, 0.00073043) {
		t.Errorf("turn costs %v, %v", turns[0].CostUSD, turns[1].CostUSD)
	}
	if turns[1].Duration <= 0 {
		t.Errorf("turn without duration: %+v", turns[1])
	}
	if len(replies) != 0 {
		t.Errorf("unexpected replies %v", replies)
	}
}

func TestDecodeInterruptedTurn(t *testing.T) {
	events, _ := decodeFixture(t, "interrupt.jsonl")

	turns := eventsOf[domain.TurnEnded](events)
	if len(turns) != 2 || turns[0].Status != domain.TurnFailed || turns[1].Status != domain.TurnSucceeded {
		t.Errorf("turns %+v", turns)
	}
	results := eventsOf[domain.ToolResult](events)
	if len(results) != 1 || !results[0].IsError || results[0].NotRun != domain.NotRunInterrupted {
		t.Errorf("interrupted tool result %+v", results)
	}
	if len(eventsOf[domain.AgentThinking](events)) != 1 {
		t.Error("thinking block missing")
	}
}

func TestDecodePermissionRequests(t *testing.T) {
	events, replies := decodeFixture(t, "permission.jsonl")

	requests := eventsOf[domain.PermissionRequested](events)
	if len(requests) != 2 {
		t.Fatalf("requests %+v", requests)
	}
	first := requests[0]
	if first.Tool != "Bash" || first.Input["command"] != "echo one > /tmp/perm-a.txt" || first.RequestID == "" || first.ToolUseID == "" {
		t.Errorf("request %+v", first)
	}
	if len(replies) != 0 {
		t.Errorf("permission requests must wait for an answer, got replies %v", replies)
	}
}

func TestDecodeAnswersUnknownControlRequests(t *testing.T) {
	var decoder decoder
	events, reply, err := decoder.decode([]byte(`{"type":"control_request","request_id":"r1","request":{"subtype":"mcp_message","server_name":"x"}}`))
	if err != nil || len(events) != 0 {
		t.Fatalf("events %v, err %v", events, err)
	}
	response, ok := reply.(controlResponse)
	if !ok || response.Response["subtype"] != "error" || response.Response["request_id"] != "r1" {
		t.Errorf("reply %+v", reply)
	}
}

func TestDecodeToolResultBlocksAndSubagents(t *testing.T) {
	var decoder decoder
	events, _, err := decoder.decode([]byte(`{"type":"user","parent_tool_use_id":"task1","message":{"content":[` +
		`{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"a"},{"type":"image"},{"type":"text","text":"b"}]}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("events %v", events)
	}
	if result := events[0].(domain.ToolResult); result.Text != "a\nb" || result.ParentToolUseID != "task1" {
		t.Errorf("result %+v", result)
	}
}

func TestDecodeStructuredToolResults(t *testing.T) {
	events, _ := decodeFixture(t, "turns.jsonl")
	results := eventsOf[domain.ToolResult](events)
	if len(results) != 3 {
		t.Fatalf("results %+v", results)
	}
	write, edit, bash := results[0], results[1], results[2]
	wantWrite := &domain.FileEdit{Path: "/box/m1/SPIKE.md", Created: true, Hunks: []domain.Hunk{{
		NewStart: 1, NewLines: 2,
		Lines: []domain.DiffLine{{Kind: domain.LineAdded, NewNo: 1, Text: "alpha"}, {Kind: domain.LineAdded, NewNo: 2, Text: "beta"}},
	}}}
	if !reflect.DeepEqual(write.Edit, wantWrite) || write.Command != nil {
		t.Errorf("write %+v", write.Edit)
	}
	wantEdit := &domain.FileEdit{Path: "/box/m1/SPIKE.md", Hunks: []domain.Hunk{{
		OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 2,
		Lines: []domain.DiffLine{
			{Kind: domain.LineContext, OldNo: 1, NewNo: 1, Text: "alpha"},
			{Kind: domain.LineRemoved, OldNo: 2, Text: "beta"},
			{Kind: domain.LineAdded, NewNo: 2, Text: "gamma"},
		},
	}}}
	if !reflect.DeepEqual(edit.Edit, wantEdit) {
		t.Errorf("edit %+v", edit.Edit)
	}
	if bash.Command == nil || *bash.Command != (domain.CommandOutput{Stdout: "2 /box/m1/SPIKE.md"}) || bash.Edit != nil {
		t.Errorf("bash %+v", bash.Command)
	}
}

// tools.jsonl: a failing command, a Write creating and one overwriting a
// file, two Edits and a command that succeeds.
func TestDecodeFailedCommandAndOverwrite(t *testing.T) {
	events, _ := decodeFixture(t, "tools.jsonl")
	results := eventsOf[domain.ToolResult](events)
	if len(results) != 6 {
		t.Fatalf("results %+v", results)
	}
	failed := results[0]
	if !failed.IsError || failed.Command == nil || failed.Command.ExitCode != 3 || failed.Text != "out\nerr" {
		t.Errorf("failed command %+v, bash %+v", failed, failed.Command)
	}
	overwrite := results[2].Edit
	if overwrite == nil || overwrite.Created || len(overwrite.Hunks) != 1 || len(overwrite.Hunks[0].Lines) != 3 || overwrite.Hunks[0].Lines[2].Text != "three" {
		t.Errorf("overwrite %+v", overwrite)
	}
	if succeeded := results[5]; succeeded.Command == nil || succeeded.Command.Stdout != "done" || succeeded.Command.ExitCode != 0 {
		t.Errorf("command %+v", succeeded.Command)
	}
}

func TestDecodeDeniedResults(t *testing.T) {
	events, _ := decodeFixture(t, "permission.jsonl")
	var denied int
	for _, result := range eventsOf[domain.ToolResult](events) {
		switch {
		case result.NotRun == domain.NotRunDenied && result.IsError:
			denied++
		case result.NotRun != "":
			t.Errorf("result %+v", result)
		}
	}
	if denied != 1 {
		t.Errorf("%d denied results", denied)
	}

	subagentDenial := `{"type":"user","message":{"content":[{"type":"tool_result","content":"no","is_error":true,"tool_use_id":"t9"}]},` +
		`"parent_tool_use_id":"a1","tool_use_result":"Error: no","tool_result_meta":[{"id":"t9","permission_decision":{"decision":"reject","source":"user_reject"}}]}`
	decoded, _, err := (&decoder{}).decode([]byte(subagentDenial))
	if err != nil || len(decoded) != 1 || decoded[0].(domain.ToolResult).NotRun != domain.NotRunDenied || decoded[0].(domain.ToolResult).ParentToolUseID != "a1" {
		t.Errorf("subagent denial %+v, %v", decoded, err)
	}
}

func TestDecodeDeniedAndInterruptedResultsStayText(t *testing.T) {
	for _, fixture := range []string{"permission.jsonl", "interrupt.jsonl"} {
		events, _ := decodeFixture(t, fixture)
		for _, result := range eventsOf[domain.ToolResult](events) {
			if result.IsError && (result.Command != nil || result.Edit != nil) {
				t.Errorf("%s: %+v", fixture, result)
			}
		}
	}
}

func TestPatchHunksMarkMissingNewline(t *testing.T) {
	hunks := patchHunks([]patchHunk{{OldStart: 3, OldLines: 1, NewStart: 3, NewLines: 1, Lines: []string{"-a", `\ No newline at end of file`, "+b"}}})
	want := []domain.Hunk{{OldStart: 3, OldLines: 1, NewStart: 3, NewLines: 1, Lines: []domain.DiffLine{
		{Kind: domain.LineRemoved, OldNo: 3, Text: "a", NoNewlineAtEnd: true},
		{Kind: domain.LineAdded, NewNo: 3, Text: "b"},
	}}}
	if !reflect.DeepEqual(hunks, want) {
		t.Errorf("hunks %+v", hunks)
	}
	if created := createdHunks("x"); len(created) != 1 || !created[0].Lines[0].NoNewlineAtEnd {
		t.Errorf("created %+v", created)
	}
}

func closeTo(actual, expected float64) bool {
	return math.Abs(actual-expected) < 1e-9
}

func TestDecodeTurnCostWithoutUsageDiffsTotals(t *testing.T) {
	var decoder decoder
	var costs []float64
	for _, total := range []string{"0.004", "0.0065", "0.001"} {
		events, _, err := decoder.decode([]byte(`{"type":"result","subtype":"success","total_cost_usd":` + total + `}`))
		if err != nil {
			t.Fatal(err)
		}
		costs = append(costs, events[0].(domain.TurnEnded).CostUSD)
	}
	if !closeTo(costs[0], 0.004) || !closeTo(costs[1], 0.0025) || !closeTo(costs[2], 0.001) {
		t.Errorf("costs %v", costs)
	}

	events, _ := decodeFixture(t, "subagents.jsonl")
	turns := eventsOf[domain.TurnEnded](events)
	if len(turns) != 1 || !closeTo(turns[0].CostUSD, 0.011869155) {
		t.Errorf("subagents turns %+v", turns)
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	var decoder decoder
	if _, _, err := decoder.decode([]byte("not json")); err == nil {
		t.Error("garbage decoded")
	}
}

// subagents.jsonl: two parallel Explore subagents, their own tool output
// scrubbed.
func TestDecodeSubagentResults(t *testing.T) {
	events, _ := decodeFixture(t, "subagents.jsonl")
	var reports []*domain.SubagentRun
	subagentCalls := map[string]int{}
	for _, result := range eventsOf[domain.ToolResult](events) {
		if result.ParentToolUseID != "" {
			subagentCalls[result.ParentToolUseID]++
			if result.Subagent != nil {
				t.Errorf("subagent's own call has a run: %+v", result)
			}
			continue
		}
		reports = append(reports, result.Subagent)
	}
	if len(reports) != 2 || reports[0] == nil || reports[1] == nil {
		t.Fatalf("reports %+v", reports)
	}
	first := *reports[0]
	if first.AgentType != "Explore" || first.Status != "completed" || first.ToolUseCount != 7 || first.Duration != 6624*time.Millisecond {
		t.Errorf("first %+v", first)
	}
	if !strings.HasPrefix(first.Report, "C# on .NET") || strings.Contains(first.Report, "delivered to you") {
		t.Errorf("report %q", first.Report)
	}
	if len(subagentCalls) != 2 || subagentCalls["toolu_01BAwjp9eCC3CgV6sAXKt7p8"] != 7 {
		t.Errorf("subagent calls %v", subagentCalls)
	}

	var decoder decoder
	decoder.decode([]byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a1","name":"Agent","input":{}},{"type":"tool_use","id":"a2","name":"Task","input":{}}]}}`))
	background, _, _ := decoder.decode([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a1","content":"launched"}]},` +
		`"tool_use_result":{"isAsync":true,"status":"async_launched","agentId":"x","content":null}}`))
	if run := background[0].(domain.ToolResult).Subagent; run == nil || run.Status != "async_launched" || run.Report != "" {
		t.Errorf("background %+v", run)
	}
	withoutHandback, _, _ := decoder.decode([]byte(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a2","content":"r"}]},` +
		`"tool_use_result":{"status":"completed","agentType":"general-purpose","content":[{"type":"text","text":"# Report"},{"type":"text","text":"done"}],"totalToolUseCount":2}}`))
	if run := withoutHandback[0].(domain.ToolResult).Subagent; run == nil || run.Report != "# Report\ndone" || run.AgentType != "general-purpose" {
		t.Errorf("without handback %+v", run)
	}
}

func TestDecodeTurnsAndMessagesTaken(t *testing.T) {
	for _, testCase := range []struct {
		fixture string
		want    string
	}{
		{"turns.jsonl", "began ended began ended"},
		{"background.jsonl", "began ended began ended began ended began ended"},
		// The second turn reacts to the finished subagent, unasked.
		{"background_race.jsonl", "began taken ended began ended began taken ended"},
		// The second message is sent during the sleep and taken after its result.
		{"mid_turn_message.jsonl", "began taken taken ended"},
		// Interrupted during the sleep, the second message starts a turn of its own.
		{"interrupt_queued.jsonl", "began taken ended began taken ended"},
	} {
		t.Run(testCase.fixture, func(t *testing.T) {
			events, _ := decodeFixture(t, testCase.fixture)
			var sequence []string
			for _, event := range events {
				switch event.(type) {
				case domain.TurnBegan:
					sequence = append(sequence, "began")
				case domain.MessageTaken:
					sequence = append(sequence, "taken")
				case domain.TurnEnded:
					sequence = append(sequence, "ended")
				}
			}
			if got := strings.Join(sequence, " "); got != testCase.want {
				t.Errorf("got  %s\nwant %s", got, testCase.want)
			}
		})
	}
}

func TestDecodeReplayedMessageIsOnlyTaken(t *testing.T) {
	var decoder decoder
	events, _, err := decoder.decode([]byte(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hi"}]},"parent_tool_use_id":null,"isReplay":true}`))
	if err != nil || !reflect.DeepEqual(events, []domain.AgentEvent{domain.MessageTaken{}}) {
		t.Errorf("events %+v, err %v", events, err)
	}
}

func TestDecodeReplayedLocalCommandOutputIsNoMessage(t *testing.T) {
	var decoder decoder
	line := `{"type":"user","message":{"role":"user","content":"<local-command-stdout>Set model to ` + "`sonnet (claude-sonnet-5-5)`" + `</local-command-stdout>"},"parent_tool_use_id":null,"isReplay":true}`
	events, reply, err := decoder.decode([]byte(line))
	if err != nil || len(events) != 0 || reply != nil {
		t.Errorf("events %+v, reply %v, err %v", events, reply, err)
	}
}

func TestDecodeSessionStartsBeforeFirstTurn(t *testing.T) {
	events, _ := decodeFixture(t, "background.jsonl")
	if _, isSession := events[0].(domain.SessionStarted); !isSession {
		t.Errorf("first event %T", events[0])
	}
	if _, isTurn := events[1].(domain.TurnBegan); !isTurn {
		t.Errorf("second event %T", events[1])
	}
}

func tasksOf(events []domain.AgentEvent) []domain.Task {
	var tasks []domain.Task
	for _, changed := range eventsOf[domain.TaskChanged](events) {
		tasks = append(tasks, changed.Task)
	}
	return tasks
}

func TestDecodeBackgroundTasks(t *testing.T) {
	events, _ := decodeFixture(t, "background.jsonl")
	tasks := tasksOf(events)

	subagent := domain.Task{
		ID: "a9264c69aa8bdddaf", RunID: "0mwgwmxrj-209b582d", ToolUseID: "toolu_01GM4HpxaQBtDGE8v5RzxsHx",
		Kind: domain.TaskSubagent, Status: domain.TaskRunning, Description: "Sleep then write bg1 file",
	}
	command := domain.Task{
		ID: "bj3efdqo1", RunID: "0mwgwn4pz-5a909b07", ToolUseID: "toolu_01CXMqYJZKi4YikcVW9idEzv", ParentID: "a9264c69aa8bdddaf",
		Kind: domain.TaskCommand, Status: domain.TaskRunning, Description: "Wait 25 seconds in background then write bg1.txt",
	}
	monitor := domain.Task{
		ID: "bqnopr4mk", RunID: "0mwgwn6w3-2eb99536", ToolUseID: "toolu_012p8VJkqNcsURJCtKGizFjr", ParentID: "a9264c69aa8bdddaf",
		Kind: domain.TaskCommand, Status: domain.TaskRunning, Description: "Wait for bg1.txt to be created",
	}
	subagentDone := subagent
	subagentDone.Status = domain.TaskCompleted
	commandDone := command
	commandDone.Status = domain.TaskCompleted
	resumed := subagent
	resumed.RunID = "0mwgwno17-8f62f97c"
	monitorDone := monitor
	monitorDone.Status = domain.TaskCompleted
	resumedDone := resumed
	resumedDone.Status = domain.TaskCompleted

	want := []domain.Task{subagent, command, monitor, subagentDone, commandDone, resumed, monitorDone, resumedDone}
	if len(tasks) != len(want) {
		t.Fatalf("got %d tasks: %+v", len(tasks), tasks)
	}
	for index := range want {
		got := tasks[index]
		if want[index].Status == domain.TaskCompleted && want[index].Kind == domain.TaskSubagent {
			if got.Report == "" {
				t.Errorf("task %d: finished subagent without report", index)
			}
			got.Report = ""
		}
		if got != want[index] {
			t.Errorf("task %d\n got %+v\nwant %+v", index, got, want[index])
		}
	}
	if !strings.HasPrefix(tasks[3].Report, "The foreground `sleep 25` was blocked") || !strings.HasPrefix(tasks[7].Report, "finished") {
		t.Errorf("reports %q, %q", tasks[3].Report, tasks[7].Report)
	}
}

func TestDecodeStoppedTasks(t *testing.T) {
	for _, testCase := range []struct {
		fixture string
		want    []domain.TaskStatus
	}{
		{"background_interrupt.jsonl", []domain.TaskStatus{domain.TaskRunning, domain.TaskStopped}},
		// The subagent ends and leaves its command running until claude exits.
		{"background_close.jsonl", []domain.TaskStatus{domain.TaskRunning, domain.TaskRunning, domain.TaskCompleted, domain.TaskStopped}},
	} {
		t.Run(testCase.fixture, func(t *testing.T) {
			events, _ := decodeFixture(t, testCase.fixture)
			var statuses []domain.TaskStatus
			for _, task := range tasksOf(events) {
				statuses = append(statuses, task.Status)
				if task.Status == domain.TaskStopped && task.Report != "" {
					t.Errorf("stopped task with report %q", task.Report)
				}
			}
			if !reflect.DeepEqual(statuses, testCase.want) {
				t.Errorf("statuses %v, want %v", statuses, testCase.want)
			}
		})
	}
}

func TestDecodeIgnoresForegroundTasks(t *testing.T) {
	for _, fixture := range []string{"subagent_edits.jsonl", "interrupt.jsonl", "subagents.jsonl", "tools.jsonl"} {
		events, _ := decodeFixture(t, fixture)
		if tasks := tasksOf(events); len(tasks) != 0 {
			t.Errorf("%s: tasks %+v", fixture, tasks)
		}
	}
}

func TestDecodeTaskEndsOnce(t *testing.T) {
	events, _ := decodeFixture(t, "background_edits.jsonl")
	tasks := tasksOf(events)
	if len(tasks) != 2 || tasks[1].Status != domain.TaskCompleted || tasks[1].Report != "finished" {
		t.Errorf("tasks %+v", tasks)
	}
}

func TestDecodeIdentifiesSubagentsOnce(t *testing.T) {
	for _, testCase := range []struct {
		fixture string
		want    []domain.SubagentStarted
	}{
		{"subagent_edits.jsonl", []domain.SubagentStarted{{ToolUseID: "toolu_017bP5UofLi8PY7AVhAirNQT", AgentID: "a2c0d4e98b37a8136"}}},
		// The subagent is resumed under its ID; its background commands are no subagents.
		{"background.jsonl", []domain.SubagentStarted{{ToolUseID: "toolu_01GM4HpxaQBtDGE8v5RzxsHx", AgentID: "a9264c69aa8bdddaf"}}},
		{"tools.jsonl", nil},
	} {
		t.Run(testCase.fixture, func(t *testing.T) {
			events, _ := decodeFixture(t, testCase.fixture)
			if got := eventsOf[domain.SubagentStarted](events); !reflect.DeepEqual(got, testCase.want) {
				t.Errorf("got %+v, want %+v", got, testCase.want)
			}
		})
	}
}

// worktree_subagent.jsonl: a foreground subagent with isolation "worktree"
// that edits and keeps its worktree.
// worktree_background.jsonl: a background one that edits, and a foreground
// one that only reads, so Claude Code removes its worktree.
func TestDecodeSubagentWorktrees(t *testing.T) {
	events, _ := decodeFixture(t, "worktree_subagent.jsonl")
	var calls []*domain.SubagentCall
	for _, toolUse := range eventsOf[domain.ToolUse](events) {
		if toolUse.Action.Subagent != nil {
			calls = append(calls, toolUse.Action.Subagent)
		}
	}
	if len(calls) != 1 || !calls[0].OwnWorktree {
		t.Errorf("subagent calls %+v", calls)
	}
	kept := &domain.AgentWorktree{Path: "/box/wt/.claude/worktrees/agent-a85886997449e1c9b", Branch: "worktree-agent-a85886997449e1c9b"}
	started := eventsOf[domain.SubagentStarted](events)
	if len(started) != 1 || !reflect.DeepEqual(started[0].Worktree, kept) {
		t.Errorf("started %+v", started)
	}
	var runs []*domain.SubagentRun
	for _, result := range eventsOf[domain.ToolResult](events) {
		if result.Subagent != nil {
			runs = append(runs, result.Subagent)
		}
	}
	if len(runs) != 1 || !reflect.DeepEqual(runs[0].Worktree, kept) {
		t.Errorf("runs %+v", runs)
	}

	events, _ = decodeFixture(t, "worktree_background.jsonl")
	worktrees := map[string]string{}
	for _, event := range eventsOf[domain.SubagentStarted](events) {
		if event.Worktree == nil {
			t.Fatalf("%s without worktree", event.AgentID)
		}
		worktrees[event.AgentID] = event.Worktree.Path
	}
	want := map[string]string{
		"a07401d4c95adbdc9": "/box/wt2/.claude/worktrees/agent-a07401d4c95adbdc9",
		"ab27ecffc5eb234b4": "/box/wt2/.claude/worktrees/agent-ab27ecffc5eb234b4",
	}
	if !reflect.DeepEqual(worktrees, want) {
		t.Errorf("worktrees %v", worktrees)
	}
	for _, result := range eventsOf[domain.ToolResult](events) {
		if result.Subagent != nil && result.Subagent.Worktree != nil {
			t.Errorf("run with worktree %+v; the background run has none yet, the reading one lost it", result.Subagent)
		}
	}
}

func TestDecodeMovesWorktreesToTheWorkspaceRoot(t *testing.T) {
	decoder := decoder{workspaceRoot: "/home/user/work"}
	decoder.agentDir = "/box/wt"
	if got := decoder.hostPath("/box/wt/.claude/worktrees/agent-1"); got != "/home/user/work/.claude/worktrees/agent-1" {
		t.Errorf("inside: %s", got)
	}
	if got := decoder.hostPath("/elsewhere/agent-1"); got != "/elsewhere/agent-1" {
		t.Errorf("outside: %s", got)
	}
	if got := decoder.worktreeOf("a1").Path; got != "/home/user/work/.claude/worktrees/agent-a1" {
		t.Errorf("derived: %s", got)
	}
}
