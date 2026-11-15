package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	glamouransi "charm.land/glamour/v2/ansi"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/formatters"
	"github.com/alecthomas/chroma/v2/lexers"
)

const (
	languageBash = "bash"
	languageJSON = "json"
)

// codeStyle is the markdown code blocks' palette, so tool details colour
// code the same way replies do.
var codeStyle = func() *chroma.Style {
	entries := chroma.StyleEntries{chroma.NameVariable: chromaMagenta}
	for tokenType, primitive := range map[chroma.TokenType]glamouransi.StylePrimitive{
		chroma.Error:               chromaANSI.Error,
		chroma.Comment:             chromaANSI.Comment,
		chroma.CommentPreproc:      chromaANSI.CommentPreproc,
		chroma.Keyword:             chromaANSI.Keyword,
		chroma.KeywordReserved:     chromaANSI.KeywordReserved,
		chroma.KeywordNamespace:    chromaANSI.KeywordNamespace,
		chroma.KeywordType:         chromaANSI.KeywordType,
		chroma.Operator:            chromaANSI.Operator,
		chroma.NameBuiltin:         chromaANSI.NameBuiltin,
		chroma.NameTag:             chromaANSI.NameTag,
		chroma.NameAttribute:       chromaANSI.NameAttribute,
		chroma.NameDecorator:       chromaANSI.NameDecorator,
		chroma.NameFunction:        chromaANSI.NameFunction,
		chroma.LiteralNumber:       chromaANSI.LiteralNumber,
		chroma.LiteralString:       chromaANSI.LiteralString,
		chroma.LiteralStringEscape: chromaANSI.LiteralStringEscape,
	} {
		var attributes []string
		if primitive.Color != nil {
			attributes = append(attributes, *primitive.Color)
		}
		if primitive.Italic != nil && *primitive.Italic {
			attributes = append(attributes, "italic")
		}
		if primitive.Bold != nil && *primitive.Bold {
			attributes = append(attributes, "bold")
		}
		entries[tokenType] = strings.Join(attributes, " ")
	}
	return chroma.MustNewStyle("butterbot", entries)
}()

// highlight colours source as language; source comes back as is when
// chroma fails.
func highlight(source, language string) string {
	lexer := lexers.Get(language)
	if lexer == nil {
		return source
	}
	tokens, err := chroma.Coalesce(lexer).Tokenise(nil, source)
	if err != nil {
		return source
	}
	var rendered strings.Builder
	if err := formatters.Get("terminal16").Format(&rendered, codeStyle, tokens); err != nil {
		return source
	}
	return strings.TrimRight(rendered.String(), "\n")
}

// cachedHighlight keeps a highlighting per call and section: chroma is too
// slow for a 64 KB output on every redraw.
func (chatModel model) cachedHighlight(callID, section, source, language string) string {
	key := fmt.Sprintf("%s@%s@%s@%d", callID, section, language, len(source))
	if rendered, cached := chatModel.markdown[key]; cached {
		return rendered
	}
	rendered := highlight(source, language)
	chatModel.markdown[key] = rendered
	return rendered
}

// prettyJSON indents a JSON object or array the way jq does, keeping its
// key order.
func prettyJSON(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, []byte(trimmed), "", "  "); err != nil {
		return "", false
	}
	return indented.String(), true
}

// jsonBlock renders text as highlighted, indented JSON when it is a JSON
// object or array.
func (chatModel model) jsonBlock(callID, section, text string, width int) ([]string, bool) {
	indented, isJSON := prettyJSON(text)
	if !isJSON {
		return nil, false
	}
	return wrapStyled(chatModel.cachedHighlight(callID, section, indented, languageJSON), width), true
}

var sgrPattern = regexp.MustCompile("\x1b\\[[0-9;]*m")

// wrapStyled wraps highlighted text to width and reopens on each wrapped
// line the colour the line before left open, which ansi.Wrap does not.
func wrapStyled(text string, width int) []string {
	lines := wrapText(text, width)
	openStyle := ""
	for index, line := range lines {
		carried := openStyle
		for _, sequence := range sgrPattern.FindAllString(line, -1) {
			if sequence == "\x1b[0m" || sequence == "\x1b[m" {
				openStyle = ""
			} else {
				openStyle += sequence
			}
		}
		if openStyle != "" {
			line += "\x1b[0m"
		}
		lines[index] = carried + line
	}
	return lines
}
