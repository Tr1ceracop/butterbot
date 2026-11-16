package domain

import "testing"

func TestFindModel(t *testing.T) {
	models := []AgentModel{
		{ID: "default", Resolved: "claude-opus-5-5", Name: "Default (recommended)"},
		{ID: "opus", Resolved: "claude-opus-5-5", Name: "Opus 5.5"},
		{ID: "sonnet", Resolved: "claude-sonnet-5-5", Name: "Sonnet 5.5"},
		{ID: "claude-haiku-4-5-20251001", Resolved: "claude-haiku-4-5-20251001", Name: "Haiku 4.5"},
	}
	for query, wantID := range map[string]string{
		"opus":                      "opus",
		"opus 5.5":                  "opus",
		"Opus-5.5":                  "opus",
		"claude-opus-5-5":           "opus",
		"sonnet 5.5":                "sonnet",
		"SONNET":                    "sonnet",
		"haiku 4.5":                 "claude-haiku-4-5-20251001",
		"claude-haiku-4-5-20251001": "claude-haiku-4-5-20251001",
	} {
		model, found := FindModel(models, query)
		if !found || model.ID != wantID {
			t.Errorf("FindModel(%q) = %q, %v; want %q", query, model.ID, found, wantID)
		}
	}
	for _, query := range []string{"", "gpt", "claude", "opus 4"} {
		if model, found := FindModel(models, query); found {
			t.Errorf("FindModel(%q) found %q", query, model.ID)
		}
	}
}
