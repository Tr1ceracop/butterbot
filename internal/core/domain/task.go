package domain

// TaskKind is what a background task runs.
type TaskKind string

const (
	TaskSubagent TaskKind = "subagent"
	TaskCommand  TaskKind = "command"
)

type TaskStatus string

const (
	TaskRunning   TaskStatus = "running"
	TaskCompleted TaskStatus = "completed"
	TaskFailed    TaskStatus = "failed"
	// TaskStopped covers tasks killed by an interrupt or by the agent.
	TaskStopped TaskStatus = "stopped"
)

// Task is a background task's state as last reported. A task that ends and
// is resumed keeps its ID and gets a new RunID.
type Task struct {
	ID    string
	RunID string
	// ToolUseID is the tool call that started the task.
	ToolUseID string
	// ParentID is the task that started this one, e.g. the subagent that
	// runs a background command; empty for tasks of the main agent.
	ParentID    string
	Kind        TaskKind
	Status      TaskStatus
	Description string
	// Report is a finished subagent's report.
	Report string
}

func (task Task) Running() bool {
	return task.Status == TaskRunning
}
