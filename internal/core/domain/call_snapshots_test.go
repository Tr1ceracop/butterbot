package domain

import (
	"reflect"
	"testing"
)

func called(toolUseID, parent string, kind ToolKind, before string) ToolCalled {
	return ToolCalled{ID: toolUseID, ParentToolUseID: parent, Action: ToolAction{Kind: kind}, Before: SnapshotSet{"api": before}}
}

func finished(toolUseID, after string) ToolFinished {
	return ToolFinished{ToolUseID: toolUseID, After: SnapshotSet{"api": after}}
}

func TestToolSnapshotsOverlapsOnlyConcurrentChangingCalls(t *testing.T) {
	snapshots := NewToolSnapshots([]ChatEntry{
		called("agent1", "", ToolSubagent, "s0"),
		called("edit1", "", ToolEdit, "s0"),
		called("sub1", "agent1", ToolCommand, "s0"),
		finished("edit1", "s1"),
		called("quiet", "", ToolCommand, "s1"),
		finished("quiet", "s1"),
		finished("sub1", "s2"),
		finished("agent1", "s2"),
		called("edit2", "", ToolEdit, "s2"),
		finished("edit2", "s3"),
		ToolCalled{ID: "read1", Action: ToolAction{Kind: ToolRead}},
	})
	if got := snapshots.Overlaps("edit1"); !reflect.DeepEqual(got, []string{"agent1", "sub1"}) {
		t.Errorf("edit1 overlaps %v", got)
	}
	if got := snapshots.Overlaps("sub1"); !reflect.DeepEqual(got, []string{"edit1"}) {
		t.Errorf("sub1 overlaps %v; its subagent call does not count, nor a call that changed nothing", got)
	}
	if got := snapshots.Overlaps("edit2"); got != nil {
		t.Errorf("edit2 overlaps %v", got)
	}
	if _, known := snapshots.Call("read1"); known {
		t.Error("a call without snapshots is known")
	}
	if quiet, _ := snapshots.Call("quiet"); quiet.Changed() || !quiet.Finished() {
		t.Errorf("quiet call %+v", quiet)
	}
}

func TestToolSnapshotsRunningCallOverlapsLaterCalls(t *testing.T) {
	snapshots := NewToolSnapshots([]ChatEntry{
		called("bash1", "", ToolCommand, "s0"),
		called("sub1", "agent1", ToolEdit, "s0"),
		finished("sub1", "s1"),
	})
	if got := snapshots.Overlaps("sub1"); !reflect.DeepEqual(got, []string{"bash1"}) {
		t.Errorf("sub1 overlaps %v", got)
	}
	if bash, _ := snapshots.Call("bash1"); bash.Finished() || bash.Changed() {
		t.Errorf("running call %+v", bash)
	}
}

func TestToolSnapshotsAgentSteps(t *testing.T) {
	snapshots := NewToolSnapshots([]ChatEntry{
		called("agent1", "", ToolSubagent, "s0"),
		called("sub1", "agent1", ToolEdit, "s0"),
		finished("sub1", "s1"),
		called("edit1", "", ToolEdit, "s1"),
		finished("edit1", "s2"),
		finished("agent1", "s2"),
		called("edit2", "", ToolEdit, "s2"),
		finished("edit2", "s2"),
		called("edit3", "", ToolEdit, "s2"),
		finished("edit3", "s3"),
	})
	var mainSteps []string
	for _, step := range snapshots.AgentSteps("") {
		mainSteps = append(mainSteps, step.ToolUseID)
	}
	if !reflect.DeepEqual(mainSteps, []string{"edit1", "edit3"}) {
		t.Errorf("main agent steps %v; want its own changing calls, without the subagent call", mainSteps)
	}
	if got := snapshots.Agents(); !reflect.DeepEqual(got, []string{"", "agent1"}) {
		t.Errorf("agents %v", got)
	}
}

func TestRangesBetweenCoverReposInBothSets(t *testing.T) {
	got := RangesBetween(SnapshotSet{"api": "a1", "web": "w1"}, SnapshotSet{"web": "w2", "docs": "d2"})
	if want := []DiffRange{{Repo: "web", From: "w1", To: "w2"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("ranges %v", got)
	}
}
