// Package forges serves merge requests from the forges of forges.json,
// handing each repo to the adapter of the forge type its remote's host is
// configured for. A token only ever goes to the host of its entry; a host
// not configured gets no request at all. Forgejo's drafts stay on this
// machine until submitted: a pending review there shows in the pull
// request's timeline at once.
package forges

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"slices"
	"sync"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
)

var (
	_ port.MergeRequestSource = (*Forges)(nil)
	_ port.ReviewPublisher    = (*Forges)(nil)
	_ port.ThreadResolver     = (*Forges)(nil)
)

// Host is a host of forges.json as its forge type's adapter serves it.
// Its token goes to its BaseURL only.
type Host struct {
	// Name is the host as remote URLs name it, maybe an ssh alias.
	Name string
	// BaseURL is the entry's URL, "" for https://<Name>.
	BaseURL string
	Token   func(ctx context.Context) (string, error)
}

// Adapter serves the merge requests on the hosts of one forge type and
// fails with domain.ErrUnknownForge on others, before any request. One
// that is a port.ReviewPublisher keeps the drafts on its forge; one that
// is a ReviewPoster has them kept in Options.Drafts until submitted.
type Adapter interface {
	port.MergeRequestSource
	port.ThreadResolver
}

// ReviewPoster publishes a review with its line comments in one go.
type ReviewPoster interface {
	PostReview(ctx context.Context, mergeRequest domain.MergeRequest, review domain.ForgeReview, comments []domain.DraftComment) error
}

// NewAdapter makes a forge type's adapter for its configured hosts.
type NewAdapter func(hosts []Host, httpClient *http.Client) Adapter

type Options struct {
	// Getenv reads the token variables; os.Getenv when nil.
	Getenv     func(string) string
	HTTPClient *http.Client
	// Drafts keeps the drafts of a ReviewPoster's forge; without it that
	// forge has no drafts.
	Drafts port.ReviewDraftStore
	// Adapters serve the forge types; a type without one serves nothing.
	Adapters map[domain.ForgeType]NewAdapter
}

// Forges serves the forges of a configuration; one opened from a file
// reads it anew once it changed, e.g. saved by :forges.
type Forges struct {
	path    string
	options Options

	mutex    sync.Mutex
	fileInfo fs.FileInfo
	loaded   *configured
}

type configured struct {
	// configErr fails every lookup when the forges file cannot be read.
	configErr error
	adapters  map[domain.ForgeType]Adapter
}

// Open serves the forges file at path. Its errors come back from
// FindForHead as domain.ErrForgeConfig.
func Open(path string, options Options) *Forges {
	return &Forges{path: path, options: options}
}

// New serves entries, never reading a file.
func New(entries []Entry, options Options) *Forges {
	return &Forges{options: options, loaded: configure(entries, options)}
}

func configure(entries []Entry, options Options) *configured {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	hostsByType := map[domain.ForgeType][]Host{}
	for _, entry := range entries {
		source := &tokenSource{entry: entry, getenv: getenv}
		forgeType := domain.ForgeType(entry.Type)
		hostsByType[forgeType] = append(hostsByType[forgeType], Host{Name: entry.Host, BaseURL: entry.URL, Token: source.Token})
	}
	adapters := map[domain.ForgeType]Adapter{}
	for forgeType, newAdapter := range options.Adapters {
		adapters[forgeType] = newAdapter(hostsByType[forgeType], options.HTTPClient)
	}
	return &configured{adapters: adapters}
}

// current reads the file when it is not the one read last: another file
// renamed over it, or changed in size or modification time.
func (forges *Forges) current() *configured {
	forges.mutex.Lock()
	defer forges.mutex.Unlock()
	if forges.path == "" {
		if forges.loaded == nil {
			forges.loaded = configure(nil, forges.options)
		}
		return forges.loaded
	}
	info, err := os.Stat(forges.path)
	if err != nil {
		info = nil
	}
	if forges.loaded != nil && sameFile(forges.fileInfo, info) {
		return forges.loaded
	}
	entries, err := Load(forges.path)
	if err != nil {
		forges.loaded = &configured{configErr: err}
	} else {
		forges.loaded = configure(entries, forges.options)
	}
	forges.fileInfo = info
	return forges.loaded
}

func sameFile(previous, current fs.FileInfo) bool {
	if previous == nil || current == nil {
		return previous == nil && current == nil
	}
	return os.SameFile(previous, current) && previous.Size() == current.Size() && previous.ModTime().Equal(current.ModTime())
}

// FindForHead asks each forge type's adapter in turn, by type name, until
// one knows the remote's host.
func (forges *Forges) FindForHead(ctx context.Context, repo domain.WorkspaceRepo) ([]domain.MergeRequest, error) {
	loaded := forges.current()
	if loaded.configErr != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrForgeConfig, loaded.configErr)
	}
	err := domain.ErrUnknownForge
	for _, forgeType := range slices.Sorted(maps.Keys(loaded.adapters)) {
		var mergeRequests []domain.MergeRequest
		mergeRequests, err = loaded.adapters[forgeType].FindForHead(ctx, repo)
		if !errors.Is(err, domain.ErrUnknownForge) {
			return mergeRequests, err
		}
	}
	return nil, err
}

func (forges *Forges) Threads(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.Thread, error) {
	forge, err := forges.sourceOf(mergeRequest)
	if err != nil {
		return nil, err
	}
	return forge.Threads(ctx, mergeRequest)
}

func (forges *Forges) GeneralComments(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.GeneralComment, error) {
	forge, err := forges.sourceOf(mergeRequest)
	if err != nil {
		return nil, err
	}
	return forge.GeneralComments(ctx, mergeRequest)
}

func (forges *Forges) Drafts(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.ReviewDraft, error) {
	publisher, err := forges.publisherOf(mergeRequest)
	if err != nil {
		return nil, err
	}
	return publisher.Drafts(ctx, mergeRequest)
}

func (forges *Forges) CreateDraft(ctx context.Context, mergeRequest domain.MergeRequest, comment domain.DraftComment) (domain.ReviewDraft, error) {
	publisher, err := forges.publisherOf(mergeRequest)
	if err != nil {
		return domain.ReviewDraft{}, err
	}
	return publisher.CreateDraft(ctx, mergeRequest, comment)
}

func (forges *Forges) UpdateDraft(ctx context.Context, mergeRequest domain.MergeRequest, id, body string) error {
	publisher, err := forges.publisherOf(mergeRequest)
	if err != nil {
		return err
	}
	return publisher.UpdateDraft(ctx, mergeRequest, id, body)
}

func (forges *Forges) DeleteDraft(ctx context.Context, mergeRequest domain.MergeRequest, id string) error {
	publisher, err := forges.publisherOf(mergeRequest)
	if err != nil {
		return err
	}
	return publisher.DeleteDraft(ctx, mergeRequest, id)
}

func (forges *Forges) Submit(ctx context.Context, mergeRequest domain.MergeRequest, review domain.ForgeReview) error {
	publisher, err := forges.publisherOf(mergeRequest)
	if err != nil {
		return err
	}
	return publisher.Submit(ctx, mergeRequest, review)
}

func (forges *Forges) SetResolved(ctx context.Context, mergeRequest domain.MergeRequest, threadID string, resolved bool) error {
	adapter, err := forges.sourceOf(mergeRequest)
	if err != nil {
		return err
	}
	return adapter.SetResolved(ctx, mergeRequest, threadID, resolved)
}

func (forges *Forges) sourceOf(mergeRequest domain.MergeRequest) (Adapter, error) {
	loaded := forges.current()
	if loaded.configErr != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrForgeConfig, loaded.configErr)
	}
	adapter, known := loaded.adapters[domain.ForgeType(mergeRequest.Forge)]
	if !known {
		return nil, fmt.Errorf("%w: merge request is on %q", domain.ErrUnknownForge, mergeRequest.Forge)
	}
	return adapter, nil
}

// publisherOf keeps the drafts on a forge that shows them to their author
// only, e.g. GitLab, and those of one that posts whole reviews, e.g.
// Forgejo, in the draft store.
func (forges *Forges) publisherOf(mergeRequest domain.MergeRequest) (port.ReviewPublisher, error) {
	adapter, err := forges.sourceOf(mergeRequest)
	if err != nil {
		return nil, err
	}
	if publisher, isPublisher := adapter.(port.ReviewPublisher); isPublisher {
		return publisher, nil
	}
	poster, isPoster := adapter.(reviewPoster)
	if !isPoster {
		return nil, fmt.Errorf("forges: %s publishes no reviews", mergeRequest.Forge)
	}
	if forges.options.Drafts == nil {
		return nil, fmt.Errorf("forges: no store for %s drafts", mergeRequest.Forge)
	}
	return localDrafts{store: forges.options.Drafts, poster: poster}, nil
}
