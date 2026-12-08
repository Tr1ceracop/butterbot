package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

func TestForgeSavedInTheSettingsReachesTheOpenReview(t *testing.T) {
	isolateGitConfig(t)
	ctx := context.Background()
	server := fakeForgejo(t, &forgejoState{headSHA: "head"})
	host := strings.TrimPrefix(server.URL, "http://")
	root := branchOnForge(t, server.URL+"/owner/repo.git")
	layout := layoutAt(t, root)
	reviewer, settings := newReview(layout), newForgeSettings(layout)

	review, err := reviewer.Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := review.MergeRequest(); !errors.Is(err, domain.ErrUnknownForge) {
		t.Fatalf("before: %v", err)
	}

	suggestion, found := settings.Suggest(ctx)
	if !found || suggestion.Host != host || suggestion.Type != "" {
		t.Fatalf("Suggest() = %+v, %v", suggestion, found)
	}
	suggestion.Type, suggestion.URL = domain.ForgeForgejo, server.URL
	suggestion.TokenSource, suggestion.TokenValue = domain.TokenPlain, "secret"
	if err := settings.Put(ctx, "", suggestion); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "butterbot", "forges.json")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("forges.json: %v, %v", info, err)
	}
	list, err := settings.List(ctx)
	if err != nil || list.Location != path || len(list.Forges) != 1 || list.Forges[0].Entry != suggestion {
		t.Errorf("List() = %+v, %v", list, err)
	}

	review, err = reviewer.Open(ctx, "svc", port.ReviewOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if mergeRequest, err := review.MergeRequest(); err != nil || mergeRequest.Number != 12 {
		t.Errorf("after saving: %+v, %v", mergeRequest, err)
	}
}
