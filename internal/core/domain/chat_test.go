package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestValidateSessionID(t *testing.T) {
	for sessionID, valid := range map[string]bool{
		"23f19692-c2ab-4b71-a568-3c1580a24cec": true,
		"":                                     false,
		"../x":                                 false,
		"a/b":                                  false,
		"a.b":                                  false,
	} {
		if err := ValidateSessionID(sessionID); (err == nil) != valid || (err != nil && !errors.Is(err, ErrInvalidSessionID)) {
			t.Errorf("%q: %v", sessionID, err)
		}
	}
}

func TestNewToolFinishedTruncatesOnRuneBoundary(t *testing.T) {
	short := NewToolFinished(ToolResult{ToolUseID: "t", Text: "ok", NotRun: NotRunDenied}, time.Time{}, time.Time{})
	if short.Output != "ok" || short.Truncated || short.NotRun != NotRunDenied {
		t.Errorf("short %+v", short)
	}
	long := NewToolFinished(ToolResult{Text: strings.Repeat("x", ToolOutputLimit-1) + "äöü"}, time.Time{}, time.Time{})
	if !long.Truncated || len(long.Output) > ToolOutputLimit || !utf8.ValidString(long.Output) {
		t.Errorf("long output %d bytes, truncated %v, valid %v", len(long.Output), long.Truncated, utf8.ValidString(long.Output))
	}
}

func TestNewToolFinishedLimitsEveryOutput(t *testing.T) {
	command := &CommandOutput{Stdout: "short", Stderr: strings.Repeat("ü", ToolOutputLimit)}
	finished := NewToolFinished(ToolResult{Text: "ok", Command: command}, time.Time{}, time.Time{})
	if !finished.Truncated || finished.Command.Stdout != "short" || len(finished.Command.Stderr) > ToolOutputLimit || !utf8.ValidString(finished.Command.Stderr) {
		t.Errorf("command %d bytes of stderr, truncated %v", len(finished.Command.Stderr), finished.Truncated)
	}
	if len(command.Stderr) != 2*ToolOutputLimit {
		t.Error("the result's output was changed")
	}

	line := DiffLine{Kind: LineAdded, Text: strings.Repeat("y", 1023)}
	hunks := []Hunk{
		{Lines: slices.Repeat([]DiffLine{line}, 40)},
		{Lines: slices.Repeat([]DiffLine{line}, 40)},
		{Lines: slices.Repeat([]DiffLine{line}, 40)},
	}
	finished = NewToolFinished(ToolResult{Edit: &FileEdit{Path: "a.txt", Hunks: hunks}}, time.Time{}, time.Time{})
	if !finished.Truncated || len(finished.Edit.Hunks) != 2 || len(finished.Edit.Hunks[1].Lines) != 24 || finished.Edit.Path != "a.txt" {
		t.Errorf("edit kept %d hunks, truncated %v", len(finished.Edit.Hunks), finished.Truncated)
	}
	small := NewToolFinished(ToolResult{Edit: &FileEdit{Hunks: hunks[:1]}}, time.Time{}, time.Time{})
	if small.Truncated || len(small.Edit.Hunks) != 1 || len(small.Edit.Hunks[0].Lines) != 40 {
		t.Errorf("small edit %+v", small.Edit)
	}

	subagent := &SubagentRun{AgentType: "Explore", Status: "completed", Report: strings.Repeat("r", ToolOutputLimit+1), ToolUseCount: 3}
	finished = NewToolFinished(ToolResult{Subagent: subagent}, time.Time{}, time.Time{})
	if !finished.Truncated || len(finished.Subagent.Report) != ToolOutputLimit || finished.Subagent.ToolUseCount != 3 || len(subagent.Report) != ToolOutputLimit+1 {
		t.Errorf("subagent %+v", finished.Subagent)
	}
}

func TestToolFinishedDuration(t *testing.T) {
	started := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	finished := NewToolFinished(ToolResult{}, started, started.Add(1500*time.Millisecond))
	if finished.Duration() != 1500*time.Millisecond {
		t.Errorf("duration %v", finished.Duration())
	}
	if unknown := NewToolFinished(ToolResult{}, time.Time{}, started); unknown.Duration() != 0 {
		t.Errorf("duration without start %v", unknown.Duration())
	}
}

func TestStatsOf(t *testing.T) {
	files := []FileDiff{
		{Hunks: []Hunk{{Lines: []DiffLine{{Kind: LineContext}, {Kind: LineAdded}, {Kind: LineAdded}, {Kind: LineRemoved}}}}},
		{Binary: true},
	}
	if stats := StatsOf(files); stats != (TurnStats{FilesChanged: 2, LinesAdded: 2, LinesRemoved: 1}) {
		t.Errorf("stats %+v", stats)
	}
}

func TestTurnsOf(t *testing.T) {
	entries := []ChatEntry{
		UserText{Text: "a"},
		TurnRecorded{Turn: Turn{Index: 1}},
		AgentReply{Text: "b"},
		TurnRecorded{Turn: Turn{Index: 2}},
	}
	turns := TurnsOf(entries)
	if len(turns) != 2 || turns[0].Index != 1 || turns[1].Index != 2 {
		t.Errorf("turns %+v", turns)
	}
}
