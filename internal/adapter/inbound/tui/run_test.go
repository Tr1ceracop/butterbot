package tui

import (
	"errors"
	"fmt"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestWithoutExitErrorsKeepsOtherErrors(t *testing.T) {
	exit := fmt.Errorf("agent: %w", &port.ExitError{Code: 1})
	release := errors.New("release lock")
	if err := withoutExitErrors(errors.Join(exit, release)); !errors.Is(err, release) {
		t.Errorf("got %v", err)
	} else if _, exited := errors.AsType[*port.ExitError](err); exited {
		t.Errorf("exit kept: %v", err)
	}
	if err := withoutExitErrors(errors.Join(exit, nil)); err != nil {
		t.Errorf("got %v", err)
	}
	if err := withoutExitErrors(exit); err != nil {
		t.Errorf("got %v", err)
	}
}
