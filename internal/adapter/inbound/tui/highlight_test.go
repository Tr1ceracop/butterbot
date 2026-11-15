package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestHighlightColoursBashAndJSON(t *testing.T) {
	command := `grep -rn "TODO" $HOME | wc -l # count`
	highlighted := highlight(command, languageBash)
	if ansi.Strip(highlighted) != command {
		t.Fatalf("text changed: %q", ansi.Strip(highlighted))
	}
	for _, token := range []string{`"TODO"`, "$HOME", "# count"} {
		if !strings.Contains(highlighted, "m"+token) {
			t.Errorf("%s not coloured: %q", token, highlighted)
		}
	}
	if !strings.Contains(highlight(`{"key": 1}`, languageJSON), "\x1b[") {
		t.Error("json not coloured")
	}
}

func TestPrettyJSONKeepsKeyOrder(t *testing.T) {
	indented, isJSON := prettyJSON(` {"b":1,"a":[true,null]} `)
	if !isJSON || indented != "{\n  \"b\": 1,\n  \"a\": [\n    true,\n    null\n  ]\n}" {
		t.Errorf("got %v %q", isJSON, indented)
	}
	for _, text := range []string{"plain text", "{not json", `"a string"`, "42"} {
		if _, isJSON := prettyJSON(text); isJSON {
			t.Errorf("%q taken as JSON", text)
		}
	}
}

func TestWrapStyledReopensColourOnWrappedLines(t *testing.T) {
	lines := wrapStyled("echo \x1b[32m\"hello world foo bar\"\x1b[0m done", 12)
	if len(lines) < 3 {
		t.Fatalf("not wrapped: %q", lines)
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, "\x1b[32m") {
			t.Errorf("colour not reopened: %q", line)
		}
	}
	if strings.HasPrefix(lines[0], "\x1b") || !strings.HasSuffix(lines[0], "\x1b[0m") {
		t.Errorf("first line: %q", lines[0])
	}
}

func TestWrapStyledCarriesOnlyTheOpenColour(t *testing.T) {
	lines := wrapStyled("\x1b[32m"+strings.Repeat("word ", 400)+"\x1b[0m", 10)
	for _, line := range lines {
		if !strings.HasPrefix(line, "\x1b[32m") || strings.Count(line, "\x1b[32m") != 1 {
			t.Fatalf("line %q", line)
		}
	}
}
