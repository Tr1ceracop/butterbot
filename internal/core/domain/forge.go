package domain

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrNoSuchForge: no forge entry has the host.
	ErrNoSuchForge = errors.New("no forge with that host")
	// ErrInvalidForge: a forge entry breaks a rule of ValidateForges.
	ErrInvalidForge = errors.New("invalid forge")
)

// ForgeType is the API a forge serves.
type ForgeType string

const (
	// ForgeForgejo also stands for Gitea, which serves the same API.
	ForgeForgejo ForgeType = "forgejo"
	ForgeGitLab  ForgeType = "gitlab"
)

// TokenSourceKind says where a forge entry's access token comes from.
type TokenSourceKind string

const (
	// TokenFromEnv takes the token from the forge type's environment variables.
	TokenFromEnv TokenSourceKind = "env"
	// TokenFromCommand runs TokenValue and takes what it prints.
	TokenFromCommand TokenSourceKind = "command"
	// TokenPlain is TokenValue itself, kept in the configuration.
	TokenPlain TokenSourceKind = "token"
)

// ForgeEntry is a forge merge requests are looked up on. Its token only
// ever goes to its own host.
type ForgeEntry struct {
	// Host is the host as git remote URLs name it, maybe an ssh alias.
	Host string
	Type ForgeType
	// URL is where the forge serves its web UI and API; https://<Host> when empty.
	URL         string
	TokenSource TokenSourceKind
	// TokenValue is the command or the plain token; empty for TokenFromEnv.
	TokenValue string
}

// SameHost tells whether host names the entry's host; hosts are case-insensitive.
func (entry ForgeEntry) SameHost(host string) bool {
	return strings.EqualFold(entry.Host, host)
}

// ValidateForges checks each entry and that no host is listed twice.
func ValidateForges(entries []ForgeEntry) error {
	seen := map[string]bool{}
	for position, entry := range entries {
		name := fmt.Sprintf("forge %d", position+1)
		if strings.TrimSpace(entry.Host) == "" {
			return fmt.Errorf("%w: %s has no host", ErrInvalidForge, name)
		}
		name = fmt.Sprintf("forge %q", entry.Host)
		if strings.ContainsAny(entry.Host, "/ \t") {
			return fmt.Errorf("%w: %s: a host has no slashes or spaces", ErrInvalidForge, name)
		}
		host := strings.ToLower(entry.Host)
		if seen[host] {
			return fmt.Errorf("%w: %s is listed twice", ErrInvalidForge, name)
		}
		seen[host] = true
		if entry.Type != ForgeForgejo && entry.Type != ForgeGitLab {
			return fmt.Errorf("%w: %s: type %q is neither %q nor %q", ErrInvalidForge, name, entry.Type, ForgeForgejo, ForgeGitLab)
		}
		switch entry.TokenSource {
		case TokenFromEnv:
			if entry.TokenValue != "" {
				return fmt.Errorf("%w: %s: a token from the environment has no value", ErrInvalidForge, name)
			}
		case TokenFromCommand, TokenPlain:
			if strings.TrimSpace(entry.TokenValue) == "" {
				return fmt.Errorf("%w: %s: the %s is empty", ErrInvalidForge, name, entry.TokenSource)
			}
		default:
			return fmt.Errorf("%w: %s: unknown token source %q", ErrInvalidForge, name, entry.TokenSource)
		}
		if entry.URL != "" {
			parsed, err := url.Parse(entry.URL)
			if err != nil || parsed.Host == "" || parsed.Scheme != "https" && parsed.Scheme != "http" {
				return fmt.Errorf("%w: %s: url %q is no http(s) URL", ErrInvalidForge, name, entry.URL)
			}
		}
	}
	return nil
}

// ForgeListing is an entry as the forge list shows it.
type ForgeListing struct {
	Entry ForgeEntry
	// TokenVariable names the environment variable a TokenFromEnv entry's
	// token comes from, "" when none of its type's is set.
	TokenVariable string
}

// ForgeList is the configured forges, in their order.
type ForgeList struct {
	// Location is where they are configured, e.g. the file's path.
	Location string
	Forges   []ForgeListing
}

// RepoRemote is where a workspace repo's remote points.
type RepoRemote struct {
	Repo WorkspaceRepo
	// Host is named as forge entries name it: an http(s) remote's with its
	// port, an ssh remote's without.
	Host string
	// Project is the repo's path on the host, e.g. "group/sub/repo".
	Project string
}

// ForgeAccessOutcome is what testing a forge entry's token found.
type ForgeAccessOutcome string

const (
	// AccessCanPost: the token may post reviews on Project.
	AccessCanPost ForgeAccessOutcome = "can post"
	// AccessTokenValid: the token works, but without a workspace repo on
	// the host its rights on a repo stay unknown.
	AccessTokenValid ForgeAccessOutcome = "token valid"
	// AccessReadOnly: the token may read but not post.
	AccessReadOnly ForgeAccessOutcome = "read only"
	// AccessNoToken: the entry yields no token.
	AccessNoToken ForgeAccessOutcome = "no token"
	// AccessTokenRejected: the forge refuses the token.
	AccessTokenRejected ForgeAccessOutcome = "token rejected"
	// AccessMissingScope: the token lacks the scope to read merge requests.
	AccessMissingScope ForgeAccessOutcome = "missing scope"
	// AccessNoRepo: the token works but cannot reach Project.
	AccessNoRepo ForgeAccessOutcome = "no repo access"
	// AccessFailed: the test itself failed, e.g. the forge is unreachable.
	AccessFailed ForgeAccessOutcome = "failed"
)

// ForgeAccess is the result of testing a forge entry's token.
type ForgeAccess struct {
	Outcome ForgeAccessOutcome
	// Project is the repo the rights were checked on, "" for none.
	Project string
	// Role is the token owner's role on Project, e.g. "Maintainer" or "write".
	Role string
	// Scopes are the token's scopes as the forge names them, when it tells.
	Scopes []string
	// ExpiresAt is zero for a token that does not expire or does not say.
	ExpiresAt time.Time
	// Detail says why, or what else to know, e.g. which scope is missing.
	Detail string
}

// expiryWarning is how long before its expiry a token is warned about.
const expiryWarning = 14 * 24 * time.Hour

// ExpiresSoon tells whether the token expires within two weeks of now.
func (access ForgeAccess) ExpiresSoon(now time.Time) bool {
	return !access.ExpiresAt.IsZero() && access.ExpiresAt.Sub(now) < expiryWarning
}

// ForgeAccessSeverity grades an outcome for the user.
type ForgeAccessSeverity int

const (
	AccessGood ForgeAccessSeverity = iota
	AccessWarning
	AccessBad
)

func (access ForgeAccess) Severity(now time.Time) ForgeAccessSeverity {
	switch access.Outcome {
	case AccessCanPost, AccessTokenValid:
		if access.ExpiresSoon(now) {
			return AccessWarning
		}
		return AccessGood
	case AccessReadOnly:
		return AccessWarning
	}
	return AccessBad
}
