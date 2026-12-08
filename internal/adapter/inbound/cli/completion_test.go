package cli

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func complete(t *testing.T, args ...string) (lines []string, listedFor []Settings) {
	t.Helper()
	used := time.Date(2026, 11, 17, 14, 3, 0, 0, time.Local)
	listSessions := func(_ context.Context, settings Settings) ([]domain.SessionSummary, error) {
		listedFor = append(listedFor, settings)
		return []domain.SessionSummary{
			{ID: "bbbb-2", LastUsed: used, Turns: 3, FirstMessage: "fix the bug\nplease", InUse: true},
			{ID: "aaaa-1", LastUsed: used, Turns: 0},
		}, nil
	}
	command := New(func(context.Context, Settings) (port.Chat, error) {
		t.Error("completion opened a chat")
		return nil, errStop
	}, nil, nil, listSessions, Build{}, []string{"claude"})
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(io.Discard)
	command.SetArgs(append([]string{cobra.ShellCompRequestCmd}, args...))
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(output.String()), "\n"), listedFor
}

func TestSessionFlagCompletesSessionIDs(t *testing.T) {
	wantDirective := ":" + directiveText(cobra.ShellCompDirectiveNoFileComp|cobra.ShellCompDirectiveKeepOrder)
	for _, args := range [][]string{{"-s", ""}, {"--session", ""}, {"--session="}, {"--dir", "/work", "-s", ""}} {
		lines, listedFor := complete(t, args...)
		want := []string{"bbbb-2\tNov 17 14:03 · 3 turns · fix the bug · open", "aaaa-1\tNov 17 14:03 · 0 turns", wantDirective}
		if strings.Join(lines, "\n") != strings.Join(want, "\n") {
			t.Errorf("%q:\n got %q\nwant %q", args, lines, want)
		}
		if args[0] == "--dir" && (len(listedFor) != 1 || listedFor[0].Dir != "/work") {
			t.Errorf("listed for %+v, want --dir /work", listedFor)
		}
	}

	lines, _ := complete(t, "-s", "aa")
	if lines[0] != "aaaa-1\tNov 17 14:03 · 0 turns" || len(lines) != 2 {
		t.Errorf("prefix: %q", lines)
	}
}

func TestOnlySessionFlagCompletesSessions(t *testing.T) {
	for _, args := range [][]string{{""}, {"-s", "aaaa-1", ""}} {
		if lines, listedFor := complete(t, args...); len(listedFor) != 0 || strings.Contains(strings.Join(lines, "\n"), "aaaa-1\t") {
			t.Errorf("%q completed sessions: %q", args, lines)
		}
	}
}

func TestCompletionPrintsScripts(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		command := New(nil, nil, nil, listNoSessions, Build{}, []string{"claude"})
		var output bytes.Buffer
		command.SetOut(&output)
		command.SetArgs([]string{"completion", shell})
		if err := command.Execute(); err != nil {
			t.Fatalf("%s: %v", shell, err)
		}
		if !strings.Contains(output.String(), "butterbot") {
			t.Errorf("%s script lacks the command name", shell)
		}
	}
}

func directiveText(directive cobra.ShellCompDirective) string {
	return strconv.Itoa(int(directive))
}
