package cli

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type noForges struct{ port.ForgeSettings }

func forgesCommand(t *testing.T, chat *recordingChat, settingsSeen *[]Settings) *cobra.Command {
	t.Helper()
	previous := isTerminal
	isTerminal = func(any) bool { return true }
	t.Cleanup(func() { isTerminal = previous })
	return New(func(context.Context, Settings) (port.Chat, error) {
		return chat, nil
	}, nil, func(_ context.Context, settings Settings) (port.ForgeSettings, error) {
		*settingsSeen = append(*settingsSeen, settings)
		return noForges{}, nil
	}, listNoSessions, Build{}, []string{"claude"})
}

func TestForgesCommandStartsOnTheForges(t *testing.T) {
	runs := fakeTUI(t)
	chat := &recordingChat{opens: map[string]bool{"": true}}
	var settingsSeen []Settings
	command := forgesCommand(t, chat, &settingsSeen)
	command.SetArgs([]string{"forges", "--dir", "/work", "--", "--model", "haiku"})
	if err := command.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*runs) != 1 || !(*runs)[0].OpenForges || (*runs)[0].Forges == nil || (*runs)[0].OpenReview {
		t.Fatalf("runs %+v", *runs)
	}
	if want := (port.ChatOptions{AgentArgs: []string{"--model", "haiku"}}); !reflect.DeepEqual(withoutWarnings(chat.options), want) {
		t.Errorf("options %+v", chat.options)
	}
	if len(settingsSeen) != 1 || settingsSeen[0].Dir != "/work" {
		t.Errorf("forges for %+v", settingsSeen)
	}

	*runs = nil
	command = forgesCommand(t, chat, &settingsSeen)
	command.SetArgs([]string{})
	if err := command.ExecuteContext(context.Background()); err != nil || (*runs)[0].OpenForges || (*runs)[0].Forges == nil {
		t.Errorf("the chat offers :forges: %v, runs %+v", err, *runs)
	}

	command = forgesCommand(t, chat, &settingsSeen)
	command.SetArgs([]string{"forges", "extra"})
	command.SilenceErrors = true
	if err := command.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "no arguments") {
		t.Errorf("an argument: %v", err)
	}
}
