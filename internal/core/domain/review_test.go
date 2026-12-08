package domain

import (
	"errors"
	"strings"
	"testing"
)

var reviewedFile = FileDiff{Repo: "api", OldPath: "x.go", NewPath: "x.go", Hunks: []Hunk{
	{OldStart: 40, OldLines: 3, NewStart: 41, NewLines: 3, Lines: []DiffLine{
		{Kind: LineContext, OldNo: 40, NewNo: 41, Text: "func foo() {"},
		{Kind: LineRemoved, OldNo: 41, Text: "\treturn nil"},
		{Kind: LineAdded, NewNo: 42, Text: "\tif err := bar(); err != nil {"},
		{Kind: LineAdded, NewNo: 43, Text: "\t\treturn err"},
	}},
	{OldStart: 90, OldLines: 1, NewStart: 92, NewLines: 0, Lines: []DiffLine{
		{Kind: LineRemoved, OldNo: 90, Text: "// gone"},
	}},
}}

func TestNewReviewComment(t *testing.T) {
	comment, err := NewReviewComment(reviewedFile, 3, "abc", 1, 3, " Explain these lines. ")
	if err != nil {
		t.Fatal(err)
	}
	if comment.Repo != "api" || comment.Path != "x.go" || comment.Turn != 3 || comment.Snapshot != "abc" || len(comment.Excerpt) != 3 {
		t.Errorf("comment %+v", comment)
	}
	if newLines, removedLines := comment.LineRanges(); newLines != "42-43" || removedLines != "41" {
		t.Errorf("ranges %q %q", newLines, removedLines)
	}
	acrossHunks, err := NewReviewComment(reviewedFile, 0, "", 3, 4, "")
	if err != nil {
		t.Fatal(err)
	}
	if newLines, removedLines := acrossHunks.LineRanges(); newLines != "43" || removedLines != "90" {
		t.Errorf("ranges across hunks %q %q", newLines, removedLines)
	}
	for _, bounds := range [][2]int{{-1, 0}, {2, 1}, {0, 5}} {
		if _, err := NewReviewComment(reviewedFile, 0, "", bounds[0], bounds[1], ""); !errors.Is(err, ErrInvalidSelection) {
			t.Errorf("%v: %v", bounds, err)
		}
	}
}

func TestRenderForAgent(t *testing.T) {
	first, _ := NewReviewComment(reviewedFile, 3, "abc", 0, 3, "Explain these lines.")
	first.ID = "c3-1"
	second, _ := NewReviewComment(FileDiff{Repo: "web", NewPath: `a "q".ts`, Status: FileAdded, Hunks: []Hunk{
		{NewStart: 1, NewLines: 1, Lines: []DiffLine{{Kind: LineAdded, NewNo: 1, Text: "x"}}},
	}}, 0, "", 0, 0, "Why?")
	second.ID = "c3-2"

	want := `<review_comment id="c3-1" repo="api" file="x.go" lines="41-43" removed_lines="41" turn="3">
<hunk>
  41 | func foo() {
- 41 | 	return nil
+ 42 | 	if err := bar(); err != nil {
+ 43 | 		return err
</hunk>
Explain these lines.
</review_comment>

<review_comment id="c3-2" repo="web" file="a &quot;q&quot;.ts" lines="1">
<hunk>
+ 1 | x
</hunk>
Why?
</review_comment>

Please keep it short.
`
	if got := RenderForAgent([]ReviewComment{first, second}, " Please keep it short. "); got != want {
		t.Errorf("rendered\n%s\nwant\n%s", got, want)
	}
	if got := RenderForAgent(nil, "just text"); got != "just text\n" {
		t.Errorf("text only %q", got)
	}
}

func TestRenderForAgentNamesTheReviewedCommits(t *testing.T) {
	onCommit, _ := NewReviewComment(reviewedFile, 0, "", 2, 2, "Why?")
	onCommit.Commits = CommitRange{From: "aaa", To: "bbb", Single: true}
	onBranch, _ := NewReviewComment(reviewedFile, 0, "", 2, 2, "Why?")
	onBranch.Commits = CommitRange{From: "base", To: "head"}

	for _, test := range []struct {
		comment ReviewComment
		want    string
	}{
		{onCommit, `<review_comment repo="api" file="x.go" lines="42" commit="bbb">`},
		{onBranch, `<review_comment repo="api" file="x.go" lines="42" range="base..head">`},
	} {
		rendered := RenderForAgent([]ReviewComment{test.comment}, "")
		if opening, _, _ := strings.Cut(rendered, "\n"); opening != test.want {
			t.Errorf("opening %q, want %q", opening, test.want)
		}
	}
	for _, attribute := range []string{"commit", "range", "git"} {
		if !strings.Contains(ReviewPrompt, attribute) {
			t.Errorf("the prompt does not explain %s", attribute)
		}
	}
}
