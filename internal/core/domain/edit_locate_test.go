package domain

import (
	"fmt"
	"strings"
	"testing"
)

// hunkText writes hunks the way a unified diff does, with line numbers.
func hunkText(hunks []Hunk) string {
	var text strings.Builder
	for _, hunk := range hunks {
		fmt.Fprintf(&text, "@@ -%d,%d +%d,%d @@\n", hunk.OldStart, hunk.OldLines, hunk.NewStart, hunk.NewLines)
		for _, line := range hunk.Lines {
			marker := map[DiffLineKind]string{LineContext: " ", LineAdded: "+", LineRemoved: "-"}[line.Kind]
			fmt.Fprintf(&text, "%s%d/%d %s\n", marker, line.OldNo, line.NewNo, line.Text)
		}
	}
	return text.String()
}

func TestLocateEditsFindsTheReplacedLine(t *testing.T) {
	content := "one\ntwo\nthree\nfour BETA four\nfive\nsix\nseven\neight\n"
	edit, found := LocateEdits("/w/notes.txt", content, []TextEdit{{Old: "beta", New: "BETA"}})
	if !found {
		t.Fatal("not found")
	}
	want := "@@ -1,7 +1,7 @@\n 1/1 one\n 2/2 two\n 3/3 three\n-4/0 four beta four\n+0/4 four BETA four\n 5/5 five\n 6/6 six\n 7/7 seven\n"
	if got := hunkText(edit.Hunks); got != want {
		t.Errorf("hunks\n%s\nwant\n%s", got, want)
	}
	if edit.Path != "/w/notes.txt" || edit.Created {
		t.Errorf("edit %+v", edit)
	}
}

func TestLocateEditsReplaceAllKeepsLineNumbersApart(t *testing.T) {
	var lines []string
	for index := 1; index <= 20; index++ {
		lines = append(lines, fmt.Sprintf("line %d", index))
	}
	lines[1], lines[17] = "GAMMA", "GAMMA"
	content := strings.Join(lines, "\n") + "\n"
	edit, found := LocateEdits("f", content, []TextEdit{{Old: "gamma\nextra", New: "GAMMA", ReplaceAll: true}})
	if !found || len(edit.Hunks) != 2 {
		t.Fatalf("found %v, hunks\n%s", found, hunkText(edit.Hunks))
	}
	second := edit.Hunks[1]
	if second.NewStart != 15 || second.OldStart != 16 {
		t.Errorf("second hunk starts -%d +%d", second.OldStart, second.NewStart)
	}
	if got := hunkText(edit.Hunks[1:]); !strings.Contains(got, "-19/0 gamma\n-20/0 extra\n+0/18 GAMMA\n 21/19 line 19") {
		t.Errorf("second hunk\n%s", got)
	}
}

func TestLocateEditsMergesNearbyChanges(t *testing.T) {
	content := "a\nX\nb\nX\nc\n"
	edit, found := LocateEdits("f", content, []TextEdit{{Old: "x", New: "X", ReplaceAll: true}})
	if !found || len(edit.Hunks) != 1 {
		t.Fatalf("found %v, hunks\n%s", found, hunkText(edit.Hunks))
	}
	want := "@@ -1,5 +1,5 @@\n 1/1 a\n-2/0 x\n+0/2 X\n 3/3 b\n-4/0 x\n+0/4 X\n 5/5 c\n"
	if got := hunkText(edit.Hunks); got != want {
		t.Errorf("hunks\n%s\nwant\n%s", got, want)
	}
}

func TestLocateEditsKeepsUnchangedLinesOfAMultilineEditAsContext(t *testing.T) {
	content := "func f() {\n\treturn 2\n}\n"
	edit, found := LocateEdits("f", content, []TextEdit{{Old: "func f() {\n\treturn 1\n}", New: "func f() {\n\treturn 2\n}"}})
	if !found {
		t.Fatal("not found")
	}
	want := "@@ -1,3 +1,3 @@\n 1/1 func f() {\n-2/0 \treturn 1\n+0/2 \treturn 2\n 3/3 }\n"
	if got := hunkText(edit.Hunks); got != want {
		t.Errorf("hunks\n%s\nwant\n%s", got, want)
	}
}

func TestLocateEditsFailsWithoutNewText(t *testing.T) {
	for name, edits := range map[string][]TextEdit{
		"empty new":   {{Old: "gone", New: ""}},
		"not in file": {{Old: "a", New: "zzz"}},
		"one missing": {{Old: "a", New: "one"}, {Old: "b", New: "zzz"}},
	} {
		if _, found := LocateEdits("f", "one\ntwo\n", edits); found {
			t.Errorf("%s: found", name)
		}
	}
}

func TestLocateEditsMarksAMissingFinalNewline(t *testing.T) {
	edit, found := LocateEdits("f", "a\nB", []TextEdit{{Old: "b", New: "B"}})
	if !found {
		t.Fatal("not found")
	}
	lines := edit.Hunks[0].Lines
	if last := lines[len(lines)-1]; last.Text != "B" || !last.NoNewlineAtEnd {
		t.Errorf("last line %+v", last)
	}
}

func TestWrittenFileIsAllAdded(t *testing.T) {
	edit := WrittenFile("/w/new.txt", "one\ntwo\n")
	if !edit.Created || hunkText(edit.Hunks) != "@@ -0,0 +1,2 @@\n+0/1 one\n+0/2 two\n" {
		t.Errorf("edit %+v\n%s", edit, hunkText(edit.Hunks))
	}
}
