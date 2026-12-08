package gitlab

import (
	"fmt"
	"net/url"
	"strings"
)

// remoteLocation is where a git remote's project lives on a forge.
type remoteLocation struct {
	// Host keys configuration and tokens: the host name, with the port for
	// http(s) remotes on a non-default one.
	Host string
	// Project is the path below the instance, nested groups included.
	Project string
}

// parseRemote reads scp-like ssh ("git@host:group/repo.git"), ssh:// and
// http(s):// remote URLs. An ssh remote's port is the ssh daemon's, so its
// host is named without it.
func parseRemote(remoteURL string) (remoteLocation, error) {
	remoteURL = strings.TrimSpace(remoteURL)
	if !strings.Contains(remoteURL, "://") {
		return parseScpLike(remoteURL)
	}
	parsed, err := url.Parse(remoteURL)
	if err != nil {
		return remoteLocation{}, fmt.Errorf("parse remote %q: %w", remoteURL, err)
	}
	project := projectPath(parsed.Path)
	if parsed.Hostname() == "" || project == "" {
		return remoteLocation{}, fmt.Errorf("remote %q names no host and project", remoteURL)
	}
	switch parsed.Scheme {
	case "http", "https":
		return remoteLocation{Host: parsed.Host, Project: project}, nil
	case "ssh", "git+ssh", "ssh+git", "git":
		return remoteLocation{Host: parsed.Hostname(), Project: project}, nil
	}
	return remoteLocation{}, fmt.Errorf("remote %q: unsupported scheme %q", remoteURL, parsed.Scheme)
}

func parseScpLike(remoteURL string) (remoteLocation, error) {
	userHost, path, found := strings.Cut(remoteURL, ":")
	if !found || strings.Contains(userHost, "/") {
		return remoteLocation{}, fmt.Errorf("remote %q is no URL", remoteURL)
	}
	host := userHost
	if at := strings.LastIndex(userHost, "@"); at >= 0 {
		host = userHost[at+1:]
	}
	project := projectPath(path)
	if host == "" || project == "" {
		return remoteLocation{}, fmt.Errorf("remote %q names no host and project", remoteURL)
	}
	return remoteLocation{Host: host, Project: project}, nil
}

func projectPath(path string) string {
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	return strings.TrimSuffix(path, "/")
}
