package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

const markdownReply = "## Plan\n\nSome **bold** text that is long enough to be wrapped at the transcript width.\n\n- first\n- second\n\n```go\nfunc main() {\n\tprintln(\"hi\")\n}\n```"

func TestRendersMarkdown(t *testing.T) {
	rendered := renderMarkdown(markdownReply, 40)
	plain := ansi.Strip(rendered)
	for _, want := range []string{"Plan\n", "Some bold text", "• first\n• second", "  func main() {\n      println(\"hi\")\n  }"} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered markdown lacks %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "##") || strings.Contains(plain, "**") || strings.Contains(plain, "```") {
		t.Errorf("markdown syntax left in:\n%s", plain)
	}
	lines := strings.Split(rendered, "\n")
	if ansi.Strip(lines[0]) == "" || ansi.Strip(lines[len(lines)-1]) == "" {
		t.Errorf("blank padding around the reply: %q", plain)
	}
	for _, line := range lines {
		if width := ansi.StringWidth(line); width > 40 {
			t.Errorf("line wider than 40 cells (%d): %q", width, ansi.Strip(line))
		}
		if strings.HasSuffix(ansi.Strip(line), " ") {
			t.Errorf("trailing space: %q", ansi.Strip(line))
		}
	}
	if !strings.Contains(rendered, "\x1b[") {
		t.Error("no styling in rendered markdown")
	}
}

func TestStreamingStaysPlainUntilTheReplyIsComplete(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	chatModel = apply(chatModel,
		domain.TurnStarted{Index: 1},
		domain.ReplyStreamed{Text: "## Plan\n\n- **first**"},
	)
	if view := plainView(chatModel); !strings.Contains(view, "## Plan") || !strings.Contains(view, "- **first**") {
		t.Errorf("streamed text not shown plain:\n%s", view)
	}

	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.AgentReply{Text: "## Plan\n\n- **first**"}})
	view := plainView(chatModel)
	if strings.Contains(view, "##") || strings.Contains(view, "**") || !strings.Contains(view, "• first") {
		t.Errorf("finished reply not rendered as markdown:\n%s", view)
	}
}

func TestRenderCacheFollowsWidth(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.AgentReply{Text: markdownReply}})
	reply := &chatModel.transcript.items[0]
	contentWidth := 80 - 2*chatMargin
	if reply.renderedWidth != contentWidth {
		t.Fatalf("reply not cached at width %d: %d", contentWidth, reply.renderedWidth)
	}
	reply.rendered = "cached"
	if rendered, _ := chatModel.transcript.render("", contentWidth, "", -1); rendered != "cached" {
		t.Errorf("cache not used: %q", rendered)
	}

	updated, _ := chatModel.Update(tea.WindowSizeMsg{Width: 30, Height: 30})
	chatModel = updated.(model)
	reply = &chatModel.transcript.items[0]
	contentWidth = 30 - 2*chatMargin
	if reply.renderedWidth != contentWidth || reply.rendered == "cached" {
		t.Fatalf("width change did not re-render: width %d, %q", reply.renderedWidth, reply.rendered)
	}
	for _, line := range strings.Split(reply.rendered, "\n") {
		if width := ansi.StringWidth(line); width > contentWidth {
			t.Errorf("line wider than %d cells (%d): %q", contentWidth, width, ansi.Strip(line))
		}
	}
}

func TestRenderCacheDropsGroupOnResult(t *testing.T) {
	chatModel := newTestModel(&fakeChat{})
	chatModel = apply(chatModel,
		domain.EntryAdded{Entry: claudeCall("t1", "Bash", nil)},
		domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "t1"}},
		domain.EntryAdded{Entry: claudeCall("t2", "Bash", nil)},
	)
	if cached := chatModel.transcript.items[0].rendered; strings.Contains(ansi.Strip(cached), "✗") {
		t.Fatalf("failure shown before it arrived: %q", cached)
	}

	chatModel = apply(chatModel, domain.EntryAdded{Entry: domain.ToolFinished{ToolUseID: "t2", IsError: true}})
	if cached := ansi.Strip(chatModel.transcript.items[0].rendered); !strings.Contains(cached, "Ran 2 commands ✗") {
		t.Errorf("group not re-rendered with its result: %q", cached)
	}
}
