package forgejoapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(server.URL+"/", "secret", server.Client())
}

func TestSendsTokenAndDecodesVersion(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/version" {
			t.Errorf("path = %q", request.URL.Path)
		}
		if got := request.Header.Get("Authorization"); got != "token secret" {
			t.Errorf("Authorization = %q", got)
		}
		fmt.Fprint(writer, `{"version":"15.0.11+gitea-1.22.0"}`)
	})
	version, err := client.Version(context.Background())
	if err != nil || version != "15.0.11+gitea-1.22.0" {
		t.Fatalf("Version() = %q, %v", version, err)
	}
}

func TestOmitsAuthorizationWithoutToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if _, present := request.Header["Authorization"]; present {
			t.Error("Authorization sent without a token")
		}
		fmt.Fprint(writer, `{"version":"1"}`)
	}))
	defer server.Close()
	if _, err := New(server.URL, "", nil).Version(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStatusErrorsMatchSentinels(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusUnauthorized, ErrUnauthorized},
		{http.StatusForbidden, ErrForbidden},
		{http.StatusNotFound, ErrNotFound},
	}
	for _, testCase := range cases {
		client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(testCase.status)
			fmt.Fprint(writer, `{"message":"nope","url":"https://example.com/api/swagger"}`)
		})
		_, err := client.Repository(context.Background(), "owner", "repo")
		if !errors.Is(err, testCase.want) {
			t.Errorf("status %d: err = %v, want %v", testCase.status, err, testCase.want)
		}
		var statusError *StatusError
		if !errors.As(err, &statusError) || statusError.Message != "nope" {
			t.Errorf("status %d: StatusError = %+v", testCase.status, statusError)
		}
	}
}

func TestUnprocessableIsNoSentinel(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(writer, `{"message":"review event COMMENT requires a body or a comment"}`)
	})
	_, err := client.CreatePullReview(context.Background(), "owner", "repo", 1, CreatePullReviewOptions{Event: ReviewStateComment})
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v", err)
	}
}

func TestPullRequestsPassesStateAndPage(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		query := request.URL.Query()
		if request.URL.Path != "/api/v1/repos/owner/repo/pulls" || query.Get("state") != "open" || query.Get("page") != "2" || query.Get("limit") != "50" {
			t.Errorf("request = %s", request.URL)
		}
		fmt.Fprint(writer, `[{"number":7,"draft":true,"merge_base":"mb","head":{"label":"feature","ref":"feature","sha":"h","repo":{"full_name":"owner/repo"}},"base":{"ref":"develop","sha":"b"}}]`)
	})
	pullRequests, err := client.PullRequests(context.Background(), "owner", "repo", "open", 2)
	if err != nil || len(pullRequests) != 1 {
		t.Fatalf("PullRequests() = %v, %v", pullRequests, err)
	}
	pullRequest := pullRequests[0]
	if pullRequest.Number != 7 || !pullRequest.Draft || pullRequest.MergeBase != "mb" || pullRequest.Head.Repo.FullName != "owner/repo" || pullRequest.Base.SHA != "b" {
		t.Errorf("pull request = %+v", pullRequest)
	}
}

func TestPullReviewsReadsEveryPage(t *testing.T) {
	const total = 120
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		page, _ := strconv.Atoi(request.URL.Query().Get("page"))
		var reviews []PullReview
		for id := (page-1)*pageSize + 1; id <= min(page*pageSize, total); id++ {
			reviews = append(reviews, PullReview{ID: int64(id)})
		}
		if reviews == nil {
			reviews = []PullReview{}
		}
		json.NewEncoder(writer).Encode(reviews)
	})
	reviews, err := client.PullReviews(context.Background(), "owner", "repo", 3)
	if err != nil || len(reviews) != total || reviews[total-1].ID != total {
		t.Fatalf("PullReviews() = %d reviews, %v", len(reviews), err)
	}
}

func TestPullReviewCommentsDecodesLineFields(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/repos/owner/repo/pulls/3/reviews/9/comments" {
			t.Errorf("path = %q", request.URL.Path)
		}
		fmt.Fprint(writer, `[{"id":1,"pull_request_review_id":9,"path":"a.go","position":0,"original_position":4,"commit_id":"c","diff_hunk":"@@ -1,4 +1,3 @@","resolver":{"login":"rev"},"user":{"login":"author"}}]`)
	})
	comments, err := client.PullReviewComments(context.Background(), "owner", "repo", 3, 9)
	if err != nil || len(comments) != 1 {
		t.Fatalf("PullReviewComments() = %v, %v", comments, err)
	}
	comment := comments[0]
	if comment.ReviewID != 9 || comment.OriginalPosition != 4 || comment.Position != 0 || comment.Resolver.Login != "rev" || comment.User.Login != "author" {
		t.Errorf("comment = %+v", comment)
	}
}

func TestIssueCommentsDecodesTheConversation(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet || request.URL.Path != "/api/v1/repos/owner/repo/issues/3/comments" {
			t.Errorf("%s %q", request.Method, request.URL.Path)
		}
		fmt.Fprint(writer, `[{"id":979,"body":"lgtm","user":{"login":"bob"},"created_at":"2026-11-29T17:29:05Z","html_url":"https://x/issues/3#issuecomment-979"}]`)
	})
	comments, err := client.IssueComments(context.Background(), "owner", "repo", 3)
	if err != nil || len(comments) != 1 {
		t.Fatalf("IssueComments() = %v, %v", comments, err)
	}
	comment := comments[0]
	if comment.ID != 979 || comment.Body != "lgtm" || comment.User.Login != "bob" || comment.CreatedAt.Year() != 2026 {
		t.Errorf("comment = %+v", comment)
	}
}

func TestCreatePullReviewPostsOptions(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v1/repos/owner/repo/pulls/3/reviews" {
			t.Errorf("request = %s %s", request.Method, request.URL)
		}
		if request.Header.Get("Content-Type") != "application/json" {
			t.Errorf("Content-Type = %q", request.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(request.Body)
		want := `{"event":"REQUEST_CHANGES","body":"summary","commit_id":"head","comments":[{"path":"a.go","body":"fix","new_position":3},{"path":"b.go","body":"why","old_position":2}]}`
		if string(body) != want {
			t.Errorf("body = %s\nwant  %s", body, want)
		}
		fmt.Fprint(writer, `{"id":42,"state":"REQUEST_CHANGES"}`)
	})
	review, err := client.CreatePullReview(context.Background(), "owner", "repo", 3, CreatePullReviewOptions{
		Event:    ReviewStateRequestChanges,
		Body:     "summary",
		CommitID: "head",
		Comments: []CreatePullReviewComment{
			{Path: "a.go", Body: "fix", NewPosition: 3},
			{Path: "b.go", Body: "why", OldPosition: 2},
		},
	})
	if err != nil || review.ID != 42 {
		t.Fatalf("CreatePullReview() = %+v, %v", review, err)
	}
}

func TestRawFileEscapesPathSegments(t *testing.T) {
	client := newTestClient(t, func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.EscapedPath() != "/api/v1/repos/owner/repo/raw/dir/a%20b%3F.go" || request.URL.Query().Get("ref") != "abc" {
			t.Errorf("request = %s", request.URL)
		}
		fmt.Fprint(writer, "package main\n")
	})
	content, err := client.RawFile(context.Background(), "owner", "repo", "abc", "dir/a b?.go")
	if err != nil || string(content) != "package main\n" {
		t.Fatalf("RawFile() = %q, %v", content, err)
	}
}
