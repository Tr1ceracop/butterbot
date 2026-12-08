package forgejoapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// RepositoryPermissions are the requesting user's rights on a repo.
type RepositoryPermissions struct {
	Admin bool `json:"admin"`
	Push  bool `json:"push"`
	Pull  bool `json:"pull"`
}

func (client *Client) RepositoryPermissions(ctx context.Context, owner, repo string) (RepositoryPermissions, error) {
	var repository struct {
		Permissions RepositoryPermissions `json:"permissions"`
	}
	err := client.do(ctx, http.MethodGet, repoPath(owner, repo), nil, nil, &repository)
	return repository.Permissions, err
}

// SearchRepositories returns up to limit repos the token may see.
func (client *Client) SearchRepositories(ctx context.Context, limit int) ([]Repository, error) {
	var result struct {
		Data []Repository `json:"data"`
	}
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	err := client.do(ctx, http.MethodGet, "/repos/search", query, nil, &result)
	return result.Data, err
}
