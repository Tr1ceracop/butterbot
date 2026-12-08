package forges

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

var _ port.ForgeConfigStore = (*ConfigFile)(nil)

// ConfigFile is forges.json as a port.ForgeConfigStore.
type ConfigFile struct {
	path   string
	getenv func(string) string
}

// NewConfigFile keeps the forges at path; getenv, os.Getenv when nil,
// tells which token variables are set.
func NewConfigFile(path string, getenv func(string) string) *ConfigFile {
	if getenv == nil {
		getenv = os.Getenv
	}
	return &ConfigFile{path: path, getenv: getenv}
}

func (file *ConfigFile) Location() string {
	return file.path
}

func (file *ConfigFile) Load() ([]domain.ForgeEntry, error) {
	entries, err := Load(file.path)
	if err != nil {
		return nil, err
	}
	return toDomain(entries), nil
}

// Save writes a temporary file next to the file and renames it over it, so
// a reader sees the old or the new forges, never a part. A file holding a
// plain token is readable by its owner only; otherwise the old file's mode
// stays. A symlinked file is written where the link points.
func (file *ConfigFile) Save(entries []domain.ForgeEntry) error {
	if file.path == "" {
		return errors.New("no configuration directory for forges.json")
	}
	if err := domain.ValidateForges(entries); err != nil {
		return err
	}
	config := configFile{Forges: make([]Entry, 0, len(entries))}
	for _, entry := range entries {
		config.Forges = append(config.Forges, fromDomain(entry))
	}
	content, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	target, err := resolveLink(file.path)
	if err != nil {
		return err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	if slices.ContainsFunc(entries, func(entry domain.ForgeEntry) bool { return entry.TokenSource == domain.TokenPlain }) {
		mode = 0o600
	}
	return writeAtomically(target, append(content, '\n'), mode)
}

func (file *ConfigFile) TokenVariable(forgeType domain.ForgeType) string {
	for _, variable := range envTokens[string(forgeType)] {
		if file.getenv(variable) != "" {
			return variable
		}
	}
	return ""
}

// resolveLink follows path while it is a symlink; a missing path is itself.
func resolveLink(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, statErr := os.Lstat(path); errors.Is(statErr, fs.ErrNotExist) {
			return path, nil
		}
	}
	return resolved, err
}

func writeAtomically(path string, content []byte, mode fs.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	written := false
	defer func() {
		if !written {
			_ = os.Remove(temporary.Name())
		}
	}()
	if err := temporary.Chmod(mode); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), path); err != nil {
		return fmt.Errorf("save %s: %w", path, err)
	}
	written = true
	return nil
}
