package forges

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitlabapi"
)

var _ port.ForgeAccessChecker = (*Checker)(nil)

// Checker tests forge tokens with requests that change nothing: GETs, and
// on Forgejo a review posted to pull request 0, which never exists.
type Checker struct {
	getenv     func(string) string
	httpClient *http.Client
}

func NewChecker(options Options) *Checker {
	getenv := options.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return &Checker{getenv: getenv, httpClient: options.HTTPClient}
}

func (checker *Checker) Check(ctx context.Context, entry domain.ForgeEntry, remote *domain.RepoRemote) domain.ForgeAccess {
	if remote != nil && !entry.SameHost(remote.Host) {
		remote = nil
	}
	source := &tokenSource{entry: fromDomain(entry), getenv: checker.getenv}
	token, err := source.Token(ctx)
	if err != nil {
		return domain.ForgeAccess{Outcome: domain.AccessFailed, Detail: err.Error()}
	}
	if token == "" {
		return domain.ForgeAccess{Outcome: domain.AccessNoToken, Detail: "set " + strings.Join(envTokens[string(entry.Type)], " or ") + " or a token source"}
	}
	baseURL := entry.URL
	if baseURL == "" {
		baseURL = "https://" + entry.Host
	}
	switch entry.Type {
	case domain.ForgeGitLab:
		return checkGitLab(ctx, gitlabapi.New(baseURL, token, checker.httpClient), entry.Host, remote)
	case domain.ForgeForgejo:
		return checkForgejo(ctx, forgejoapi.New(baseURL, token, checker.httpClient), entry.Host, remote)
	}
	return domain.ForgeAccess{Outcome: domain.AccessFailed, Detail: "unknown forge type " + string(entry.Type)}
}

func checkGitLab(ctx context.Context, client *gitlabapi.Client, host string, remote *domain.RepoRemote) domain.ForgeAccess {
	var access domain.ForgeAccess
	token, err := client.CurrentToken(ctx)
	scopesKnown := err == nil
	if errors.Is(err, gitlabapi.ErrNotFound) {
		// Before GitLab 15.5 the token cannot describe itself: it is only
		// known to work.
		_, err = client.CurrentUser(ctx)
	}
	if failed, bad := gitLabFailure(err); bad {
		return failed
	}
	if scopesKnown {
		if !token.Active || token.Revoked {
			return domain.ForgeAccess{Outcome: domain.AccessTokenRejected, Detail: "the token is revoked or expired"}
		}
		access.Scopes = token.Scopes
		if expiresAt, err := time.Parse(time.DateOnly, token.ExpiresAt); err == nil {
			access.ExpiresAt = expiresAt
		}
	}
	canWrite := !scopesKnown || slices.Contains(token.Scopes, "api")
	if scopesKnown && !canWrite && !slices.Contains(token.Scopes, "read_api") {
		access.Outcome, access.Detail = domain.AccessMissingScope, "token lacks the api or read_api scope"
		return access
	}
	if remote == nil {
		access.Outcome, access.Detail = domain.AccessTokenValid, "repo rights need a workspace repo on "+host
		if !canWrite {
			access.Outcome, access.Detail = domain.AccessReadOnly, "token lacks api scope"
		}
		return access
	}
	access.Project = remote.Project
	project, err := client.Project(ctx, remote.Project)
	if errors.Is(err, gitlabapi.ErrNotFound) || errors.Is(err, gitlabapi.ErrForbidden) {
		access.Outcome, access.Detail = domain.AccessNoRepo, "no access to "+remote.Project
		return access
	}
	if failed, bad := gitLabFailure(err); bad {
		return failed
	}
	level := project.Permissions.AccessLevel()
	access.Role = gitLabRole(level)
	switch {
	case !canWrite:
		access.Outcome, access.Detail = domain.AccessReadOnly, "token lacks api scope"
	case level == gitlabapi.NoAccess:
		access.Outcome, access.Detail = domain.AccessCanPost, "not a member: posting works where the project lets anyone comment"
	case level < gitlabapi.ReporterAccess:
		access.Outcome, access.Detail = domain.AccessReadOnly, access.Role+" may not comment: Reporter or more can"
	case level < gitlabapi.DeveloperAccess:
		access.Outcome, access.Detail = domain.AccessCanPost, "approving may need Developer or more"
	default:
		access.Outcome = domain.AccessCanPost
	}
	if !scopesKnown {
		access.Detail = strings.TrimPrefix(access.Detail+"; scopes unknown before GitLab 15.5", "; ")
	}
	return access
}

func gitLabFailure(err error) (domain.ForgeAccess, bool) {
	switch {
	case err == nil:
		return domain.ForgeAccess{}, false
	case errors.Is(err, gitlabapi.ErrUnauthorized):
		return domain.ForgeAccess{Outcome: domain.AccessTokenRejected}, true
	}
	return domain.ForgeAccess{Outcome: domain.AccessFailed, Detail: err.Error()}, true
}

func gitLabRole(level int) string {
	switch {
	case level >= gitlabapi.OwnerAccess:
		return "Owner"
	case level >= gitlabapi.MaintainerAccess:
		return "Maintainer"
	case level >= gitlabapi.DeveloperAccess:
		return "Developer"
	case level >= gitlabapi.ReporterAccess:
		return "Reporter"
	case level >= gitlabapi.PlannerAccess:
		return "Planner"
	case level >= gitlabapi.GuestAccess:
		return "Guest"
	case level >= gitlabapi.MinimalAccess:
		return "Minimal access"
	}
	return ""
}

// checkForgejo learns a token's write scope from Forgejo's scope check,
// which runs before the handler: a review posted to pull request 0 is
// refused with 403 without write:repository, else is not found.
func checkForgejo(ctx context.Context, client *forgejoapi.Client, host string, remote *domain.RepoRemote) domain.ForgeAccess {
	if remote == nil {
		_, err := client.SearchRepositories(ctx, 1)
		if failed, bad := forgejoFailure(err); bad {
			return failed
		}
		return domain.ForgeAccess{Outcome: domain.AccessTokenValid, Detail: "repo and write checks need a workspace repo on " + host}
	}
	segments := strings.Split(remote.Project, "/")
	if len(segments) < 2 {
		return domain.ForgeAccess{Outcome: domain.AccessFailed, Detail: "remote names no owner/repo: " + remote.Project}
	}
	owner, name := segments[len(segments)-2], segments[len(segments)-1]
	access := domain.ForgeAccess{Project: owner + "/" + name}
	permissions, err := client.RepositoryPermissions(ctx, owner, name)
	if errors.Is(err, forgejoapi.ErrNotFound) {
		access.Outcome, access.Detail = domain.AccessNoRepo, "no access to "+access.Project
		return access
	}
	if failed, bad := forgejoFailure(err); bad {
		return failed
	}
	switch {
	case permissions.Admin:
		access.Role = "admin"
	case permissions.Push:
		access.Role = "write"
	case permissions.Pull:
		access.Role = "read"
	}
	probe := forgejoapi.CreatePullReviewOptions{Event: forgejoapi.ReviewStateComment}
	_, err = client.CreatePullReview(ctx, owner, name, 0, probe)
	switch {
	case errors.Is(err, forgejoapi.ErrNotFound):
		access.Outcome, access.Scopes = domain.AccessCanPost, []string{"write:repository"}
	case errors.Is(err, forgejoapi.ErrForbidden):
		access.Outcome, access.Detail = domain.AccessReadOnly, "token lacks write:repository"
	case errors.Is(err, forgejoapi.ErrUnauthorized):
		access.Outcome = domain.AccessTokenRejected
	case err == nil:
		access.Outcome, access.Detail = domain.AccessFailed, "the write probe on pull request 0 unexpectedly passed"
	default:
		access.Outcome, access.Detail = domain.AccessFailed, err.Error()
	}
	return access
}

func forgejoFailure(err error) (domain.ForgeAccess, bool) {
	switch {
	case err == nil:
		return domain.ForgeAccess{}, false
	case errors.Is(err, forgejoapi.ErrUnauthorized):
		return domain.ForgeAccess{Outcome: domain.AccessTokenRejected}, true
	case errors.Is(err, forgejoapi.ErrForbidden):
		return domain.ForgeAccess{Outcome: domain.AccessMissingScope, Detail: "token lacks read:repository"}, true
	}
	return domain.ForgeAccess{Outcome: domain.AccessFailed, Detail: err.Error()}, true
}
