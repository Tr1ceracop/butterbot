package port

import (
	"context"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// ForgeConfigStore persists the forges merge requests are looked up on.
type ForgeConfigStore interface {
	// Location names where the forges are configured, e.g. the file's path.
	Location() string
	// Load returns the entries in their order, none without a configuration.
	// It fails when the configuration cannot be read or is invalid.
	Load() ([]domain.ForgeEntry, error)
	// Save replaces the configuration with entries; the forges serve them
	// from then on.
	Save(entries []domain.ForgeEntry) error
	// TokenVariable names the environment variable a domain.TokenFromEnv
	// entry of forgeType takes its token from, "" when none is set.
	TokenVariable(forgeType domain.ForgeType) string
}

// ForgeAccessChecker tests what a forge entry's token may do.
type ForgeAccessChecker interface {
	// Check resolves the entry's token and sends it to the entry's forge
	// only. With remote, a workspace repo on the entry's host, it also
	// checks the token's rights on that repo; nil checks the token alone.
	// Failures are part of the result.
	Check(ctx context.Context, entry domain.ForgeEntry, remote *domain.RepoRemote) domain.ForgeAccess
}
