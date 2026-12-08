package domain

import (
	"errors"
	"testing"
	"time"
)

func TestValidateForges(t *testing.T) {
	valid := []ForgeEntry{
		{Host: "git.example", Type: ForgeForgejo, TokenSource: TokenFromEnv},
		{Host: "localhost:3000", Type: ForgeForgejo, URL: "http://localhost:3000", TokenSource: TokenPlain, TokenValue: "t"},
		{Host: "work-gitlab", Type: ForgeGitLab, URL: "https://gitlab.example", TokenSource: TokenFromCommand, TokenValue: "glab config get token"},
	}
	if err := ValidateForges(valid); err != nil {
		t.Fatal(err)
	}
	invalid := map[string]ForgeEntry{
		"no host":         {Type: ForgeGitLab, TokenSource: TokenFromEnv},
		"host with path":  {Host: "git.example/x", Type: ForgeGitLab, TokenSource: TokenFromEnv},
		"no type":         {Host: "a", TokenSource: TokenFromEnv},
		"empty token":     {Host: "a", Type: ForgeGitLab, TokenSource: TokenPlain, TokenValue: " "},
		"empty command":   {Host: "a", Type: ForgeGitLab, TokenSource: TokenFromCommand},
		"env with value":  {Host: "a", Type: ForgeGitLab, TokenSource: TokenFromEnv, TokenValue: "t"},
		"no token source": {Host: "a", Type: ForgeGitLab},
		"bad url":         {Host: "a", Type: ForgeGitLab, TokenSource: TokenFromEnv, URL: "ftp://a"},
	}
	for name, entry := range invalid {
		if err := ValidateForges([]ForgeEntry{entry}); !errors.Is(err, ErrInvalidForge) {
			t.Errorf("%s: %v", name, err)
		}
	}
	twice := []ForgeEntry{valid[0], {Host: "GIT.example", Type: ForgeGitLab, TokenSource: TokenFromEnv}}
	if err := ValidateForges(twice); !errors.Is(err, ErrInvalidForge) {
		t.Errorf("listed twice: %v", err)
	}
}

func TestForgeAccessSeverity(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		access ForgeAccess
		want   ForgeAccessSeverity
	}{
		{ForgeAccess{Outcome: AccessCanPost}, AccessGood},
		{ForgeAccess{Outcome: AccessCanPost, ExpiresAt: now.AddDate(0, 1, 0)}, AccessGood},
		{ForgeAccess{Outcome: AccessCanPost, ExpiresAt: now.AddDate(0, 0, 13)}, AccessWarning},
		{ForgeAccess{Outcome: AccessTokenValid, ExpiresAt: now.AddDate(0, 0, 2)}, AccessWarning},
		{ForgeAccess{Outcome: AccessReadOnly}, AccessWarning},
		{ForgeAccess{Outcome: AccessNoToken}, AccessBad},
		{ForgeAccess{Outcome: AccessTokenRejected}, AccessBad},
		{ForgeAccess{Outcome: AccessFailed}, AccessBad},
	}
	for _, testCase := range cases {
		if got := testCase.access.Severity(now); got != testCase.want {
			t.Errorf("%+v: %v, want %v", testCase.access, got, testCase.want)
		}
	}
}
