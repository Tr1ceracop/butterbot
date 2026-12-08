package gitlabapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenMergeRequestsFollowsPagesWithProjectPathAsID(t *testing.T) {
	var requestedPaths []string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requestedPaths = append(requestedPaths, request.URL.EscapedPath())
		if request.Header.Get("PRIVATE-TOKEN") != "secret" {
			t.Errorf("token header %q", request.Header.Get("PRIVATE-TOKEN"))
		}
		query := request.URL.Query()
		if query.Get("source_branch") != "feature/x" || query.Get("state") != "opened" {
			t.Errorf("query %v", query)
		}
		page := query.Get("page")
		if page == "1" {
			writer.Header().Set("X-Next-Page", "2")
		}
		fmt.Fprintf(writer, `[{"iid": %s, "diff_refs": {"head_sha": "h%s"}}]`, page, page)
	}))
	defer server.Close()
	client := New(server.URL, "secret", nil)

	mergeRequests, err := client.OpenMergeRequests(context.Background(), "group/sub/repo", "feature/x")
	if err != nil {
		t.Fatal(err)
	}
	if len(mergeRequests) != 2 || mergeRequests[0].IID != 1 || mergeRequests[1].DiffRefs.HeadSHA != "h2" {
		t.Errorf("merge requests %+v", mergeRequests)
	}
	for _, path := range requestedPaths {
		if path != "/api/v4/projects/group%2Fsub%2Frepo/merge_requests" {
			t.Errorf("path %s", path)
		}
	}
}

func TestErrorsAreTyped(t *testing.T) {
	cases := []struct {
		status       int
		body         string
		want         error
		gitLabShaped bool
	}{
		{http.StatusUnauthorized, `{"message":"401 Unauthorized"}`, ErrUnauthorized, true},
		{http.StatusForbidden, `{"message":"403 Forbidden"}`, ErrForbidden, true},
		{http.StatusNotFound, `<html>not here</html>`, ErrNotFound, false},
		{http.StatusBadRequest, `{"error":"note is missing"}`, nil, true},
	}
	for _, testCase := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(testCase.status)
			fmt.Fprint(writer, testCase.body)
		}))
		_, err := New(server.URL, "", nil).Version(context.Background())
		server.Close()
		var apiError *APIError
		if !errors.As(err, &apiError) || apiError.StatusCode != testCase.status || apiError.GitLabShaped != testCase.gitLabShaped {
			t.Errorf("%d: %v", testCase.status, err)
			continue
		}
		if testCase.want != nil && !errors.Is(err, testCase.want) {
			t.Errorf("%d: %v is not %v", testCase.status, err, testCase.want)
		}
	}
}

func TestCreateDraftNoteSendsPosition(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.EscapedPath() != "/api/v4/projects/group%2Frepo/merge_requests/7/draft_notes" {
			t.Errorf("%s %s", request.Method, request.URL.EscapedPath())
		}
		if err := json.NewDecoder(request.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		fmt.Fprint(writer, `{"id": 42}`)
	}))
	defer server.Close()
	newLine := 12
	draft := NewDraftNote{Note: "nit", Position: &Position{
		BaseSHA: "b", StartSHA: "s", HeadSHA: "h", PositionType: "text",
		OldPath: "a.go", NewPath: "a.go", NewLine: &newLine,
	}}

	created, err := New(server.URL, "t", nil).CreateDraftNote(context.Background(), "group/repo", 7, draft)
	if err != nil || created.ID != 42 {
		t.Fatalf("created %+v, err %v", created, err)
	}
	position := received["position"].(map[string]any)
	if position["new_line"] != float64(12) || position["position_type"] != "text" || position["head_sha"] != "h" {
		t.Errorf("position %v", position)
	}
	if _, hasOldLine := position["old_line"]; hasOldLine {
		t.Errorf("old_line sent for an added line: %v", position)
	}
}
