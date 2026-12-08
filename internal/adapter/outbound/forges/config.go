package forges

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"strings"
	"sync"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

// Entry is one forge of forges.json.
type Entry struct {
	// Host is the host as the git remote URL names it, maybe an ssh alias.
	Host string `json:"host"`
	// Type is "forgejo" or "gitlab".
	Type string `json:"type"`
	// URL is where the forge serves its web UI and API; https://<Host> when empty.
	URL   string `json:"url,omitempty"`
	Token string `json:"token,omitempty"`
	// TokenCommand prints the token; it runs through sh -c.
	TokenCommand string `json:"token_command,omitempty"`
}

type configFile struct {
	Forges []Entry `json:"forges"`
}

// envTokens are the variables a forge type's token falls back to, in order.
var envTokens = map[string][]string{
	string(domain.ForgeForgejo): {"FORGEJO_TOKEN", "FORGEJO_ACCESS_TOKEN"},
	string(domain.ForgeGitLab):  {"GITLAB_TOKEN"},
}

// Load reads the forges file at path; a missing file configures no forge.
func Load(path string) ([]Entry, error) {
	if path == "" {
		return nil, nil
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var config configFile
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := validate(config.Forges); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return config.Forges, nil
}

// validate checks what the file format adds to domain.ValidateForges.
func validate(entries []Entry) error {
	for position, entry := range entries {
		if entry.Token != "" && entry.TokenCommand != "" {
			return fmt.Errorf("forge %d (%q): set token or token_command, not both", position+1, entry.Host)
		}
	}
	return domain.ValidateForges(toDomain(entries))
}

func toDomain(entries []Entry) []domain.ForgeEntry {
	converted := make([]domain.ForgeEntry, 0, len(entries))
	for _, entry := range entries {
		forgeEntry := domain.ForgeEntry{Host: entry.Host, Type: domain.ForgeType(entry.Type), URL: entry.URL, TokenSource: domain.TokenFromEnv}
		switch {
		case entry.Token != "":
			forgeEntry.TokenSource, forgeEntry.TokenValue = domain.TokenPlain, entry.Token
		case entry.TokenCommand != "":
			forgeEntry.TokenSource, forgeEntry.TokenValue = domain.TokenFromCommand, entry.TokenCommand
		}
		converted = append(converted, forgeEntry)
	}
	return converted
}

func fromDomain(forgeEntry domain.ForgeEntry) Entry {
	entry := Entry{Host: forgeEntry.Host, Type: string(forgeEntry.Type), URL: forgeEntry.URL}
	switch forgeEntry.TokenSource {
	case domain.TokenPlain:
		entry.Token = forgeEntry.TokenValue
	case domain.TokenFromCommand:
		entry.TokenCommand = forgeEntry.TokenValue
	}
	return entry
}

// tokenSource gives an entry's token: its own, its command's output or the
// environment's. The command runs on first use only, and again only after
// it failed.
type tokenSource struct {
	entry  Entry
	getenv func(string) string

	mutex   sync.Mutex
	fetched bool
	token   string
}

func (source *tokenSource) Token(ctx context.Context) (string, error) {
	switch {
	case source.entry.Token != "":
		return source.entry.Token, nil
	case source.entry.TokenCommand == "":
		for _, variable := range envTokens[source.entry.Type] {
			if token := source.getenv(variable); token != "" {
				return token, nil
			}
		}
		return "", nil
	}
	source.mutex.Lock()
	defer source.mutex.Unlock()
	if source.fetched {
		return source.token, nil
	}
	token, err := runTokenCommand(ctx, source.entry.TokenCommand)
	if err != nil {
		return "", err
	}
	source.token, source.fetched = token, true
	return token, nil
}

func runTokenCommand(ctx context.Context, command string) (string, error) {
	var stdout, stderr bytes.Buffer
	process := exec.CommandContext(ctx, "sh", "-c", command)
	process.Stdout, process.Stderr = &stdout, &stderr
	if err := process.Run(); err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return "", fmt.Errorf("token_command: %w: %s", err, message)
		}
		return "", fmt.Errorf("token_command: %w", err)
	}
	return strings.TrimSpace(stdout.String()), nil
}
