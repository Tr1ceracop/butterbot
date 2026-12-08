// Package gitlab finds the merge requests of a repo's HEAD on GitLab, reads
// their line discussions and publishes reviews as draft notes.
package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitlabapi"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/headrefs"
)

// Name is the Forge of the merge requests the adapter finds.
const Name = "gitlab"

var (
	_ port.MergeRequestSource = (*Adapter)(nil)
	_ port.ReviewPublisher    = (*Adapter)(nil)
)

// TokenFunc returns the access token of a host, "" when none is set.
type TokenFunc func(ctx context.Context) (string, error)

// Host is a GitLab instance. Its token is sent to its BaseURL only.
type Host struct {
	// Name is the host as remote URLs name it: the host name, with the port
	// for http(s) remotes on a non-default one, or an ssh alias.
	Name string
	// BaseURL is where the instance serves its web UI and API; it defaults
	// to https://<Name>.
	BaseURL string
	Token   TokenFunc
}

type Options struct {
	// Hosts are the only remotes the adapter serves; any other host is
	// domain.ErrUnknownForge without a request.
	Hosts      []Host
	HTTPClient *http.Client
}

// Adapter is both the MergeRequestSource and the ReviewPublisher for GitLab.
type Adapter struct {
	hosts      []Host
	httpClient *http.Client
}

func New(options Options) *Adapter {
	hosts := make([]Host, len(options.Hosts))
	for position, host := range options.Hosts {
		if host.BaseURL == "" {
			host.BaseURL = "https://" + host.Name
		}
		host.BaseURL = strings.TrimRight(host.BaseURL, "/")
		hosts[position] = host
	}
	return &Adapter{hosts: hosts, httpClient: options.HTTPClient}
}

// FindForHead asks for the open merge requests from each branch git
// places HEAD on, then for those whose head is HEAD among the merge
// requests of HEAD's commit; GitLab's commit endpoint finds them without
// paging through all open ones, and 404s for a commit it lacks.
func (adapter *Adapter) FindForHead(ctx context.Context, repo domain.WorkspaceRepo) ([]domain.MergeRequest, error) {
	head, err := headrefs.Read(ctx, repo.Path, repo.Branch)
	if errors.Is(err, headrefs.ErrNoRemote) {
		return nil, fmt.Errorf("%w: %v", domain.ErrUnknownForge, err)
	}
	if err != nil {
		return nil, err
	}
	location, err := parseRemote(head.RemoteURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", domain.ErrUnknownForge, err)
	}
	mergeRequests, err := adapter.findOnHost(ctx, location, head)
	if err != nil {
		return nil, &domain.ForgeHostError{Host: location.Host, Err: err}
	}
	var belonging []domain.MergeRequest
	for _, mergeRequest := range mergeRequests {
		if head.Belongs(ctx, repo.Path, headrefs.MergeRequest{SourceBranch: mergeRequest.SourceBranch, TargetBranch: mergeRequest.TargetBranch, HeadSHA: mergeRequest.HeadSHA}) {
			belonging = append(belonging, mergeRequest)
		}
	}
	return belonging, nil
}

func (adapter *Adapter) findOnHost(ctx context.Context, location remoteLocation, head headrefs.Head) ([]domain.MergeRequest, error) {
	host, known := adapter.hostNamed(location.Host)
	if !known {
		return nil, domain.ErrUnknownForge
	}
	client, err := adapter.client(ctx, host)
	if err != nil {
		return nil, err
	}
	var found []gitlabapi.MergeRequest
	for _, branch := range head.SourceBranches() {
		fromBranch, err := client.OpenMergeRequests(ctx, location.Project, branch)
		if err != nil {
			return nil, authError(err)
		}
		for _, mergeRequest := range fromBranch {
			// Listed under the project, a merge request targets it; one
			// from another project, a fork, has a same-named branch only.
			if mergeRequest.SourceProjectID == mergeRequest.TargetProjectID {
				found = append(found, mergeRequest)
			}
		}
	}
	if head.SHA != "" {
		withCommit, err := client.CommitMergeRequests(ctx, location.Project, head.SHA)
		if err != nil && !errors.Is(err, gitlabapi.ErrNotFound) {
			return nil, authError(err)
		}
		for _, mergeRequest := range withCommit {
			if mergeRequest.State == "opened" && headSHA(mergeRequest) == head.SHA {
				found = append(found, mergeRequest)
			}
		}
	}
	var mergeRequests []domain.MergeRequest
	seen := map[int]bool{}
	for _, mergeRequest := range found {
		if seen[mergeRequest.IID] {
			continue
		}
		seen[mergeRequest.IID] = true
		detailed, err := client.MergeRequest(ctx, location.Project, mergeRequest.IID)
		if err != nil {
			return nil, authError(err)
		}
		converted := toMergeRequest(location.Project, detailed)
		converted.APIBase = host.BaseURL
		mergeRequests = append(mergeRequests, converted)
	}
	return mergeRequests, nil
}

func headSHA(mergeRequest gitlabapi.MergeRequest) string {
	if mergeRequest.DiffRefs != nil && mergeRequest.DiffRefs.HeadSHA != "" {
		return mergeRequest.DiffRefs.HeadSHA
	}
	return mergeRequest.SHA
}

func toMergeRequest(project string, found gitlabapi.MergeRequest) domain.MergeRequest {
	mergeRequest := domain.MergeRequest{
		Forge:        Name,
		Project:      project,
		Number:       found.IID,
		Title:        found.Title,
		Description:  found.Description,
		Author:       found.Author.Username,
		WebURL:       found.WebURL,
		SourceBranch: found.SourceBranch,
		TargetBranch: found.TargetBranch,
		HeadSHA:      found.SHA,
		State:        mergeRequestState(found.State),
		Draft:        found.Draft,
	}
	if found.DiffRefs != nil {
		mergeRequest.BaseSHA = found.DiffRefs.BaseSHA
		mergeRequest.StartSHA = found.DiffRefs.StartSHA
		mergeRequest.HeadSHA = found.DiffRefs.HeadSHA
	}
	return mergeRequest
}

func (adapter *Adapter) Threads(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.Thread, error) {
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return nil, err
	}
	discussions, err := client.Discussions(ctx, mergeRequest.Project, mergeRequest.Number)
	if err != nil {
		return nil, authError(err)
	}
	var threads []domain.Thread
	for _, discussion := range discussions {
		if thread, onLine := toThread(discussion, mergeRequest.HeadSHA); onLine {
			threads = append(threads, thread)
		}
	}
	return threads, nil
}

// toThread keeps discussions opened by a text DiffNote. GitLab moves a
// note's position to the new head while its line is untouched, so a
// position still on an older head marks the thread outdated.
func toThread(discussion gitlabapi.Discussion, headSHA string) (domain.Thread, bool) {
	if len(discussion.Notes) == 0 {
		return domain.Thread{}, false
	}
	opening := discussion.Notes[0]
	position := opening.Position
	if opening.Type != "DiffNote" || position == nil || position.PositionType != "text" {
		return domain.Thread{}, false
	}
	anchor, onLine := anchorOf(position)
	if !onLine {
		return domain.Thread{}, false
	}
	thread := domain.Thread{
		ID: discussion.ID, Commit: position.HeadSHA,
		Path: anchor.Path, Side: anchor.Side, StartLine: anchor.StartLine, Line: anchor.Line,
	}
	thread.Outdated = headSHA != "" && position.HeadSHA != headSHA
	thread.Comments, thread.Resolvable, thread.Resolved = discussionComments(discussion)
	return thread, true
}

// discussionComments are a discussion's notes but the system's, whether
// it is resolvable, and whether it is resolved: resolvable and all its
// resolvable notes resolved.
func discussionComments(discussion gitlabapi.Discussion) ([]domain.ThreadComment, bool, bool) {
	var comments []domain.ThreadComment
	resolvable, resolved := false, true
	for _, note := range discussion.Notes {
		if note.Resolvable {
			resolvable = true
			resolved = resolved && note.Resolved
		}
		if note.System {
			continue
		}
		comments = append(comments, domain.ThreadComment{
			ID:        strconv.Itoa(note.ID),
			Author:    note.Author.Username,
			Body:      note.Body,
			CreatedAt: note.CreatedAt,
		})
	}
	return comments, resolvable, resolvable && resolved
}

// GeneralComments keeps the discussions not opened by a DiffNote, without
// the system's notes, e.g. "added 1 commit"; a discussion of system notes
// only is left out.
func (adapter *Adapter) GeneralComments(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.GeneralComment, error) {
	client, err := adapter.clientFor(ctx, mergeRequest)
	if err != nil {
		return nil, err
	}
	discussions, err := client.Discussions(ctx, mergeRequest.Project, mergeRequest.Number)
	if err != nil {
		return nil, authError(err)
	}
	var general []domain.GeneralComment
	for _, discussion := range discussions {
		if len(discussion.Notes) == 0 || discussion.Notes[0].Type == "DiffNote" {
			continue
		}
		comments, resolvable, resolved := discussionComments(discussion)
		if len(comments) == 0 {
			continue
		}
		general = append(general, domain.GeneralComment{
			ID: discussion.ID, Resolvable: resolvable, Resolved: resolved, Replyable: true, Comments: comments,
		})
	}
	slices.SortStableFunc(general, func(left, right domain.GeneralComment) int {
		return left.Comments[0].CreatedAt.Compare(right.Comments[0].CreatedAt)
	})
	return general, nil
}

// anchorOf reads a text position's lines: the new side's unless the line
// was removed, and the range's start on that side.
func anchorOf(position *gitlabapi.Position) (domain.DraftComment, bool) {
	if position == nil || position.PositionType != "" && position.PositionType != "text" {
		return domain.DraftComment{}, false
	}
	var anchor domain.DraftComment
	var start *int
	switch {
	case position.NewLine != nil:
		anchor.Side, anchor.Path, anchor.Line = domain.SideNew, position.NewPath, *position.NewLine
		if position.LineRange != nil {
			start = position.LineRange.Start.NewLine
		}
	case position.OldLine != nil:
		anchor.Side, anchor.Path, anchor.Line = domain.SideOld, position.OldPath, *position.OldLine
		if position.LineRange != nil {
			start = position.LineRange.Start.OldLine
		}
	default:
		return domain.DraftComment{}, false
	}
	if start != nil && *start > 0 && *start < anchor.Line {
		anchor.StartLine = *start
	}
	return anchor, true
}

func mergeRequestState(state string) string {
	switch state {
	case "merged":
		return "merged"
	case "closed", "locked":
		return "closed"
	}
	return "open"
}

func (adapter *Adapter) hostNamed(name string) (Host, bool) {
	for _, host := range adapter.hosts {
		if strings.EqualFold(host.Name, name) {
			return host, true
		}
	}
	return Host{}, false
}

func (adapter *Adapter) client(ctx context.Context, host Host) (*gitlabapi.Client, error) {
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
	return gitlabapi.New(host.BaseURL, token, adapter.httpClient), nil
}

// clientFor reaches the instance a found merge request lives on. Its
// APIBase must be a configured host's, so a token never leaves its host.
func (adapter *Adapter) clientFor(ctx context.Context, mergeRequest domain.MergeRequest) (*gitlabapi.Client, error) {
	if mergeRequest.Forge != Name {
		return nil, fmt.Errorf("%w: merge request is on %q", domain.ErrUnknownForge, mergeRequest.Forge)
	}
	apiBase := strings.TrimRight(mergeRequest.APIBase, "/")
	for _, host := range adapter.hosts {
		if host.BaseURL == apiBase {
			return adapter.client(ctx, host)
		}
	}
	return nil, fmt.Errorf("%w: %q", domain.ErrUnknownForge, mergeRequest.APIBase)
}

// authError marks a rejected token as domain.ErrForgeAuth.
func authError(err error) error {
	if errors.Is(err, gitlabapi.ErrUnauthorized) || errors.Is(err, gitlabapi.ErrForbidden) {
		return fmt.Errorf("%w: %w", domain.ErrForgeAuth, err)
	}
	return err
}
