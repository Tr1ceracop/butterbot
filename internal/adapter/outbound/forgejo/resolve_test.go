package forgejo

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
)

func TestSetResolvedMarksTheConversation(t *testing.T) {
	ctx := context.Background()
	fake := newFakeForgejo(t)
	forge := New(fake.config("secret"))
	if err := forge.SetResolved(ctx, mergeRequestOn(fake), "31", true); err != nil {
		t.Fatal(err)
	}
	if err := forge.SetResolved(ctx, mergeRequestOn(fake), "31", false); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(fake.marked) != "[comments/31/resolve comments/31/unresolve]" {
		t.Errorf("marked %v", fake.marked)
	}

	requests := fake.requests.Load()
	if err := forge.SetResolved(ctx, mergeRequestOn(fake), "comment 5", true); !errors.Is(err, domain.ErrNotResolvable) || fake.requests.Load() != requests {
		t.Errorf("SetResolved() of a general comment = %v", err)
	}

	fake.markStatus = http.StatusNotFound
	if err := forge.SetResolved(ctx, mergeRequestOn(fake), "31", true); !errors.Is(err, errNoResolveAPI) {
		t.Errorf("SetResolved() on a Forgejo without the routes = %v", err)
	}
	fake.markStatus = http.StatusForbidden
	err := forge.SetResolved(ctx, mergeRequestOn(fake), "31", true)
	if err == nil || err.Error() != "forgejo refused: Forbidden" || errors.Is(err, domain.ErrForgeAuth) {
		t.Errorf("SetResolved() not allowed = %v", err)
	}
}

func TestPostReviewSendsRepliesOnTheirThreadsLine(t *testing.T) {
	fake := newFakeForgejo(t)
	thread := domain.Thread{ID: "31", Path: "a.go", Side: domain.SideOld, Line: 3}
	err := New(fake.config("secret")).PostReview(context.Background(), mergeRequestOn(fake), domain.ForgeReview{Verdict: domain.VerdictComment}, []domain.DraftComment{thread.Reply("agreed")})
	if err != nil {
		t.Fatal(err)
	}
	posted := fake.posted[0].Comments
	if len(posted) != 1 || posted[0].Path != "a.go" || posted[0].OldPosition != 3 || posted[0].NewPosition != 0 || posted[0].Body != "agreed" {
		t.Errorf("posted %+v", fake.posted)
	}
}
