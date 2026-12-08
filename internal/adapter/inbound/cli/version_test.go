package cli

import (
	"bytes"
	"context"
	"runtime/debug"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestVersionFlagPrintsTheLinkedVersion(t *testing.T) {
	opened := false
	command := New(func(context.Context, Settings) (port.Chat, error) {
		opened = true
		return nil, nil
	}, nil, nil, listNoSessions, Build{Version: "v1.2.3"}, []string{"claude"})
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetArgs([]string{"--version"})
	if err := command.ExecuteContext(context.Background()); err != nil || opened {
		t.Fatalf("err %v, opened %v", err, opened)
	}
	if firstLine, _, _ := strings.Cut(output.String(), "\n"); firstLine != "butterbot v1.2.3" {
		t.Errorf("output %q", output.String())
	}
}

func TestVersionText(t *testing.T) {
	stamped := func(mainVersion string, settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{GoVersion: "go1.26.7", Main: debug.Module{Version: mainVersion}, Settings: settings}
	}
	revision := debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef0123"}
	timestamp := debug.BuildSetting{Key: "vcs.time", Value: "2026-11-14T10:00:00Z"}
	modified := debug.BuildSetting{Key: "vcs.modified", Value: "true"}
	for _, testCase := range []struct {
		name    string
		version string
		commit  string
		info    *debug.BuildInfo
		want    string
	}{
		{"linked", "v1.2.3", "", stamped("(devel)", revision, timestamp),
			"butterbot v1.2.3\n  commit:  0123456789abcdef0123\n  date:    2026-11-14T10:00:00Z\n  go:      go1.26.7\n"},
		{"go install", devVersion, "", stamped("v1.2.3"), "butterbot v1.2.3\n  go:      go1.26.7\n"},
		{"go build", devVersion, "", stamped("(devel)", revision, modified),
			"butterbot 0123456789ab-dirty\n  commit:  0123456789abcdef0123\n  go:      go1.26.7\n"},
		{"nix build", "v0.1.0", "abcdef", stamped("(devel)"),
			"butterbot v0.1.0\n  commit:  abcdef\n  go:      go1.26.7\n"},
		{"no build info", devVersion, "", nil, "butterbot (dev)\n"},
	} {
		if got := versionText(Build{Version: testCase.version, Commit: testCase.commit}, testCase.info); got != testCase.want {
			t.Errorf("%s: %q", testCase.name, got)
		}
	}
}
