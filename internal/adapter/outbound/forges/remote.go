package forges

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/port"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/headrefs"
)

var _ port.RepoRemoteSource = RemoteSource{}

// RemoteSource names a repo's remote as forges.json names hosts, the way
// the Forgejo and GitLab adapters match them.
type RemoteSource struct{}

func (RemoteSource) Remote(ctx context.Context, repo domain.WorkspaceRepo) (domain.RepoRemote, error) {
	head, err := headrefs.Read(ctx, repo.Path, repo.Branch)
	if errors.Is(err, headrefs.ErrNoRemote) {
		return domain.RepoRemote{}, fmt.Errorf("%w: %v", domain.ErrUnknownForge, err)
	}
	if err != nil {
		return domain.RepoRemote{}, err
	}
	host, project, err := parseRemote(head.RemoteURL)
	if err != nil {
		return domain.RepoRemote{}, fmt.Errorf("%w: %v", domain.ErrUnknownForge, err)
	}
	return domain.RepoRemote{Repo: repo, Host: host, Project: project}, nil
}

// parseRemote reads scp-like ("git@host:group/repo.git"), ssh:// and
// http(s):// remote URLs. An ssh remote's port is the ssh daemon's, so its
// host is named without it.
func parseRemote(remoteURL string) (host, project string, err error) {
	remoteURL = strings.TrimSpace(remoteURL)
	var path string
	if strings.Contains(remoteURL, "://") {
		parsed, parseErr := url.Parse(remoteURL)
		if parseErr != nil {
			return "", "", fmt.Errorf("parse remote %q: %w", remoteURL, parseErr)
		}
		switch parsed.Scheme {
		case "http", "https":
			host = parsed.Host
		case "ssh", "git+ssh", "ssh+git", "git":
			host = parsed.Hostname()
		default:
			return "", "", fmt.Errorf("remote %q: unsupported scheme %q", remoteURL, parsed.Scheme)
		}
		path = parsed.Path
	} else {
		userHost, rest, found := strings.Cut(remoteURL, ":")
		if !found || strings.Contains(userHost, "/") {
			return "", "", fmt.Errorf("remote %q is a local path", remoteURL)
		}
		host = userHost[strings.LastIndex(userHost, "@")+1:]
		path = rest
	}
	project = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	if host == "" || !strings.Contains(project, "/") {
		return "", "", fmt.Errorf("remote %q names no owner/repo on a host", remoteURL)
	}
	return host, project, nil
}
