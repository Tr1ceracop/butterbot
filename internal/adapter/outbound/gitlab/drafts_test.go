package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/gitlabapi"
)

// serveDraftNotes keeps draft notes as GitLab does: created ones are
// listed with the position sent, until published or deleted.
func (fake *fakeGitLab) serveDraftNotes() *[]gitlabapi.DraftNote {
	notes := &[]gitlabapi.DraftNote{}
	nextID := 40
	fake.answers["GET "+mergeRequestsPath+"/7/draft_notes"] = func(writer http.ResponseWriter, _ recordedRequest) {
		json.NewEncoder(writer).Encode(*notes)
	}
	fake.answers["POST "+mergeRequestsPath+"/7/draft_notes"] = func(writer http.ResponseWriter, request recordedRequest) {
		nextID++
		encoded, _ := json.Marshal(request.Body)
		var created gitlabapi.DraftNote
		json.Unmarshal(encoded, &created)
		created.ID = nextID
		*notes = append(*notes, created)
		writer.WriteHeader(http.StatusCreated)
		json.NewEncoder(writer).Encode(created)
	}
	for id := 41; id < 50; id++ {
		path := fmt.Sprintf("%s/7/draft_notes/%d", mergeRequestsPath, id)
		find := func() int {
			for index, note := range *notes {
				if note.ID == id {
					return index
				}
			}
			return -1
		}
		fake.answers["PUT "+path] = func(writer http.ResponseWriter, request recordedRequest) {
			index := find()
			if index < 0 {
				writer.WriteHeader(http.StatusNotFound)
				fmt.Fprint(writer, `{"message":"404 Not found"}`)
				return
			}
			(*notes)[index].Note = request.Body["note"].(string)
			json.NewEncoder(writer).Encode((*notes)[index])
		}
		fake.answers["DELETE "+path] = func(writer http.ResponseWriter, _ recordedRequest) {
			index := find()
			if index < 0 {
				writer.WriteHeader(http.StatusNotFound)
				fmt.Fprint(writer, `{"message":"404 Not found"}`)
				return
			}
			*notes = append((*notes)[:index:index], (*notes)[index+1:]...)
			writer.WriteHeader(http.StatusNoContent)
		}
	}
	fake.answers["POST "+mergeRequestsPath+"/7/draft_notes/bulk_publish"] = func(writer http.ResponseWriter, _ recordedRequest) {
		*notes = nil
		writer.WriteHeader(http.StatusNoContent)
	}
	return notes
}

func TestDraftNotesRoundTrip(t *testing.T) {
	ctx := context.Background()
	fake := newFakeGitLab(t)
	fake.answer("GET "+mergeRequestsPath+"/7/diffs", http.StatusOK, `[
		{"old_path": "old.go", "new_path": "main.go", "renamed_file": true,
		 "diff": "@@ -1,3 +1,4 @@\n one\n-two\n+two!\n+three\n four\n"}]`)
	notes := fake.serveDraftNotes()
	adapter := New(fake.options("token"))
	mergeRequest := testMergeRequest(fake)

	comments := []domain.DraftComment{
		{Path: "main.go", Side: domain.SideNew, Line: 3, Body: "added"},
		{Path: "old.go", Side: domain.SideOld, Line: 2, Body: "removed"},
		{Path: "main.go", Side: domain.SideNew, StartLine: 1, Line: 4, Body: "range"},
	}
	var created []domain.ReviewDraft
	for _, comment := range comments {
		draft, err := adapter.CreateDraft(ctx, mergeRequest, comment)
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, draft)
	}
	posted := fake.requests("POST", "/draft_notes")
	added := posted[0].Body["position"].(map[string]any)
	if added["new_line"] != float64(3) || added["old_line"] != nil || added["old_path"] != "old.go" || added["new_path"] != "main.go" ||
		added["base_sha"] != "base" || added["start_sha"] != "start" || added["head_sha"] != "head" || added["position_type"] != "text" {
		t.Errorf("added line position %v", added)
	}
	removed := posted[1].Body["position"].(map[string]any)
	if removed["old_line"] != float64(2) || removed["new_line"] != nil {
		t.Errorf("removed line position %v", removed)
	}
	ranged := posted[2].Body["position"].(map[string]any)
	lineRange := ranged["line_range"].(map[string]any)
	start, end := lineRange["start"].(map[string]any), lineRange["end"].(map[string]any)
	if ranged["old_line"] != float64(3) || ranged["new_line"] != float64(4) || start["old_line"] != float64(1) || start["new_line"] != float64(1) ||
		!strings.HasSuffix(start["line_code"].(string), "_1_1") || !strings.HasSuffix(end["line_code"].(string), "_3_4") {
		t.Errorf("range position %v", ranged)
	}

	*notes = append(*notes, gitlabapi.DraftNote{ID: 49, Note: "on the whole MR"})
	drafts, err := adapter.Drafts(ctx, mergeRequest)
	want := []domain.ReviewDraft{
		{ID: "41", Comment: comments[0]},
		{ID: "42", Comment: domain.DraftComment{Path: "old.go", Side: domain.SideOld, Line: 2, Body: "removed"}},
		{ID: "43", Comment: comments[2]},
	}
	general := domain.ReviewDraft{ID: "49", Comment: domain.DraftComment{Body: "on the whole MR"}}
	if err != nil || !reflect.DeepEqual(drafts, append(slices.Clone(want), general)) || !reflect.DeepEqual(created, want) {
		t.Fatalf("Drafts() = %+v, %v\ncreated %+v\nwant %+v", drafts, err, created, want)
	}

	if err := adapter.UpdateDraft(ctx, mergeRequest, "41", "added, edited"); err != nil {
		t.Fatal(err)
	}
	if updated := fake.requests("PUT", "/draft_notes/41"); len(updated) != 1 || updated[0].Body["note"] != "added, edited" {
		t.Errorf("update %+v", updated)
	}
	if err := adapter.DeleteDraft(ctx, mergeRequest, "42"); err != nil {
		t.Fatal(err)
	}
	if err := adapter.DeleteDraft(ctx, mergeRequest, "42"); !errors.Is(err, domain.ErrNoSuchDraft) {
		t.Errorf("deleting it again = %v", err)
	}
	if drafts, _ := adapter.Drafts(ctx, mergeRequest); len(drafts) != 3 || drafts[0].Comment.Body != "added, edited" {
		t.Errorf("after edit and delete %+v", drafts)
	}
}

func TestSubmitPublishesTheDraftsWithSummaryAndVerdict(t *testing.T) {
	cases := []struct {
		name          string
		verdict       domain.ReviewVerdict
		body          string
		drafts        int
		reviewerState any
		published     bool
		approved      bool
	}{
		{"comment", domain.VerdictComment, "summary", 1, "reviewed", true, false},
		{"request changes", domain.VerdictRequestChanges, "", 0, "requested_changes", true, false},
		{"approve with drafts", domain.VerdictApprove, "Looks good", 1, nil, true, true},
		{"approve alone", domain.VerdictApprove, "", 0, nil, false, true},
	}
	for _, testCase := range cases {
		fake := newFakeGitLab(t)
		notes := fake.serveDraftNotes()
		for range testCase.drafts {
			*notes = append(*notes, gitlabapi.DraftNote{ID: 41, Note: "line", Position: &gitlabapi.Position{NewPath: "a.go", NewLine: new(2)}})
		}
		fake.answer("POST "+mergeRequestsPath+"/7/approve", http.StatusCreated, `{}`)
		review := domain.ForgeReview{Verdict: testCase.verdict, Body: testCase.body}
		if err := New(fake.options("token")).Submit(context.Background(), testMergeRequest(fake), review); err != nil {
			t.Fatalf("%s: %v", testCase.name, err)
		}
		summaries := fake.requests("POST", "/draft_notes")
		if testCase.body != "" && (len(summaries) != 1 || summaries[0].Body["note"] != testCase.body || summaries[0].Body["position"] != nil) {
			t.Errorf("%s: summary %+v", testCase.name, summaries)
		}
		published := fake.requests("POST", "/bulk_publish")
		if testCase.published != (len(published) == 1) || testCase.published && published[0].Body["reviewer_state"] != testCase.reviewerState {
			t.Errorf("%s: publish %+v", testCase.name, published)
		}
		approved := fake.requests("POST", "/approve")
		if testCase.approved != (len(approved) == 1) || testCase.approved && approved[0].Body["sha"] != "head" {
			t.Errorf("%s: approve %+v", testCase.name, approved)
		}
	}
}

func TestSubmitDeletesTheSummaryWhenPublishingFails(t *testing.T) {
	fake := newFakeGitLab(t)
	fake.serveDraftNotes()
	fake.answer("POST "+mergeRequestsPath+"/7/draft_notes/bulk_publish", http.StatusInternalServerError, `{"message":"boom"}`)
	err := New(fake.options("token")).Submit(context.Background(), testMergeRequest(fake), domain.ForgeReview{Body: "summary"})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("error %v", err)
	}
	if deleted := fake.requests("DELETE", "/draft_notes/41"); len(deleted) != 1 {
		t.Errorf("the summary's draft was kept: %+v", deleted)
	}
}

func TestSubmitWithoutTokenFails(t *testing.T) {
	fake := newFakeGitLab(t)
	err := New(fake.options("")).Submit(context.Background(), testMergeRequest(fake), domain.ForgeReview{Body: "hi"})
	if !errors.Is(err, domain.ErrNoForgeToken) {
		t.Errorf("error %v", err)
	}
}

func TestCreateDraftRefusesAMergeRequestWithoutDiffRefs(t *testing.T) {
	fake := newFakeGitLab(t)
	mergeRequest := testMergeRequest(fake)
	mergeRequest.BaseSHA, mergeRequest.StartSHA = "", ""

	_, err := New(fake.options("token")).CreateDraft(context.Background(), mergeRequest,
		domain.DraftComment{Path: "main.go", Line: 3, Body: "Why?"})
	if err == nil || !strings.Contains(err.Error(), "diff refs") {
		t.Errorf("CreateDraft() err = %v, want it refused for lacking diff refs", err)
	}
	if len(fake.seen) != 0 {
		t.Errorf("requests %+v, want none", fake.seen)
	}
}

func TestDraftRepliesGoToTheirDiscussion(t *testing.T) {
	ctx := context.Background()
	fake := newFakeGitLab(t)
	nextID := 60
	fake.answers["POST "+mergeRequestsPath+"/7/draft_notes"] = func(writer http.ResponseWriter, request recordedRequest) {
		nextID++
		writer.WriteHeader(http.StatusCreated)
		fmt.Fprintf(writer, `{"id": %d, "note": %q, "discussion_id": %q, "position": null}`, nextID, request.Body["note"], request.Body["in_reply_to_discussion_id"])
	}
	fake.answer("GET "+mergeRequestsPath+"/7/draft_notes", http.StatusOK, `[
		{"id": 61, "note": "on a line", "discussion_id": "d-line",
		 "position": {"position_type": "text", "new_path": "main.go", "old_path": "main.go", "new_line": 3}},
		{"id": 62, "note": "on the MR", "discussion_id": "d-general", "position": null},
		{"id": 63, "note": "a new general comment", "discussion_id": null, "position": null}]`)
	adapter := New(fake.options("token"))
	// A reply keeps the discussion's position: the diff refs are not needed.
	mergeRequest := testMergeRequest(fake)
	mergeRequest.BaseSHA, mergeRequest.StartSHA = "", ""

	thread := domain.Thread{ID: "d-line", Path: "main.go", Line: 3}
	draft, err := adapter.CreateDraft(ctx, mergeRequest, thread.Reply("on a line"))
	if err != nil || draft.ID != "61" || draft.Comment.ReplyTo != "d-line" {
		t.Fatalf("CreateDraft(reply) = %+v, %v", draft, err)
	}
	general := domain.GeneralComment{ID: "d-general"}
	if _, err := adapter.CreateDraft(ctx, mergeRequest, general.Reply("on the MR")); err != nil {
		t.Fatal(err)
	}
	posted := fake.requests("POST", "/draft_notes")
	for index, wantDiscussion := range []string{"d-line", "d-general"} {
		body := posted[index].Body
		if body["in_reply_to_discussion_id"] != wantDiscussion || body["position"] != nil {
			t.Errorf("reply %d posted %v", index, body)
		}
	}
	if diffs := fake.requests("GET", "/diffs"); len(diffs) != 0 {
		t.Errorf("a reply read the diff: %+v", diffs)
	}

	drafts, err := adapter.Drafts(ctx, mergeRequest)
	want := []domain.ReviewDraft{
		{ID: "61", Comment: domain.DraftComment{ReplyTo: "d-line", Path: "main.go", Side: domain.SideNew, Line: 3, Body: "on a line"}},
		{ID: "62", Comment: domain.DraftComment{ReplyTo: "d-general", Body: "on the MR"}},
		{ID: "63", Comment: domain.DraftComment{Body: "a new general comment"}},
	}
	if err != nil || !reflect.DeepEqual(drafts, want) {
		t.Errorf("Drafts() = %+v, %v", drafts, err)
	}
}

func TestSetResolvedPutsTheDiscussion(t *testing.T) {
	ctx := context.Background()
	fake := newFakeGitLab(t)
	fake.answer("PUT "+mergeRequestsPath+"/7/discussions/abc123", http.StatusOK, `{"id": "abc123"}`)
	fake.answer("PUT "+mergeRequestsPath+"/7/discussions/notmine", http.StatusForbidden, `{"message": "403 Forbidden"}`)
	adapter := New(fake.options("token"))
	mergeRequest := testMergeRequest(fake)
	if err := adapter.SetResolved(ctx, mergeRequest, "abc123", true); err != nil {
		t.Fatal(err)
	}
	if err := adapter.SetResolved(ctx, mergeRequest, "abc123", false); err != nil {
		t.Fatal(err)
	}
	put := fake.requests("PUT", "/discussions/abc123")
	if len(put) != 2 || put[0].Body["resolved"] != true || put[1].Body["resolved"] != false {
		t.Errorf("requests %+v", put)
	}
	err := adapter.SetResolved(ctx, mergeRequest, "notmine", true)
	if !errors.Is(err, domain.ErrNotResolvable) || errors.Is(err, domain.ErrForgeAuth) {
		t.Errorf("SetResolved() refused = %v", err)
	}
}
