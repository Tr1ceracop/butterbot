package fsstate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

// ReviewDraftStore keeps each merge request's drafts in one JSON file of
// layout.DraftsDir(), named by a hash of the merge request's key and
// replaced whole on every change.
type ReviewDraftStore struct {
	layout Layout
	mutex  sync.Mutex
}

var _ port.ReviewDraftStore = (*ReviewDraftStore)(nil)

// NewReviewDraftStore creates the state directory only once a draft is
// written.
func NewReviewDraftStore(layout Layout) *ReviewDraftStore {
	return &ReviewDraftStore{layout: layout}
}

type draftsFile struct {
	Forge   string `json:"forge"`
	APIBase string `json:"api_base"`
	Project string `json:"project"`
	Number  int    `json:"number"`
	// NextID is never lowered, so an ID is not reused after its draft is
	// deleted.
	NextID int           `json:"next_id"`
	Drafts []storedDraft `json:"drafts"`
}

type storedDraft struct {
	ID        string `json:"id"`
	HeadSHA   string `json:"head_sha"`
	ReplyTo   string `json:"reply_to,omitempty"`
	Path      string `json:"path"`
	Side      string `json:"side"`
	StartLine int    `json:"start_line,omitempty"`
	Line      int    `json:"line"`
	Body      string `json:"body"`
}

const (
	sideNew = "new"
	sideOld = "old"
)

func (store *ReviewDraftStore) Drafts(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.ReviewDraft, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	file, err := store.read(mergeRequest)
	if err != nil {
		return nil, err
	}
	drafts := make([]domain.ReviewDraft, 0, len(file.Drafts))
	for _, stored := range file.Drafts {
		drafts = append(drafts, stored.draft())
	}
	return drafts, nil
}

func (store *ReviewDraftStore) AddDraft(ctx context.Context, mergeRequest domain.MergeRequest, draft domain.ReviewDraft) (domain.ReviewDraft, error) {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	file, err := store.read(mergeRequest)
	if err != nil {
		return domain.ReviewDraft{}, err
	}
	file.NextID = max(file.NextID, 1)
	draft.ID = strconv.Itoa(file.NextID)
	file.NextID++
	file.Drafts = append(file.Drafts, toStoredDraft(draft))
	if err := store.write(mergeRequest, file); err != nil {
		return domain.ReviewDraft{}, err
	}
	return draft, nil
}

func (store *ReviewDraftStore) ReplaceDraft(ctx context.Context, mergeRequest domain.MergeRequest, draft domain.ReviewDraft) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	file, err := store.read(mergeRequest)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(file.Drafts, func(stored storedDraft) bool { return stored.ID == draft.ID })
	if index < 0 {
		return fmt.Errorf("%s: %w", draft.ID, domain.ErrNoSuchDraft)
	}
	file.Drafts[index] = toStoredDraft(draft)
	return store.write(mergeRequest, file)
}

func (store *ReviewDraftStore) DeleteDrafts(ctx context.Context, mergeRequest domain.MergeRequest, ids []string) error {
	store.mutex.Lock()
	defer store.mutex.Unlock()
	file, err := store.read(mergeRequest)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(file.Drafts, func(stored storedDraft) bool { return stored.ID == id }) {
			return fmt.Errorf("%s: %w", id, domain.ErrNoSuchDraft)
		}
	}
	file.Drafts = slices.DeleteFunc(file.Drafts, func(stored storedDraft) bool { return slices.Contains(ids, stored.ID) })
	return store.write(mergeRequest, file)
}

// read returns an empty file for a merge request without drafts. A file
// of another merge request whose key hashes alike is not read.
func (store *ReviewDraftStore) read(mergeRequest domain.MergeRequest) (draftsFile, error) {
	empty := draftsFile{Forge: mergeRequest.Forge, APIBase: mergeRequest.APIBase, Project: mergeRequest.Project, Number: mergeRequest.Number, NextID: 1}
	content, err := os.ReadFile(store.path(mergeRequest))
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return draftsFile{}, err
	}
	var file draftsFile
	if err := json.Unmarshal(content, &file); err != nil {
		return draftsFile{}, fmt.Errorf("drafts of %s #%d: %w", mergeRequest.Project, mergeRequest.Number, err)
	}
	if file.Forge != empty.Forge || file.APIBase != empty.APIBase || file.Project != empty.Project || file.Number != empty.Number {
		return draftsFile{}, fmt.Errorf("drafts of %s #%d: %s holds another merge request's", mergeRequest.Project, mergeRequest.Number, store.path(mergeRequest))
	}
	return file, nil
}

// write replaces the file by renaming a complete one over it, so a crash
// leaves either the old drafts or the new ones.
func (store *ReviewDraftStore) write(mergeRequest domain.MergeRequest, file draftsFile) error {
	if file.Drafts == nil {
		file.Drafts = []storedDraft{}
	}
	content, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := store.layout.Ensure(); err != nil {
		return err
	}
	dir := store.layout.DraftsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, ".drafts-*")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(append(content, '\n')); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), store.path(mergeRequest))
}

func (store *ReviewDraftStore) path(mergeRequest domain.MergeRequest) string {
	key := mergeRequest.Forge + "\x00" + mergeRequest.APIBase + "\x00" + mergeRequest.Project + "\x00" + strconv.Itoa(mergeRequest.Number)
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(store.layout.DraftsDir(), hex.EncodeToString(sum[:8])+".json")
}

func toStoredDraft(draft domain.ReviewDraft) storedDraft {
	comment := draft.Comment
	side := sideNew
	if comment.Side == domain.SideOld {
		side = sideOld
	}
	return storedDraft{ID: draft.ID, HeadSHA: draft.HeadSHA, ReplyTo: comment.ReplyTo, Path: comment.Path, Side: side, StartLine: comment.StartLine, Line: comment.Line, Body: comment.Body}
}

func (stored storedDraft) draft() domain.ReviewDraft {
	side := domain.SideNew
	if stored.Side == sideOld {
		side = domain.SideOld
	}
	return domain.ReviewDraft{
		ID:      stored.ID,
		HeadSHA: stored.HeadSHA,
		Comment: domain.DraftComment{ReplyTo: stored.ReplyTo, Path: stored.Path, Side: side, StartLine: stored.StartLine, Line: stored.Line, Body: stored.Body},
	}
}
