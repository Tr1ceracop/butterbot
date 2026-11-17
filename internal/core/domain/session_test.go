package domain

import (
	"errors"
	"testing"
)

func TestFindSession(t *testing.T) {
	sessions := []SessionSummary{{ID: "abc-1"}, {ID: "abc-12"}, {ID: "def-9"}}
	for id, want := range map[string]string{"abc-1": "abc-1", "abc-12": "abc-12", "def": "def-9"} {
		found, err := FindSession(sessions, id)
		if err != nil || found.ID != want {
			t.Errorf("FindSession(%q) = %q, %v; want %q", id, found.ID, err, want)
		}
	}
	for id, wantErr := range map[string]error{"abc": ErrAmbiguousSession, "xyz": ErrNoSuchSession, "": ErrNoSuchSession} {
		if _, err := FindSession(sessions, id); !errors.Is(err, wantErr) {
			t.Errorf("FindSession(%q) error = %v, want %v", id, err, wantErr)
		}
	}
}
