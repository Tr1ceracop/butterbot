package domain

type MCPStatus string

const (
	MCPConnected MCPStatus = "connected"
	// MCPPending is a server the agent is still connecting to.
	MCPPending   MCPStatus = "pending"
	MCPNeedsAuth MCPStatus = "needs-auth"
	MCPFailed    MCPStatus = "failed"
	MCPDisabled  MCPStatus = "disabled"
)

// MCPServer is an MCP server the agent knows, as it reports it now.
type MCPServer struct {
	Name   string
	Status MCPStatus
	// Scope is where the server is configured, e.g. "project" or "user", in
	// the agent's words.
	Scope     string
	Transport string
	// Version is what the server reports of itself once connected.
	Version string
	// Error is why a failed server failed.
	Error string
	Tools []string
}

// MCPSignIn is a sign-in the agent started for a server: the user opens URL.
type MCPSignIn struct {
	URL string
	// AwaitsRedirect tells that the agent waits for the browser's redirect
	// to a local port and connects the server on its own; otherwise the
	// server needs a reconnect once the user signed in.
	AwaitsRedirect bool
}
