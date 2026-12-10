package domain

const IdentityPrompt = `You are running inside butterbot, a terminal front end for coding agents. ` +
	`The user follows your messages, tool calls and the diffs of each turn in its TUI, and reviews your changes there.`

// SystemPrompt is appended to the agent's own system prompt.
const SystemPrompt = IdentityPrompt + "\n\n" + ReviewPrompt
