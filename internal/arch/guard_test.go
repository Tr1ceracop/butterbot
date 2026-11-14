// Package arch enforces the dependency rule from CLAUDE.md: imports point inward.
package arch

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

const module = "git.tr1ceracop.de/gitea_admin/butterbot"

func assertNoImports(t *testing.T, dir string, forbidden []string) {
	t.Helper()
	walkImports(t, dir, forbidden, true)
}

// assertNoProductionImports lets tests import what the code may not, e.g.
// an agent adapter that turns recorded fixtures into events.
func assertNoProductionImports(t *testing.T, dir string, forbidden []string) {
	t.Helper()
	walkImports(t, dir, forbidden, false)
}

func walkImports(t *testing.T, dir string, forbidden []string, withTests bool) {
	t.Helper()
	fileSet := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || !withTests && strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fileSet, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, importSpec := range file.Imports {
			importPath := strings.Trim(importSpec.Path.Value, `"`)
			for _, forbiddenPath := range forbidden {
				if importPath == forbiddenPath || strings.HasPrefix(importPath, forbiddenPath+"/") {
					t.Errorf("%s imports %q, violating the dependency rule", path, importPath)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
}

func TestCoreImportsNothingOutward(t *testing.T) {
	assertNoImports(t, "../core", []string{
		module + "/internal/adapter",
		module + "/internal/platform",
		module + "/internal/app",
	})
}

func TestAdapterImportsOnlyInward(t *testing.T) {
	assertNoImports(t, "../adapter", []string{
		module + "/internal/app",
	})
}

func TestDrivingAdaptersKnowNoAgent(t *testing.T) {
	assertNoProductionImports(t, "../adapter/inbound", []string{
		module + "/internal/adapter/outbound",
	})
}

func TestPlatformImportsNoCore(t *testing.T) {
	assertNoImports(t, "../platform", []string{
		module + "/internal/core",
		module + "/internal/adapter",
		module + "/internal/app",
	})
}
