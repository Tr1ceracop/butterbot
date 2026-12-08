package forgejo

import (
	"fmt"
	"net/url"
	"strings"
)

// remoteRepo is a repo on a forge as a git remote URL names it.
type remoteRepo struct {
	// Host is the remote's host, with the port for http(s) remotes.
	Host  string
	Owner string
	Name  string
}

func (remote remoteRepo) FullName() string {
	return remote.Owner + "/" + remote.Name
}

// parseRemoteURL reads ssh ("ssh://git@host:222/owner/repo.git"), scp-like
// ("git@host:owner/repo.git") and http(s) remote URLs. An ssh remote's
// port is the ssh daemon's, so its host is named without it.
func parseRemoteURL(rawURL string) (remoteRepo, error) {
	rawURL = strings.TrimSpace(rawURL)
	if strings.Contains(rawURL, "://") {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			return remoteRepo{}, fmt.Errorf("parse remote %q: %w", rawURL, err)
		}
		switch parsed.Scheme {
		case "ssh", "git+ssh", "ssh+git", "git":
			return remoteFromPath(rawURL, parsed.Hostname(), parsed.Path)
		case "http", "https":
			return remoteFromPath(rawURL, parsed.Host, parsed.Path)
		}
		return remoteRepo{}, fmt.Errorf("remote %q: unsupported scheme %q", rawURL, parsed.Scheme)
	}
	colon := strings.Index(rawURL, ":")
	slash := strings.Index(rawURL, "/")
	if colon <= 0 || slash >= 0 && slash < colon {
		return remoteRepo{}, fmt.Errorf("remote %q is a local path", rawURL)
	}
	host := rawURL[:colon]
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[at+1:]
	}
	return remoteFromPath(rawURL, host, rawURL[colon+1:])
}

// remoteFromPath takes owner and repo from the path's last two segments;
// segments before them are the forge's sub-path.
func remoteFromPath(rawURL, host, path string) (remoteRepo, error) {
	var segments []string
	for segment := range strings.SplitSeq(path, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	if host == "" || len(segments) < 2 {
		return remoteRepo{}, fmt.Errorf("remote %q names no owner/repo on a host", rawURL)
	}
	count := len(segments)
	name := strings.TrimSuffix(segments[count-1], ".git")
	if name == "" {
		return remoteRepo{}, fmt.Errorf("remote %q names no repo", rawURL)
	}
	return remoteRepo{Host: host, Owner: segments[count-2], Name: name}, nil
}
