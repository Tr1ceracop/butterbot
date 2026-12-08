package cli

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type listedRepos struct{ port.Review }

func (listedRepos) Repos(context.Context) ([]domain.WorkspaceRepo, error) {
	return []domain.WorkspaceRepo{{Name: "api", Branch: "main"}, {Name: "web", Branch: "feat/x"}, {Name: "detached"}}, nil
}

func reviewCommand(t *testing.T, chat *recordingChat, reviewedFor *[]Settings) *cobra.Command {
	t.Helper()
	previous := isTerminal
	isTerminal = func(any) bool { return true }
	t.Cleanup(func() { isTerminal = previous })
	return New(func(context.Context, Settings) (port.Chat, error) {
		return chat, nil
	}, func(_ context.Context, settings Settings) (port.Review, error) {
		*reviewedFor = append(*reviewedFor, settings)
		return listedRepos{}, nil
	}, nil, listNoSessions, Build{}, []string{"claude"})
}

func TestReviewCommandStartsOnTheReview(t *testing.T) {
	runs := fakeTUI(t)
	chat := &recordingChat{opens: map[string]bool{"": true}}
	var reviewedFor []Settings
	command := reviewCommand(t, chat, &reviewedFor)
	command.SetArgs([]string{"review", "--dir", "/work", "--yolo", "api", "--", "--model", "haiku"})
	if err := command.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*runs) != 1 || !(*runs)[0].OpenReview || (*runs)[0].ReviewRepo != "api" || (*runs)[0].Review == nil {
		t.Fatalf("runs %+v", *runs)
	}
	if want := (port.ChatOptions{Yolo: true, AgentArgs: []string{"--model", "haiku"}}); !reflect.DeepEqual(withoutWarnings(chat.options), want) {
		t.Errorf("options %+v", chat.options)
	}
	if len(reviewedFor) != 1 || reviewedFor[0].Dir != "/work" {
		t.Errorf("review for %+v", reviewedFor)
	}

	*runs = nil
	command = reviewCommand(t, chat, &reviewedFor)
	command.SetArgs([]string{"review"})
	if err := command.ExecuteContext(context.Background()); err != nil || !(*runs)[0].OpenReview || (*runs)[0].ReviewRepo != "" {
		t.Errorf("without a repo: %v, runs %+v", err, *runs)
	}

	command = reviewCommand(t, chat, &reviewedFor)
	command.SetArgs([]string{"review", "api", "web"})
	command.SilenceErrors = true
	if err := command.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "one repo") {
		t.Errorf("two repos: %v", err)
	}

	*runs = nil
	command = reviewCommand(t, chat, &reviewedFor)
	command.SetArgs([]string{})
	if err := command.ExecuteContext(context.Background()); err != nil || (*runs)[0].OpenReview || (*runs)[0].Review == nil {
		t.Errorf("the chat: %v, runs %+v", err, *runs)
	}
}

func withoutWarnings(options port.ChatOptions) port.ChatOptions {
	options.Warnings = nil
	return options
}

func TestReviewCompletesRepos(t *testing.T) {
	var reviewedFor []Settings
	command := reviewCommand(t, &recordingChat{}, &reviewedFor)
	var output bytes.Buffer
	command.SetOut(&output)
	command.SetErr(io.Discard)
	command.SetArgs([]string{cobra.ShellCompRequestCmd, "review", "--dir", "/work", ""})
	if err := command.Execute(); err != nil {
		t.Fatal(err)
	}
	want := []string{"api\tmain", "web\tfeat/x", "detached", ":" + directiveText(cobra.ShellCompDirectiveNoFileComp)}
	if got := strings.Split(strings.TrimSpace(output.String()), "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("completions\n got %q\nwant %q", got, want)
	}
	if len(reviewedFor) != 1 || reviewedFor[0].Dir != "/work" {
		t.Errorf("listed for %+v", reviewedFor)
	}
}
