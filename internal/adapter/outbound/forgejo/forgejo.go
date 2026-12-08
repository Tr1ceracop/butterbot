// Package forgejo finds the pull requests of a repo's HEAD on Forgejo (or
// Gitea), reads their review threads and posts reviews.
package forgejo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/headrefs"
)

// Name is the Forge of the merge requests the adapter finds.
const Name = "forgejo"

var _ port.MergeRequestSource = (*Forge)(nil)

// TokenFunc returns the access token of a host, "" when none is set.
type TokenFunc func(ctx context.Context) (string, error)

// Host is a Forgejo instance. Its token is sent to its BaseURL only.
type Host struct {
	// Name is the host as remote URLs name it, e.g. "codeberg.org", an ssh
	// alias, or "localhost:3000" for an http remote with a port.
	Name string
	// BaseURL is where the instance serves its web UI and API; it defaults
	// to https://<Name>.
	BaseURL string
	Token   TokenFunc
}

type Config struct {
	// Hosts are the only remotes the forge serves; any other host is
	// domain.ErrUnknownForge without a request.
	Hosts []Host
	// HTTPClient defaults to http.DefaultClient.
	HTTPClient *http.Client
}

// Forge is the MergeRequestSource for Forgejo, and posts whole reviews.
type Forge struct {
	hosts      []Host
	httpClient *http.Client
}

func New(config Config) *Forge {
	hosts := make([]Host, len(config.Hosts))
	for position, host := range config.Hosts {
		if host.BaseURL == "" {
			host.BaseURL = "https://" + host.Name
		}
		host.BaseURL = strings.TrimRight(host.BaseURL, "/")
		hosts[position] = host
	}
	return &Forge{hosts: hosts, httpClient: config.HTTPClient}
}

// FindForHead pages through the open pull requests of the remote's repo
// for those from a branch git places HEAD on, or with HEAD as their head;
// for a fork without any, through those of its parent from the fork.
func (forge *Forge) FindForHead(ctx context.Context, repo domain.WorkspaceRepo) ([]domain.MergeRequest, error) {
	head, err := headrefs.Read(ctx, repo.Path, repo.Branch)
	if errors.Is(err, headrefs.ErrNoRemote) {
		return nil, fmt.Errorf("%w: %v", domain.ErrUnknownForge, err)
	}
	if err != nil {
		return nil, err
	}
	remote, err := parseRemoteURL(head.RemoteURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrUnknownForge, err)
	}
	mergeRequests, err := forge.findOnHost(ctx, remote, head)
	if err != nil {
		return nil, &domain.ForgeHostError{Host: remote.Host, Err: err}
	}
	var belonging []domain.MergeRequest
	for _, mergeRequest := range mergeRequests {
		if head.Belongs(ctx, repo.Path, headrefs.MergeRequest{SourceBranch: mergeRequest.SourceBranch, TargetBranch: mergeRequest.TargetBranch, HeadSHA: mergeRequest.HeadSHA}) {
			belonging = append(belonging, mergeRequest)
		}
	}
	return belonging, nil
}

func (forge *Forge) findOnHost(ctx context.Context, remote remoteRepo, head headrefs.Head) ([]domain.MergeRequest, error) {
	host, known := forge.hostNamed(remote.Host)
	if !known {
		return nil, domain.ErrUnknownForge
	}
	client, err := forge.client(ctx, host)
	if err != nil {
		return nil, err
	}
	pullRequests, err := findPullRequests(ctx, client, remote, head)
	if err != nil {
		return nil, authError(err)
	}
	mergeRequests := make([]domain.MergeRequest, 0, len(pullRequests))
	for _, pullRequest := range pullRequests {
		mergeRequest := toMergeRequest(pullRequest)
		mergeRequest.APIBase = host.BaseURL
		mergeRequests = append(mergeRequests, mergeRequest)
	}
	return mergeRequests, nil
}

// findPullRequests returns the open pull requests of HEAD in the remote's
// repo or, for a fork without any, in its parent. A branch name matches
// only a pull request from the repo it is in, a fork's branch of the same
// name being another one; HEAD's commit matches from anywhere.
func findPullRequests(ctx context.Context, client *forgejoapi.Client, remote remoteRepo, head headrefs.Head) ([]forgejoapi.PullRequest, error) {
	branches := head.SourceBranches()
	atHead := func(pullRequest forgejoapi.PullRequest) bool {
		return head.SHA != "" && pullRequest.Head.SHA == head.SHA
	}
	sameRepo := func(pullRequest forgejoapi.PullRequest) bool {
		return atHead(pullRequest) || pullRequest.Head.RepoID == pullRequest.Base.RepoID && slices.Contains(branches, pullRequest.Head.Ref)
	}
	pullRequests, err := openPullRequests(ctx, client, remote.Owner, remote.Name, sameRepo)
	if err != nil || len(pullRequests) > 0 {
		return pullRequests, err
	}
	repository, err := client.Repository(ctx, remote.Owner, remote.Name)
	if err != nil {
		return nil, err
	}
	if repository.Parent == nil || repository.Parent.Owner == nil {
		return nil, nil
	}
	fromFork := func(pullRequest forgejoapi.PullRequest) bool {
		return atHead(pullRequest) || pullRequest.Head.RepoID == repository.ID && slices.Contains(branches, pullRequest.Head.Ref)
	}
	return openPullRequests(ctx, client, repository.Parent.Owner.Login, repository.Parent.Name, fromFork)
}

func openPullRequests(ctx context.Context, client *forgejoapi.Client, owner, repoName string, matches func(forgejoapi.PullRequest) bool) ([]forgejoapi.PullRequest, error) {
	var found []forgejoapi.PullRequest
	for page := 1; ; page++ {
		pullRequests, err := client.PullRequests(ctx, owner, repoName, "open", page)
		if err != nil {
			return nil, err
		}
		if len(pullRequests) == 0 {
			return found, nil
		}
		for _, pullRequest := range pullRequests {
			if matches(pullRequest) && !slices.ContainsFunc(found, func(known forgejoapi.PullRequest) bool { return known.Number == pullRequest.Number }) {
				found = append(found, pullRequest)
			}
		}
	}
}

func toMergeRequest(pullRequest forgejoapi.PullRequest) domain.MergeRequest {
	mergeRequest := domain.MergeRequest{
		Forge:        Name,
		Number:       pullRequest.Number,
		Title:        pullRequest.Title,
		Description:  pullRequest.Body,
		WebURL:       pullRequest.HTMLURL,
		SourceBranch: pullRequest.Head.Ref,
		TargetBranch: pullRequest.Base.Ref,
		BaseSHA:      pullRequest.MergeBase,
		StartSHA:     pullRequest.Base.SHA,
		HeadSHA:      pullRequest.Head.SHA,
		State:        pullRequestState(pullRequest),
		Draft:        pullRequest.Draft || isWorkInProgress(pullRequest.Title),
	}
	if pullRequest.Base.Repo != nil {
		mergeRequest.Project = pullRequest.Base.Repo.FullName
	}
	if pullRequest.User != nil {
		mergeRequest.Author = pullRequest.User.Login
	}
	return mergeRequest
}

// isWorkInProgress checks Forgejo's default WIP prefixes, for instances
// too old to report draft.
func isWorkInProgress(title string) bool {
	upperTitle := strings.ToUpper(title)
	return strings.HasPrefix(upperTitle, "WIP:") || strings.HasPrefix(upperTitle, "[WIP]")
}

func pullRequestState(pullRequest forgejoapi.PullRequest) string {
	switch {
	case pullRequest.Merged:
		return "merged"
	case pullRequest.State == "closed":
		return "closed"
	}
	return "open"
}

func (forge *Forge) hostNamed(name string) (Host, bool) {
	for _, host := range forge.hosts {
		if strings.EqualFold(host.Name, name) {
			return host, true
		}
	}
	return Host{}, false
}

func (forge *Forge) client(ctx context.Context, host Host) (*forgejoapi.Client, error) {
	var token string
	if host.Token != nil {
		var err error
		if token, err = host.Token(ctx); err != nil {
			return nil, fmt.Errorf("%w: %v", domain.ErrNoForgeToken, err)
		}
	}
	if token == "" {
		return nil, domain.ErrNoForgeToken
	}
	return forgejoapi.New(host.BaseURL, token, forge.httpClient), nil
}

// pullRequestAPI is a merge request's pull request on the instance it was
// found on.
type pullRequestAPI struct {
	client   *forgejoapi.Client
	owner    string
	repoName string
	number   int
}

// mergeRequestClient reaches the instance a merge request was found on. Its
// APIBase must be a configured host's, so a token never leaves its host.
func (forge *Forge) mergeRequestClient(ctx context.Context, mergeRequest domain.MergeRequest) (*forgejoapi.Client, string, string, error) {
	pull, err := forge.pullRequestAPI(ctx, mergeRequest)
	return pull.client, pull.owner, pull.repoName, err
}

func (forge *Forge) pullRequestAPI(ctx context.Context, mergeRequest domain.MergeRequest) (pullRequestAPI, error) {
	owner, repoName, found := strings.Cut(mergeRequest.Project, "/")
	if !found || mergeRequest.Number <= 0 {
		return pullRequestAPI{}, fmt.Errorf("forgejo: merge request %q #%d names no repo", mergeRequest.Project, mergeRequest.Number)
	}
	apiBase := strings.TrimRight(mergeRequest.APIBase, "/")
	for _, host := range forge.hosts {
		if host.BaseURL == apiBase {
			client, err := forge.client(ctx, host)
			return pullRequestAPI{client: client, owner: owner, repoName: repoName, number: mergeRequest.Number}, err
		}
	}
	return pullRequestAPI{}, fmt.Errorf("%w: %q", domain.ErrUnknownForge, mergeRequest.APIBase)
}

// authError marks a rejected token as domain.ErrForgeAuth.
func authError(err error) error {
	if errors.Is(err, forgejoapi.ErrUnauthorized) || errors.Is(err, forgejoapi.ErrForbidden) {
		return fmt.Errorf("%w: %w", domain.ErrForgeAuth, err)
	}
	return err
}
