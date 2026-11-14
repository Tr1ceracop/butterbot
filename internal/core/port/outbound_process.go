package port

import (
	"context"
	"fmt"
	"io"
)

type ProcessSpec struct {
	Dir  string
	Argv []string
}

// Process runs attached to pipes instead of a terminal.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	// Wait may only be called once Stdout and Stderr are drained; a non-zero
	// exit is an *ExitError.
	Wait() error
}

// ExitError reports a process that ran and exited non-zero.
type ExitError struct {
	Code int
}

func (exitError *ExitError) Error() string {
	return fmt.Sprintf("exited with status %d", exitError.Code)
}

// ProcessSpawner starts local processes with the caller's environment.
type ProcessSpawner interface {
	// Spawn starts spec.Argv in spec.Dir; cancelling ctx interrupts it.
	Spawn(ctx context.Context, spec ProcessSpec) (Process, error)
}
