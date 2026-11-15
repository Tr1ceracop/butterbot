package tui

import "git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"

// callLog follows every tool call of the session, subagents' included: the
// order they started in, the turn each started in, and their snapshots.
// Copies of the model share it; only Update writes to it.
type callLog struct {
	snapshots *domain.ToolSnapshots
	order     []string
	position  map[string]int
	turn      map[string]int
	lastTurn  int
}

func newCallLog() *callLog {
	return &callLog{snapshots: domain.NewToolSnapshots(nil), position: map[string]int{}, turn: map[string]int{}}
}

func (calls *callLog) add(entry domain.ChatEntry) {
	calls.snapshots.Add(entry)
	switch entry := entry.(type) {
	case domain.ToolCalled:
		if _, known := calls.position[entry.ID]; known {
			return
		}
		calls.position[entry.ID] = len(calls.order)
		calls.order = append(calls.order, entry.ID)
		calls.turn[entry.ID] = calls.lastTurn + 1
	case domain.TurnRecorded:
		calls.lastTurn = entry.Turn.Index
	}
}

// changedFiles tells whether a call has snapshots showing changes, or runs
// and may still make some.
func (calls *callLog) changedFiles(toolUseID string) bool {
	call, known := calls.snapshots.Call(toolUseID)
	return known && (!call.Finished() || call.Changed())
}
