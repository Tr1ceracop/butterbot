// Package claudecode runs Claude Code as `claude -p` speaking stream-json
// on stdin and stdout, and implements port.AgentLauncher with it.
package claudecode

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

type envelope struct {
	Type            string       `json:"type"`
	Subtype         string       `json:"subtype"`
	SessionID       string       `json:"session_id"`
	Model           string       `json:"model"`
	Cwd             string       `json:"cwd"`
	ParentToolUseID *string      `json:"parent_tool_use_id"`
	Message         *message     `json:"message"`
	Event           *streamEvent `json:"event"`
	IsError         bool         `json:"is_error"`
	Result          string       `json:"result"`
	TotalCostUSD    float64      `json:"total_cost_usd"`
	// UsageSinceLastResult is keyed by model.
	UsageSinceLastResult map[string]modelUsage `json:"model_usage_since_last_result"`
	DurationMS           int64                 `json:"duration_ms"`
	RequestID            string                `json:"request_id"`
	Request              *controlRequest       `json:"request"`
	Response             *controlAnswer        `json:"response"`
	// ToolUseResult is an object or, for errors, a string.
	ToolUseResult  json.RawMessage  `json:"tool_use_result"`
	ToolResultMeta []toolResultMeta `json:"tool_result_meta"`
	// IsReplay marks claude's echo of a message it took up.
	IsReplay bool `json:"isReplay"`

	// ModelUsage is the process's usage so far, keyed by model.
	ModelUsage    map[string]modelUsage `json:"modelUsage"`
	RateLimitInfo *rateLimitInfo        `json:"rate_limit_info"`
}

// taskFields are the fields of the task_* system events.
type taskFields struct {
	TaskID         string `json:"task_id"`
	RunID          string `json:"run_id"`
	TaskToolUseID  string `json:"tool_use_id"`
	ParentTaskID   string `json:"parent_task_id"`
	Description    string `json:"description"`
	TaskType       string `json:"task_type"`
	IsBackgrounded bool   `json:"is_backgrounded"`
	Status         string `json:"status"`
	Summary        string `json:"summary"`
}

// toolResultMeta tells, among others, why a call did not run.
type toolResultMeta struct {
	ID                 string `json:"id"`
	NonExecutionKind   string `json:"non_execution_kind"`
	PermissionDecision *struct {
		Decision string `json:"decision"`
	} `json:"permission_decision"`
}

// toolUseResult holds the fields of the shapes the decoder keeps: Bash
// output, and the patch of Edit, MultiEdit and Write.
type toolUseResult struct {
	Stdout          *string     `json:"stdout"`
	Stderr          string      `json:"stderr"`
	Interrupted     bool        `json:"interrupted"`
	Type            string      `json:"type"`
	FilePath        string      `json:"filePath"`
	Content         string      `json:"content"`
	StructuredPatch []patchHunk `json:"structuredPatch"`
}

// agentResult is the Agent tool's result. Its report is in handbackReport
// when the subagent handed it back, else in content's text blocks.
type agentResult struct {
	Status         string `json:"status"`
	AgentType      string `json:"agentType"`
	HandbackReport *struct {
		Text string `json:"text"`
	} `json:"handbackReport"`
	Content           json.RawMessage `json:"content"`
	TotalToolUseCount int             `json:"totalToolUseCount"`
	TotalDurationMS   int64           `json:"totalDurationMs"`
	WorktreePath      string          `json:"worktreePath"`
	WorktreeBranch    string          `json:"worktreeBranch"`
}

type patchHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

type message struct {
	// Content is a string or a list of blocks.
	Content json.RawMessage `json:"content"`
	Model   string          `json:"model"`
	Usage   *messageUsage   `json:"usage"`
}

type messageUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

// contextTokens is what the request put into the context window.
func (usage messageUsage) contextTokens() int {
	return usage.InputTokens + usage.CacheReadInputTokens + usage.CacheCreationInputTokens
}

// rateLimitInfo reports the windows in unifiedWindows; older versions of
// claude report only the window of rateLimitType, at the top level.
type rateLimitInfo struct {
	RateLimitType  string                     `json:"rateLimitType"`
	Utilization    *float64                   `json:"utilization"`
	ResetsAt       int64                      `json:"resetsAt"`
	UnifiedWindows map[string]rateLimitWindow `json:"unifiedWindows"`
}

type rateLimitWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    int64    `json:"resetsAt"`
}

var rateLimitWindows = map[string]time.Duration{
	"five_hour": 5 * time.Hour,
	"seven_day": 7 * 24 * time.Hour,
}

type contentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Content   json.RawMessage `json:"content"`
}

type streamEvent struct {
	Type  string `json:"type"`
	Delta *struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
	} `json:"delta"`
}

type modelUsage struct {
	CostUSD       float64 `json:"costUSD"`
	ContextWindow int     `json:"contextWindow"`
}

// controlAnswer is claude's answer to a control request of the session's.
type controlAnswer struct {
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Error     string          `json:"error"`
	Response  json.RawMessage `json:"response"`
}

type controlRequest struct {
	Subtype     string          `json:"subtype"`
	ToolName    string          `json:"tool_name"`
	Input       map[string]any  `json:"input"`
	Description string          `json:"description"`
	ToolUseID   string          `json:"tool_use_id"`
	ServerName  string          `json:"server_name"`
	Message     json.RawMessage `json:"message"`
}

// decoder turns stdout lines into events. Claude reports its session on
// every turn; the decoder passes it on once. It remembers the tool kinds of
// open calls, as a result does not name its tool, the process's cumulative
// cost, as a result without per-turn usage reports only that, and the
// background tasks, as their later events lack most fields. Each agent's
// context comes from its latest message, the window size of its model only
// from results, so the decoder keeps both to report them together.
type decoder struct {
	// workspaceRoot is the agent's directory as butterbot sees it; agentDir
	// the same as the agent reports it, which differs inside a container.
	workspaceRoot     string
	agentDir          string
	sessionID         string
	toolKinds         map[string]domain.ToolKind
	previousTotalCost float64
	tasks             map[string]domain.Task
	identified        map[string]bool
	contextWindows    map[string]int
	contexts          map[string]agentContext
	rateLimits        []domain.RateLimit
	// ownWorktree holds the subagent calls that asked for a worktree.
	ownWorktree map[string]bool
	// answered gets the answers to the session's control requests.
	answered func(controlAnswer)
	// reviewCalled gets the JSON-RPC id of each review tool call, which its
	// answer has to name.
	reviewCalled func(requestID string, rpcID json.RawMessage)
}

// agentContext is an agent's latest reported context, by its parent tool
// call.
type agentContext struct {
	model string
	usage domain.ContextUsage
}

// decode returns the line's events and, for a control request nobody else
// answers, the reply to write back; claude would otherwise wait for it.
func (decoder *decoder) decode(line []byte) ([]domain.AgentEvent, any, error) {
	var parsed envelope
	if err := json.Unmarshal(line, &parsed); err != nil {
		return nil, nil, fmt.Errorf("unreadable agent output: %w", err)
	}
	parent := ""
	if parsed.ParentToolUseID != nil {
		parent = *parsed.ParentToolUseID
	}
	switch parsed.Type {
	case "system":
		switch parsed.Subtype {
		case "init":
			return decoder.turnBegan(parsed), nil, nil
		case "task_started", "task_notification":
			var fields taskFields
			if err := json.Unmarshal(line, &fields); err != nil {
				return nil, nil, fmt.Errorf("unreadable agent task: %w", err)
			}
			if parsed.Subtype == "task_started" {
				return decoder.taskStarted(fields), nil, nil
			}
			return decoder.taskEnded(fields), nil, nil
		}
	case "stream_event":
		return deltaEvents(parsed.Event), nil, nil
	case "assistant":
		blocks, err := contentBlocks(parsed.Message)
		if err != nil {
			return nil, nil, err
		}
		events := assistantEvents(blocks, parent)
		for _, event := range events {
			if toolUse, ok := event.(domain.ToolUse); ok {
				if decoder.toolKinds == nil {
					decoder.toolKinds = map[string]domain.ToolKind{}
				}
				decoder.toolKinds[toolUse.ID] = toolUse.Action.Kind
				if subagent := toolUse.Action.Subagent; subagent != nil && subagent.OwnWorktree {
					if decoder.ownWorktree == nil {
						decoder.ownWorktree = map[string]bool{}
					}
					decoder.ownWorktree[toolUse.ID] = true
				}
			}
		}
		return append(events, decoder.contextUsed(parent, parsed.Message)...), nil, nil
	case "rate_limit_event":
		return decoder.rateLimitsReported(parsed.RateLimitInfo), nil, nil
	case "user":
		if parsed.IsReplay && parsed.ParentToolUseID == nil {
			if localCommandOutput(parsed.Message) {
				return nil, nil, nil
			}
			return []domain.AgentEvent{domain.MessageTaken{}}, nil, nil
		}
		blocks, err := contentBlocks(parsed.Message)
		if err != nil {
			return nil, nil, err
		}
		events := toolResults(blocks, parent, parsed.ToolResultMeta)
		for index, event := range events {
			result := event.(domain.ToolResult)
			result.Kind = decoder.toolKinds[result.ToolUseID]
			// The structured result belongs to the event's only tool result.
			if len(events) == 1 {
				addStructure(&result, parsed.ToolUseResult)
			}
			if result.Subagent != nil && result.Subagent.Worktree != nil {
				result.Subagent.Worktree.Path = decoder.hostPath(result.Subagent.Worktree.Path)
			}
			delete(decoder.toolKinds, result.ToolUseID)
			events[index] = result
		}
		return events, nil, nil
	case "result":
		status := domain.TurnSucceeded
		if parsed.IsError || parsed.Subtype != "success" {
			status = domain.TurnFailed
		}
		events := decoder.windowsLearned(parsed.ModelUsage)
		return append(events, domain.TurnEnded{
			Status:   status,
			Result:   parsed.Result,
			CostUSD:  decoder.turnCost(parsed),
			Duration: time.Duration(parsed.DurationMS) * time.Millisecond,
		}), nil, nil
	case "control_request":
		if parsed.Request != nil && parsed.Request.Subtype == "can_use_tool" {
			return []domain.AgentEvent{domain.PermissionRequested{
				RequestID:   parsed.RequestID,
				ToolUseID:   parsed.Request.ToolUseID,
				Tool:        parsed.Request.ToolName,
				Description: parsed.Request.Description,
				Input:       parsed.Request.Input,
				Action:      DescribeTool(parsed.Request.ToolName, parsed.Request.Input),
			}}, nil, nil
		}
		if parsed.Request != nil && parsed.Request.Subtype == "mcp_message" && parsed.Request.ServerName == reviewServer {
			events, reply := decoder.reviewMessage(parsed.RequestID, parsed.Request.Message)
			return events, reply, nil
		}
		subtype := ""
		if parsed.Request != nil {
			subtype = parsed.Request.Subtype
		}
		return nil, controlError(parsed.RequestID, "unsupported control request "+subtype), nil
	case "control_response":
		if parsed.Response != nil && decoder.answered != nil {
			decoder.answered(*parsed.Response)
		}
	}
	return nil, nil, nil
}

// turnBegan reads the init event claude sends at the start of every turn.
func (decoder *decoder) turnBegan(init envelope) []domain.AgentEvent {
	if init.Cwd != "" {
		decoder.agentDir = init.Cwd
	}
	var events []domain.AgentEvent
	if init.SessionID != decoder.sessionID {
		decoder.sessionID = init.SessionID
		model := strings.TrimPrefix(init.Model, "claude-")
		events = append(events, domain.SessionStarted{SessionID: init.SessionID, Model: model})
	}
	return append(events, domain.TurnBegan{})
}

// taskStarted reports background tasks only; a foreground subagent or
// command shows as its tool call already, and staying unknown, its
// notification is ignored; so are kinds of tasks the chat does not know.
// A task that starts again under its ID, with a new run ID, is resumed.
func (decoder *decoder) taskStarted(fields taskFields) []domain.AgentEvent {
	kind := taskKind(fields.TaskType)
	events := decoder.identify(kind, fields)
	if !fields.IsBackgrounded || kind == "" {
		return events
	}
	task := decoder.tasks[fields.TaskID]
	task.ID = fields.TaskID
	task.RunID = fields.RunID
	task.Kind = kind
	task.Status = domain.TaskRunning
	task.Report = ""
	if fields.TaskToolUseID != "" {
		task.ToolUseID = fields.TaskToolUseID
	}
	if fields.ParentTaskID != "" {
		task.ParentID = fields.ParentTaskID
	}
	if fields.Description != "" {
		task.Description = fields.Description
	}
	if decoder.tasks == nil {
		decoder.tasks = map[string]domain.Task{}
	}
	decoder.tasks[task.ID] = task
	return append(events, domain.TaskChanged{Task: task})
}

// identify names a subagent call's agent once, foreground or background:
// a resumed subagent starts again under the same ID.
func (decoder *decoder) identify(kind domain.TaskKind, fields taskFields) []domain.AgentEvent {
	if kind != domain.TaskSubagent || fields.TaskToolUseID == "" || fields.TaskID == "" || decoder.identified[fields.TaskID] {
		return nil
	}
	if decoder.identified == nil {
		decoder.identified = map[string]bool{}
	}
	decoder.identified[fields.TaskID] = true
	started := domain.SubagentStarted{ToolUseID: fields.TaskToolUseID, AgentID: fields.TaskID}
	if decoder.ownWorktree[fields.TaskToolUseID] {
		started.Worktree = decoder.worktreeOf(fields.TaskID)
	}
	return []domain.AgentEvent{started}
}

// worktreeOf is where Claude Code puts a subagent's worktree: below the
// directory it runs in, a repo's top level, on a branch named after it.
// Only a foreground subagent's result reports it.
func (decoder *decoder) worktreeOf(agentID string) *domain.AgentWorktree {
	root := decoder.workspaceRoot
	if root == "" {
		root = decoder.agentDir
	}
	return &domain.AgentWorktree{
		Path:   filepath.Join(root, ".claude", "worktrees", "agent-"+agentID),
		Branch: "worktree-agent-" + agentID,
	}
}

// hostPath moves a path the agent reports below its directory to the
// workspace root.
func (decoder *decoder) hostPath(path string) string {
	if decoder.workspaceRoot == "" || decoder.agentDir == "" {
		return path
	}
	relative, err := filepath.Rel(decoder.agentDir, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.Join(decoder.workspaceRoot, relative)
}

// taskEnded reads the notification that ends a run. Claude sends a
// task_updated with the end status just before it, which the decoder
// ignores so a run ends once. A notification for a task not seen to start
// in the background is ignored: a foreground task, or one lacking kind and
// description.
func (decoder *decoder) taskEnded(fields taskFields) []domain.AgentEvent {
	task, known := decoder.tasks[fields.TaskID]
	if !known || !task.Running() || (fields.RunID != "" && fields.RunID != task.RunID) {
		return nil
	}
	task.Status = taskStatus(fields.Status)
	// A stopped task's summary is only its description.
	if task.Kind == domain.TaskSubagent && task.Status != domain.TaskStopped {
		task.Report = fields.Summary
	}
	decoder.tasks[task.ID] = task
	return []domain.AgentEvent{domain.TaskChanged{Task: task}}
}

func taskKind(taskType string) domain.TaskKind {
	switch taskType {
	case "local_agent":
		return domain.TaskSubagent
	case "local_bash":
		return domain.TaskCommand
	}
	return ""
}

func taskStatus(status string) domain.TaskStatus {
	switch status {
	case "completed":
		return domain.TaskCompleted
	case "stopped", "killed":
		return domain.TaskStopped
	}
	return domain.TaskFailed
}

func (decoder *decoder) turnCost(result envelope) float64 {
	previousTotal := decoder.previousTotalCost
	decoder.previousTotalCost = result.TotalCostUSD
	if result.UsageSinceLastResult != nil {
		var cost float64
		for _, usage := range result.UsageSinceLastResult {
			cost += usage.CostUSD
		}
		return cost
	}
	if result.TotalCostUSD < previousTotal {
		return result.TotalCostUSD
	}
	return result.TotalCostUSD - previousTotal
}

// contextUsed reports an agent's context when its message changed it.
// Claude repeats a message's usage on each of its content blocks.
func (decoder *decoder) contextUsed(parent string, message *message) []domain.AgentEvent {
	if message == nil || message.Usage == nil {
		return nil
	}
	used := message.Usage.contextTokens()
	// Messages claude makes up itself, e.g. on an interrupt, have no usage.
	if used == 0 {
		return nil
	}
	latest := agentContext{model: message.Model, usage: domain.ContextUsage{UsedTokens: used, WindowTokens: decoder.contextWindow(message.Model)}}
	if decoder.contexts[parent] == latest {
		return nil
	}
	if decoder.contexts == nil {
		decoder.contexts = map[string]agentContext{}
	}
	decoder.contexts[parent] = latest
	return []domain.AgentEvent{domain.ContextUsed{ParentToolUseID: parent, Usage: latest.usage}}
}

// windowsLearned reads the models' window sizes from a result and reports
// the contexts whose window it changed.
func (decoder *decoder) windowsLearned(usageByModel map[string]modelUsage) []domain.AgentEvent {
	for model, usage := range usageByModel {
		if usage.ContextWindow <= 0 {
			continue
		}
		if decoder.contextWindows == nil {
			decoder.contextWindows = map[string]int{}
		}
		decoder.contextWindows[model] = usage.ContextWindow
	}
	var events []domain.AgentEvent
	for _, parent := range slices.Sorted(maps.Keys(decoder.contexts)) {
		latest := decoder.contexts[parent]
		window := decoder.contextWindow(latest.model)
		if window == latest.usage.WindowTokens {
			continue
		}
		latest.usage.WindowTokens = window
		decoder.contexts[parent] = latest
		events = append(events, domain.ContextUsed{ParentToolUseID: parent, Usage: latest.usage})
	}
	return events
}

// contextWindow is the model's window size, 0 while unknown. Results may
// key a model by a variant of its message's name, as "…[1m]"; a lone known
// window stands in for a name that matches none.
func (decoder *decoder) contextWindow(model string) int {
	if window, known := decoder.contextWindows[model]; known {
		return window
	}
	for key, window := range decoder.contextWindows {
		if base, _, _ := strings.Cut(key, "["); base == model {
			return window
		}
	}
	if len(decoder.contextWindows) == 1 {
		for _, window := range decoder.contextWindows {
			return window
		}
	}
	return 0
}

// rateLimitsReported reports the windows' utilization when it changed; a
// window an event leaves out keeps its last report.
func (decoder *decoder) rateLimitsReported(info *rateLimitInfo) []domain.AgentEvent {
	if info == nil {
		return nil
	}
	windows := info.UnifiedWindows
	if len(windows) == 0 && info.Utilization != nil {
		windows = map[string]rateLimitWindow{info.RateLimitType: {Utilization: info.Utilization, ResetsAt: info.ResetsAt}}
	}
	limits := slices.Clone(decoder.rateLimits)
	for name, window := range windows {
		duration, known := rateLimitWindows[name]
		if !known || window.Utilization == nil {
			continue
		}
		limit := domain.RateLimit{Window: duration, Utilization: *window.Utilization}
		if window.ResetsAt > 0 {
			limit.ResetsAt = time.Unix(window.ResetsAt, 0)
		}
		index := slices.IndexFunc(limits, func(known domain.RateLimit) bool { return known.Window == duration })
		if index < 0 {
			limits = append(limits, limit)
		} else {
			limits[index] = limit
		}
	}
	slices.SortFunc(limits, func(first, second domain.RateLimit) int { return cmp.Compare(first.Window, second.Window) })
	if slices.Equal(limits, decoder.rateLimits) {
		return nil
	}
	decoder.rateLimits = limits
	return []domain.AgentEvent{domain.RateLimitsReported{Limits: slices.Clone(limits)}}
}

func deltaEvents(event *streamEvent) []domain.AgentEvent {
	if event == nil || event.Type != "content_block_delta" || event.Delta == nil {
		return nil
	}
	switch event.Delta.Type {
	case "text_delta":
		return []domain.AgentEvent{domain.TextDelta{Text: event.Delta.Text}}
	case "thinking_delta":
		return []domain.AgentEvent{domain.ThinkingDelta{Text: event.Delta.Thinking}}
	}
	return nil
}

func assistantEvents(blocks []contentBlock, parent string) []domain.AgentEvent {
	var events []domain.AgentEvent
	for _, block := range blocks {
		switch block.Type {
		case "text":
			events = append(events, domain.AgentText{Text: block.Text, ParentToolUseID: parent})
		case "thinking":
			events = append(events, domain.AgentThinking{Text: block.Thinking, ParentToolUseID: parent})
		case "tool_use":
			events = append(events, domain.ToolUse{
				ID:              block.ID,
				Name:            block.Name,
				Input:           block.Input,
				Action:          DescribeTool(block.Name, block.Input),
				ParentToolUseID: parent,
			})
		}
	}
	return events
}

func toolResults(blocks []contentBlock, parent string, metas []toolResultMeta) []domain.AgentEvent {
	notRun := map[string]domain.NotRunKind{}
	for _, meta := range metas {
		notRun[meta.ID] = notRunKind(meta)
	}
	var events []domain.AgentEvent
	for _, block := range blocks {
		if block.Type != "tool_result" {
			continue
		}
		events = append(events, domain.ToolResult{
			ToolUseID:       block.ToolUseID,
			IsError:         block.IsError,
			Text:            resultText(block.Content),
			ParentToolUseID: parent,
			NotRun:          notRun[block.ToolUseID],
		})
	}
	return events
}

// notRunKind reads Claude's reason for not running a call. "user-rejected"
// is what Claude reports for a call an interrupt stopped; a refused
// permission comes as "permission-rule" or, from subagents, only as a
// rejected decision.
func notRunKind(meta toolResultMeta) domain.NotRunKind {
	switch {
	case meta.PermissionDecision != nil && meta.PermissionDecision.Decision == "reject":
		return domain.NotRunDenied
	case meta.NonExecutionKind == "user-rejected":
		return domain.NotRunInterrupted
	case meta.NonExecutionKind != "":
		return domain.NotRunDenied
	}
	return ""
}

func addStructure(result *domain.ToolResult, raw json.RawMessage) {
	isObject := len(raw) > 0 && raw[0] == '{'
	if result.Kind == domain.ToolSubagent {
		if isObject {
			result.Subagent = subagentRun(raw)
		}
		return
	}
	var structured toolUseResult
	if isObject && json.Unmarshal(raw, &structured) == nil {
		switch {
		case structured.Stdout != nil:
			result.Command = &domain.CommandOutput{Stdout: *structured.Stdout, Stderr: structured.Stderr, Interrupted: structured.Interrupted}
		case structured.Type == "create" && structured.FilePath != "":
			result.Edit = &domain.FileEdit{Path: structured.FilePath, Created: true, Hunks: createdHunks(structured.Content)}
		case structured.StructuredPatch != nil && structured.FilePath != "":
			result.Edit = &domain.FileEdit{Path: structured.FilePath, Hunks: patchHunks(structured.StructuredPatch)}
		}
		return
	}
	if result.Kind == domain.ToolCommand && result.IsError {
		if exitCode, output, found := exitCodeOf(result.Text); found {
			result.Command = &domain.CommandOutput{ExitCode: exitCode}
			result.Text = output
		}
	}
}

func subagentRun(raw json.RawMessage) *domain.SubagentRun {
	var parsed agentResult
	if json.Unmarshal(raw, &parsed) != nil {
		return nil
	}
	run := &domain.SubagentRun{
		AgentType:    parsed.AgentType,
		Status:       parsed.Status,
		ToolUseCount: parsed.TotalToolUseCount,
		Duration:     time.Duration(parsed.TotalDurationMS) * time.Millisecond,
	}
	if parsed.WorktreePath != "" {
		run.Worktree = &domain.AgentWorktree{Path: parsed.WorktreePath, Branch: parsed.WorktreeBranch}
	}
	if parsed.HandbackReport != nil && parsed.HandbackReport.Text != "" {
		run.Report = parsed.HandbackReport.Text
	} else if len(parsed.Content) > 0 {
		run.Report = resultText(parsed.Content)
	}
	return run
}

// exitCodeOf reads the "Exit code N" line Claude puts before a failed
// command's merged output, and returns the output without it.
func exitCodeOf(text string) (int, string, bool) {
	firstLine, output, _ := strings.Cut(text, "\n")
	digits, found := strings.CutPrefix(firstLine, "Exit code ")
	if !found {
		return 0, "", false
	}
	exitCode, err := strconv.Atoi(digits)
	return exitCode, output, err == nil
}

func createdHunks(content string) []domain.Hunk {
	if content == "" {
		return nil
	}
	texts := strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	hunk := domain.Hunk{NewStart: 1, NewLines: len(texts)}
	for index, text := range texts {
		hunk.Lines = append(hunk.Lines, domain.DiffLine{Kind: domain.LineAdded, NewNo: index + 1, Text: text})
	}
	if !strings.HasSuffix(content, "\n") {
		hunk.Lines[len(hunk.Lines)-1].NoNewlineAtEnd = true
	}
	return []domain.Hunk{hunk}
}

// patchHunks numbers the lines of Claude's unified-diff hunks.
func patchHunks(patch []patchHunk) []domain.Hunk {
	hunks := make([]domain.Hunk, 0, len(patch))
	for _, source := range patch {
		hunk := domain.Hunk{OldStart: source.OldStart, OldLines: source.OldLines, NewStart: source.NewStart, NewLines: source.NewLines}
		oldNo, newNo := source.OldStart, source.NewStart
		for _, text := range source.Lines {
			if text == "" {
				continue
			}
			switch text[0] {
			case '+':
				hunk.Lines = append(hunk.Lines, domain.DiffLine{Kind: domain.LineAdded, NewNo: newNo, Text: text[1:]})
				newNo++
			case '-':
				hunk.Lines = append(hunk.Lines, domain.DiffLine{Kind: domain.LineRemoved, OldNo: oldNo, Text: text[1:]})
				oldNo++
			case ' ':
				hunk.Lines = append(hunk.Lines, domain.DiffLine{Kind: domain.LineContext, OldNo: oldNo, NewNo: newNo, Text: text[1:]})
				oldNo++
				newNo++
			case '\\':
				if len(hunk.Lines) > 0 {
					hunk.Lines[len(hunk.Lines)-1].NoNewlineAtEnd = true
				}
			}
		}
		hunks = append(hunks, hunk)
	}
	return hunks
}

// contentBlocks reads a message's content; plain text content holds no
// blocks the decoder cares about.
// localCommandOutput tells a replayed message that claude wrote itself,
// e.g. "Set model to …" after a set_model request, from one that was sent.
func localCommandOutput(message *message) bool {
	return message != nil && strings.HasPrefix(strings.TrimSpace(resultText(message.Content)), "<local-command-")
}

func contentBlocks(message *message) ([]contentBlock, error) {
	if message == nil || len(message.Content) == 0 || message.Content[0] != '[' {
		return nil, nil
	}
	var blocks []contentBlock
	if err := json.Unmarshal(message.Content, &blocks); err != nil {
		return nil, fmt.Errorf("unreadable agent message: %w", err)
	}
	return blocks, nil
}

// resultText keeps the text of a tool result, given as a string or as
// blocks of which only text blocks count.
func resultText(content json.RawMessage) string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return text
	}
	var blocks []contentBlock
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, block := range blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

type controlResponse struct {
	Type     string         `json:"type"`
	Response map[string]any `json:"response"`
}

func controlError(requestID, message string) controlResponse {
	return controlResponse{Type: "control_response", Response: map[string]any{
		"subtype": "error", "request_id": requestID, "error": message,
	}}
}

func controlSuccess(requestID string, response map[string]any) controlResponse {
	return controlResponse{Type: "control_response", Response: map[string]any{
		"subtype": "success", "request_id": requestID, "response": response,
	}}
}
