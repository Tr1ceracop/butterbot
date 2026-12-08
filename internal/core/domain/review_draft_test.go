package domain

import (
	"errors"
	"testing"
)

func TestNewDraftCommentAnchorsOnTheLastLinesSide(t *testing.T) {
	unchanged2 := DiffLine{Kind: LineContext, OldNo: 2, NewNo: 2}
	removed3 := DiffLine{Kind: LineRemoved, OldNo: 3}
	removed4 := DiffLine{Kind: LineRemoved, OldNo: 4}
	added3 := DiffLine{Kind: LineAdded, NewNo: 3}
	added4 := DiffLine{Kind: LineAdded, NewNo: 4}
	cases := map[string]struct {
		lines []DiffLine
		want  DraftComment
	}{
		"one added line":          {[]DiffLine{added3}, DraftComment{Side: SideNew, Line: 3}},
		"context and added lines": {[]DiffLine{unchanged2, added3, added4}, DraftComment{Side: SideNew, StartLine: 2, Line: 4}},
		"context and removed":     {[]DiffLine{unchanged2, removed3, removed4}, DraftComment{Side: SideOld, StartLine: 2, Line: 4}},
		"removed then added":      {[]DiffLine{removed3, added3, added4}, DraftComment{Side: SideNew, Line: 4}},
		"added then removed":      {[]DiffLine{added3, removed4}, DraftComment{Side: SideOld, Line: 4}},
	}
	for name, testCase := range cases {
		got, err := NewDraftComment("a.go", testCase.lines, "body")
		testCase.want.Path, testCase.want.Body = "a.go", "body"
		if err != nil || got != testCase.want {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, testCase.want)
		}
	}
	if _, err := NewDraftComment("a.go", nil, "body"); !errors.Is(err, ErrInvalidSelection) {
		t.Errorf("no lines: %v", err)
	}
}

func TestStaleDraftIsOneWrittenOnAnotherHead(t *testing.T) {
	cases := map[string]struct {
		draft ReviewDraft
		stale bool
	}{
		"kept by the forge":       {ReviewDraft{}, false},
		"written on the head":     {ReviewDraft{HeadSHA: "head"}, false},
		"written on an older one": {ReviewDraft{HeadSHA: "old"}, true},
	}
	for name, testCase := range cases {
		if got := testCase.draft.Stale("head"); got != testCase.stale {
			t.Errorf("%s: Stale() = %v", name, got)
		}
	}
}
