package domain

// ToolKind is what a tool call does, whatever the agent calls the tool.
type ToolKind string

const (
	ToolRead      ToolKind = "read"
	ToolEdit      ToolKind = "edit"
	ToolWrite     ToolKind = "write"
	ToolCommand   ToolKind = "command"
	ToolSearch    ToolKind = "search"
	ToolFetch     ToolKind = "fetch"
	ToolWebSearch ToolKind = "web_search"
	ToolSubagent  ToolKind = "subagent"
	ToolMCP       ToolKind = "mcp"
	ToolQuestion  ToolKind = "question"
	// ToolReview is a call of the review tools butterbot offers the agent;
	// the chat shows it as the thread it changed.
	ToolReview ToolKind = "review"
	ToolOther  ToolKind = "other"
)

// ToolAction is a tool call's input read by the agent's adapter. Kind is
// always set; the field of the kind may be nil when the input lacks it.
type ToolAction struct {
	Kind ToolKind
	// Path is the file a read, edit or write works on, or where a search looks.
	Path     string
	Lines    *LineRange
	Command  *CommandCall
	Search   *SearchCall
	Web      *WebCall
	Change   *ProposedChange
	Subagent *SubagentCall
	MCP      *MCPCall
	Question *QuestionCall
}

// LineRange is the part of a file a read asks for; zero fields are open.
type LineRange struct {
	Offset int
	Limit  int
}

type CommandCall struct {
	Command     string
	Description string
	WorkDir     string
}

// SearchCall's Filters are further options by name, e.g. a file glob.
type SearchCall struct {
	Pattern string
	Filters map[string]string
}

// WebCall holds a fetch's URL or a web search's query.
type WebCall struct {
	URL   string
	Query string
}

// ProposedChange is what an edit or write asks for: replacements of text
// in the file, or the whole new content of a write.
type ProposedChange struct {
	Edits   []TextEdit
	Content string
}

// TextEdit replaces Old with New once, or every Old with ReplaceAll.
type TextEdit struct {
	Old        string
	New        string
	ReplaceAll bool
}

type SubagentCall struct {
	AgentType   string
	Description string
	Prompt      string
	Background  bool
	// OwnWorktree asks for a worktree of the subagent's own instead of the
	// workspace.
	OwnWorktree bool `json:",omitempty"`
}

type MCPCall struct {
	Server string
	Tool   string
}

// QuestionCall asks the user to choose; the choices go back to the agent
// as the permission decision's Answers.
type QuestionCall struct {
	Questions []Question
}

type Question struct {
	// Header is a short label for the question.
	Header      string
	Text        string
	Options     []QuestionOption
	MultiSelect bool
}

type QuestionOption struct {
	Label       string
	Description string
}
