// Package forgejoapi is a client for the parts of the Forgejo REST API v1
// butterbot uses. Gitea serves the same API.
package forgejoapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var (
	ErrUnauthorized = errors.New("forgejo: unauthorized")
	ErrForbidden    = errors.New("forgejo: forbidden")
	ErrNotFound     = errors.New("forgejo: not found")
)

// StatusError is a response with a non-2xx status. It matches
// ErrUnauthorized, ErrForbidden and ErrNotFound with errors.Is.
type StatusError struct {
	Method     string
	Path       string
	StatusCode int
	Message    string
}

func (statusError *StatusError) Error() string {
	text := fmt.Sprintf("forgejo: %s %s: %d %s", statusError.Method, statusError.Path, statusError.StatusCode, http.StatusText(statusError.StatusCode))
	if statusError.Message != "" {
		text += ": " + statusError.Message
	}
	return text
}

func (statusError *StatusError) Unwrap() error {
	switch statusError.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound:
		return ErrNotFound
	}
	return nil
}

// pageSize is the limit asked for per page. Instances may cap it lower
// (MAX_RESPONSE_ITEMS), so only an empty page ends a listing.
const pageSize = 50

type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// New returns a client for the instance at baseURL, e.g.
// "https://codeberg.org". An empty token sends no Authorization header; a
// nil httpClient uses http.DefaultClient.
func New(baseURL, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), token: token, httpClient: httpClient}
}

func (client *Client) Version(ctx context.Context) (string, error) {
	var version ServerVersion
	if err := client.do(ctx, http.MethodGet, "/version", nil, nil, &version); err != nil {
		return "", err
	}
	return version.Version, nil
}

func (client *Client) Repository(ctx context.Context, owner, repo string) (Repository, error) {
	var repository Repository
	err := client.do(ctx, http.MethodGet, repoPath(owner, repo), nil, nil, &repository)
	return repository, err
}

// PullRequests returns one page (1-based) of the repo's pull requests in
// state "open", "closed" or "all"; an empty page is past the last.
func (client *Client) PullRequests(ctx context.Context, owner, repo, state string, page int) ([]PullRequest, error) {
	query := url.Values{"state": {state}}
	addPage(query, page)
	var pullRequests []PullRequest
	err := client.do(ctx, http.MethodGet, repoPath(owner, repo)+"/pulls", query, nil, &pullRequests)
	return pullRequests, err
}

func (client *Client) PullRequest(ctx context.Context, owner, repo string, index int) (PullRequest, error) {
	var pullRequest PullRequest
	err := client.do(ctx, http.MethodGet, pullPath(owner, repo, index), nil, nil, &pullRequest)
	return pullRequest, err
}

// PullReviews returns all reviews of the pull request, reading every page.
func (client *Client) PullReviews(ctx context.Context, owner, repo string, index int) ([]PullReview, error) {
	var reviews []PullReview
	for page := 1; ; page++ {
		query := url.Values{}
		addPage(query, page)
		var pageReviews []PullReview
		if err := client.do(ctx, http.MethodGet, pullPath(owner, repo, index)+"/reviews", query, nil, &pageReviews); err != nil {
			return nil, err
		}
		if len(pageReviews) == 0 {
			return reviews, nil
		}
		reviews = append(reviews, pageReviews...)
	}
}

func (client *Client) PullReviewComments(ctx context.Context, owner, repo string, index int, reviewID int64) ([]PullReviewComment, error) {
	var comments []PullReviewComment
	err := client.do(ctx, http.MethodGet, reviewPath(owner, repo, index, reviewID)+"/comments", nil, nil, &comments)
	return comments, err
}

// IssueComments lists the conversation's comments of an issue or pull
// request, all at once: the endpoint has no pages. Events such as pushes
// or label changes are not comments.
func (client *Client) IssueComments(ctx context.Context, owner, repo string, index int) ([]IssueComment, error) {
	var comments []IssueComment
	err := client.do(ctx, http.MethodGet, repoPath(owner, repo)+"/issues/"+strconv.Itoa(index)+"/comments", nil, nil, &comments)
	return comments, err
}

func (client *Client) CreatePullReview(ctx context.Context, owner, repo string, index int, options CreatePullReviewOptions) (PullReview, error) {
	var review PullReview
	err := client.do(ctx, http.MethodPost, pullPath(owner, repo, index)+"/reviews", nil, options, &review)
	return review, err
}

// ResolvePullReviewConversation resolves or unresolves the review
// conversation of the line comment commentID, any of its comments.
// Releases up to v17 lack these routes and answer 404.
func (client *Client) ResolvePullReviewConversation(ctx context.Context, owner, repo string, commentID int64, resolved bool) error {
	action := "/unresolve"
	if resolved {
		action = "/resolve"
	}
	path := repoPath(owner, repo) + "/pulls/comments/" + strconv.FormatInt(commentID, 10) + action
	return client.do(ctx, http.MethodPost, path, nil, nil, nil)
}

// CurrentUser is the token's user; Forgejo needs the read:user scope for it.
func (client *Client) CurrentUser(ctx context.Context) (User, error) {
	var user User
	err := client.do(ctx, http.MethodGet, "/user", nil, nil, &user)
	return user, err
}

// RawFile returns the file at filePath in the tree of ref (a branch, tag or commit).
func (client *Client) RawFile(ctx context.Context, owner, repo, ref, filePath string) ([]byte, error) {
	segments := strings.Split(filePath, "/")
	for position, segment := range segments {
		segments[position] = url.PathEscape(segment)
	}
	query := url.Values{"ref": {ref}}
	var content bytes.Buffer
	err := client.do(ctx, http.MethodGet, repoPath(owner, repo)+"/raw/"+strings.Join(segments, "/"), query, nil, &content)
	return content.Bytes(), err
}

func repoPath(owner, repo string) string {
	return "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
}

func pullPath(owner, repo string, index int) string {
	return repoPath(owner, repo) + "/pulls/" + strconv.Itoa(index)
}

func reviewPath(owner, repo string, index int, reviewID int64) string {
	return pullPath(owner, repo, index) + "/reviews/" + strconv.FormatInt(reviewID, 10)
}

func addPage(query url.Values, page int) {
	query.Set("page", strconv.Itoa(max(page, 1)))
	query.Set("limit", strconv.Itoa(pageSize))
}

// do sends the request; a *bytes.Buffer result receives the raw body,
// anything else is decoded from JSON.
func (client *Client) do(ctx context.Context, method, path string, query url.Values, payload, result any) error {
	endpoint := client.baseURL + "/api/v1" + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var requestBody io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("forgejo: encode %s %s: %w", method, path, err)
		}
		requestBody = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint, requestBody)
	if err != nil {
		return fmt.Errorf("forgejo: %s %s: %w", method, path, err)
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if client.token != "" {
		request.Header.Set("Authorization", "token "+client.token)
	}
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("forgejo: %s %s: %w", method, path, err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return statusError(method, path, response)
	}
	if raw, ok := result.(*bytes.Buffer); ok {
		_, err = raw.ReadFrom(response.Body)
	} else if result != nil {
		err = json.NewDecoder(response.Body).Decode(result)
	}
	if err != nil {
		return fmt.Errorf("forgejo: read %s %s: %w", method, path, err)
	}
	return nil
}

func statusError(method, path string, response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var apiError struct {
		Message string `json:"message"`
	}
	message := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &apiError) == nil && apiError.Message != "" {
		message = apiError.Message
	}
	return &StatusError{Method: method, Path: path, StatusCode: response.StatusCode, Message: message}
}
