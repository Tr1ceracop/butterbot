package port

import "context"

// FileSource reads the files the agent works on.
type FileSource interface {
	ReadFile(ctx context.Context, path string) ([]byte, error)
}
