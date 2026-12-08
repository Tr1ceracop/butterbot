// Package gitlabapi is a client for the GitLab REST API v4.
package gitlabapi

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
	ErrUnauthorized = errors.New("gitlab: unauthorized")
	ErrForbidden    = errors.New("gitlab: forbidden")
	ErrNotFound     = errors.New("gitlab: not found")
	// ErrUnexpectedAnswer: a 2xx answer that is not the JSON asked for.
	ErrUnexpectedAnswer = errors.New("gitlab: unexpected answer")
)

// APIError is a non-2xx answer. It unwraps to ErrUnauthorized, ErrForbidden
// or ErrNotFound for 401, 403 and 404.
type APIError struct {
	Method     string
	Path       string
	StatusCode int
	// Message is GitLab's "message" or "error" field, else the raw body.
	Message string
	// GitLabShaped: the body is JSON with a "message" or "error" field, as
	// GitLab answers, rather than some other server's error page.
	GitLabShaped bool
}

func (apiError *APIError) Error() string {
	return fmt.Sprintf("gitlab %s %s: %d %s", apiError.Method, apiError.Path, apiError.StatusCode, apiError.Message)
}

func (apiError *APIError) Unwrap() error {
	switch apiError.StatusCode {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound:
		return ErrNotFound
	}
	return nil
}

type Client struct {
	baseURL    string
	token      string
	httpClient *http.Client
}

// New returns a client for the instance at baseURL, e.g. "https://gitlab.com".
// An empty token sends no PRIVATE-TOKEN; a nil httpClient uses http.DefaultClient.
func New(baseURL, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &Client{baseURL: strings.TrimSuffix(baseURL, "/"), token: token, httpClient: httpClient}
}

// ProjectID is a project's path as the API takes it in place of a numeric ID:
// "group/sub/repo" becomes "group%2Fsub%2Frepo".
func ProjectID(projectPath string) string {
	return url.PathEscape(projectPath)
}

const perPage = 100

// getAll follows X-Next-Page until it is empty, appending each page to out.
func getAll[Item any](ctx context.Context, client *Client, path string, query url.Values) ([]Item, error) {
	if query == nil {
		query = url.Values{}
	}
	query.Set("per_page", strconv.Itoa(perPage))
	var items []Item
	page := "1"
	for page != "" {
		query.Set("page", page)
		var pageItems []Item
		header, err := client.do(ctx, http.MethodGet, path, query, nil, &pageItems)
		if err != nil {
			return nil, err
		}
		items = append(items, pageItems...)
		page = header.Get("X-Next-Page")
	}
	return items, nil
}

func (client *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	_, err := client.do(ctx, http.MethodGet, path, query, nil, out)
	return err
}

func (client *Client) post(ctx context.Context, path string, body, out any) error {
	_, err := client.do(ctx, http.MethodPost, path, nil, body, out)
	return err
}

func (client *Client) put(ctx context.Context, path string, body, out any) error {
	_, err := client.do(ctx, http.MethodPut, path, nil, body, out)
	return err
}

func (client *Client) delete(ctx context.Context, path string) error {
	_, err := client.do(ctx, http.MethodDelete, path, nil, nil, nil)
	return err
}

// do sends path (relative to /api/v4, already escaped) and decodes a JSON
// answer into out unless out is nil.
func (client *Client) do(ctx context.Context, method, path string, query url.Values, body, out any) (http.Header, error) {
	target := client.baseURL + "/api/v4" + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if client.token != "" {
		request.Header.Set("PRIVATE-TOKEN", client.token)
	}
	response, err := client.httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, newAPIError(method, path, response.StatusCode, responseBody)
	}
	if out == nil || len(bytes.TrimSpace(responseBody)) == 0 {
		return response.Header, nil
	}
	if err := json.Unmarshal(responseBody, out); err != nil {
		return nil, fmt.Errorf("%w: %s %s: %v", ErrUnexpectedAnswer, method, path, err)
	}
	return response.Header, nil
}

func newAPIError(method, path string, statusCode int, body []byte) *APIError {
	apiError := &APIError{Method: method, Path: path, StatusCode: statusCode, Message: strings.TrimSpace(string(body))}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil {
		return apiError
	}
	for _, key := range []string{"message", "error"} {
		raw, found := fields[key]
		if !found {
			continue
		}
		apiError.GitLabShaped = true
		var text string
		if json.Unmarshal(raw, &text) == nil {
			apiError.Message = text
		} else {
			apiError.Message = string(raw)
		}
		return apiError
	}
	return apiError
}
