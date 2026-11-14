package port

import (
	"context"
	"fmt"
	"io"
)

type ProcessSpec struct {
	Dir  string
	Argv []string
	// KillArgv, if set, runs before a kill, to reach what a wrapper runs,
	// e.g. `podman exec box pkill -f claude`.
	KillArgv []string
}

// Process runs attached to pipes instead of a terminal.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	// Wait may only be called once Stdout and Stderr are drained; a non-zero
	// exit is an *ExitError.
	Wait() error
	// Kill stops the process at once; its output then ends shortly, even if
	// something it started still holds it.
	Kill() error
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
	// Spawn starts spec.Argv in spec.Dir. Cancelling ctx closes the
	// process's input, then interrupts it, then kills it, waiting a little
	// for it to exit before each next step.
	Spawn(ctx context.Context, spec ProcessSpec) (Process, error)
}
