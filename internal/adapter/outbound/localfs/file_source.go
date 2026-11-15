// Package localfs reads files from the local file system.
package localfs

import (
	"context"
	"os"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

type FileSource struct{}

var _ port.FileSource = FileSource{}

func (FileSource) ReadFile(_ context.Context, path string) ([]byte, error) {
	return os.ReadFile(path)
}
