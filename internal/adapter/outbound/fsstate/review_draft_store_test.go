package fsstate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func draftLayout(t *testing.T) Layout {
	root := t.TempDir()
	return Layout{Root: root, StateDir: filepath.Join(root, DirName)}
}

func pullRequest(number int) domain.MergeRequest {
	return domain.MergeRequest{Forge: "forgejo", APIBase: "https://forge.example", Project: "owner/repo", Number: number, HeadSHA: "head"}
}

func TestReviewDraftStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	layout := draftLayout(t)
	store := NewReviewDraftStore(layout)
	mergeRequest := pullRequest(7)
	if drafts, err := store.Drafts(ctx, mergeRequest); err != nil || drafts == nil || len(drafts) != 0 {
		t.Fatalf("Drafts() without any = %#v, %v", drafts, err)
	}
	if _, err := os.Stat(layout.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading created the state dir: %v", err)
	}
	newLine := domain.ReviewDraft{HeadSHA: "head", Comment: domain.DraftComment{Path: "a.go", Side: domain.SideNew, StartLine: 2, Line: 4, Body: "range"}}
	oldLine := domain.ReviewDraft{Comment: domain.DraftComment{ReplyTo: "31", Path: "b.go", Side: domain.SideOld, Line: 3, Body: "a reply"}}
	first, err := store.AddDraft(ctx, mergeRequest, newLine)
	if err != nil || first.ID != "1" {
		t.Fatalf("AddDraft() = %+v, %v", first, err)
	}
	second, err := store.AddDraft(ctx, mergeRequest, oldLine)
	if err != nil || second.ID != "2" {
		t.Fatalf("AddDraft() = %+v, %v", second, err)
	}
	newLine.ID, oldLine.ID = "1", "2"

	reopened := NewReviewDraftStore(layout)
	drafts, err := reopened.Drafts(ctx, mergeRequest)
	if err != nil || !reflect.DeepEqual(drafts, []domain.ReviewDraft{newLine, oldLine}) {
		t.Fatalf("Drafts() = %+v, %v", drafts, err)
	}
	if gitignore, err := os.ReadFile(filepath.Join(layout.StateDir, ".gitignore")); err != nil || string(gitignore) != "*\n" {
		t.Errorf("state dir .gitignore = %q, %v", gitignore, err)
	}

	oldLine.HeadSHA, oldLine.Comment.Body = "head", "re-anchored"
	if err := reopened.ReplaceDraft(ctx, mergeRequest, oldLine); err != nil {
		t.Fatal(err)
	}
	if err := reopened.ReplaceDraft(ctx, mergeRequest, domain.ReviewDraft{ID: "9"}); !errors.Is(err, domain.ErrNoSuchDraft) {
		t.Errorf("ReplaceDraft() of an unknown ID = %v", err)
	}
	if err := reopened.DeleteDrafts(ctx, mergeRequest, []string{"1", "9"}); !errors.Is(err, domain.ErrNoSuchDraft) {
		t.Errorf("DeleteDrafts() with an unknown ID = %v", err)
	}
	if drafts, _ := reopened.Drafts(ctx, mergeRequest); !reflect.DeepEqual(drafts, []domain.ReviewDraft{newLine, oldLine}) {
		t.Errorf("a failed delete changed the drafts: %+v", drafts)
	}
	if err := reopened.DeleteDrafts(ctx, mergeRequest, []string{"1"}); err != nil {
		t.Fatal(err)
	}
	if drafts, _ := reopened.Drafts(ctx, mergeRequest); !reflect.DeepEqual(drafts, []domain.ReviewDraft{oldLine}) {
		t.Errorf("Drafts() after delete = %+v", drafts)
	}
	if err := reopened.DeleteDrafts(ctx, mergeRequest, []string{"2"}); err != nil {
		t.Fatal(err)
	}
	if third, _ := reopened.AddDraft(ctx, mergeRequest, newLine); third.ID != "3" {
		t.Errorf("ID after deleting every draft = %q, want a new one", third.ID)
	}
}

func TestReviewDraftStoreKeysByMergeRequest(t *testing.T) {
	ctx := context.Background()
	store := NewReviewDraftStore(draftLayout(t))
	base := pullRequest(7)
	if _, err := store.AddDraft(ctx, base, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.go", Line: 1, Body: "x"}}); err != nil {
		t.Fatal(err)
	}
	others := map[string]domain.MergeRequest{}
	for name, change := range map[string]func(*domain.MergeRequest){
		"forge":    func(mergeRequest *domain.MergeRequest) { mergeRequest.Forge = "gitlab" },
		"API base": func(mergeRequest *domain.MergeRequest) { mergeRequest.APIBase = "https://other.example" },
		"project":  func(mergeRequest *domain.MergeRequest) { mergeRequest.Project = "owner/fork" },
		"number":   func(mergeRequest *domain.MergeRequest) { mergeRequest.Number = 8 },
	} {
		other := base
		change(&other)
		others[name] = other
	}
	for name, other := range others {
		if drafts, err := store.Drafts(ctx, other); err != nil || len(drafts) != 0 {
			t.Errorf("another %s sees %+v, %v", name, drafts, err)
		}
	}
	moved := base
	moved.HeadSHA, moved.Title = "newer", "renamed"
	if drafts, _ := store.Drafts(ctx, moved); len(drafts) != 1 {
		t.Errorf("a new head or title lost the drafts: %+v", drafts)
	}
}

func TestReviewDraftStoreWritesAtomically(t *testing.T) {
	ctx := context.Background()
	layout := draftLayout(t)
	store := NewReviewDraftStore(layout)
	mergeRequest := pullRequest(7)
	for range 3 {
		if _, err := store.AddDraft(ctx, mergeRequest, domain.ReviewDraft{Comment: domain.DraftComment{Path: "a.go", Line: 1, Body: "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(layout.DraftsDir())
	if err != nil || len(entries) != 1 || filepath.Ext(entries[0].Name()) != ".json" {
		t.Fatalf("drafts dir holds %v, %v; want one file and no temporary ones", entries, err)
	}

	path := filepath.Join(layout.DraftsDir(), entries[0].Name())
	if err := os.WriteFile(path, []byte(`{"forge":"forgejo","api_base":"https://forge.example","project":"owner/other","number":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Drafts(ctx, mergeRequest); err == nil {
		t.Error("read another merge request's drafts")
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddDraft(ctx, mergeRequest, domain.ReviewDraft{}); err == nil {
		t.Error("AddDraft() over a damaged file succeeded")
	}
	if content, _ := os.ReadFile(path); string(content) != "{broken" {
		t.Errorf("a failed write changed the file: %q", content)
	}
}
