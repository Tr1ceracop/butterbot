package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// ForgeSettings edits the forges merge requests are looked up on and tests
// their tokens.
type ForgeSettings interface {
	// List returns the forges; its Location is set even when the error says
	// the configuration is invalid, which then may not be changed.
	List(ctx context.Context) (domain.ForgeList, error)
	// Put adds entry when replacing is "", else replaces the entry with
	// host replacing, keeping its place. It fails with
	// domain.ErrInvalidForge for an entry ValidateForges rejects.
	Put(ctx context.Context, replacing string, entry domain.ForgeEntry) error
	Delete(ctx context.Context, host string) error
	// Suggest is a new entry for the first workspace repo whose remote host
	// is not configured: its host, and its type when the host tells it;
	// false when there is none. It sends no request.
	Suggest(ctx context.Context) (domain.ForgeEntry, bool)
	// Check tests the token of the entry with host, on the first workspace
	// repo on that host if there is one.
	Check(ctx context.Context, host string) (domain.ForgeAccess, error)
}
