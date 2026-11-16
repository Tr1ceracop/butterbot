package domain

import "strings"

// AgentModel is a model the agent offers. ID is what selects it, e.g.
// "opus"; Resolved is the model it stands for, e.g. "claude-opus-5-5".
type AgentModel struct {
	ID          string
	Resolved    string
	Name        string
	Description string
}

// FindModel finds the model a user names by its ID, name or resolved
// model, ignoring case, punctuation and a "claude" prefix, so "opus 5.5"
// finds "Opus 5.5". An exact ID wins, then a name, then a resolved model.
func FindModel(models []AgentModel, query string) (AgentModel, bool) {
	for _, model := range models {
		if model.ID == query {
			return model, true
		}
	}
	wanted := modelKey(query)
	if wanted == "" {
		return AgentModel{}, false
	}
	for _, field := range []func(AgentModel) string{
		func(model AgentModel) string { return model.ID },
		func(model AgentModel) string { return model.Name },
		func(model AgentModel) string { return model.Resolved },
	} {
		for _, model := range models {
			if modelKey(field(model)) == wanted {
				return model, true
			}
		}
	}
	return AgentModel{}, false
}

func modelKey(name string) string {
	var key strings.Builder
	for _, character := range strings.ToLower(name) {
		if (character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') {
			key.WriteRune(character)
		}
	}
	return strings.TrimPrefix(key.String(), "claude")
}
