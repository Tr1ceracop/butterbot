package forgejo

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.tr1ceracop.de/gitea_admin/butterbot/internal/core/domain"
	"git.tr1ceracop.de/gitea_admin/butterbot/internal/platform/forgejoapi"
)

// threadKey groups comments the way Forgejo shows them: replies to a line
// comment are comments on the same path and line, possibly in other reviews.
type threadKey struct {
	path string
	side domain.DiffSide
	line int
}

type anchoredComment struct {
	comment forgejoapi.PullReviewComment
	review  forgejoapi.PullReview
}

// Threads reads the line comments of the pull request's published reviews.
func (forge *Forge) Threads(ctx context.Context, mergeRequest domain.MergeRequest) ([]domain.Thread, error) {
	client, owner, repoName, err := forge.mergeRequestClient(ctx, mergeRequest)
	if err != nil {
		return nil, err
	}
	reviews, err := client.PullReviews(ctx, owner, repoName, mergeRequest.Number)
	if err != nil {
		return nil, authError(err)
	}
	var keys []threadKey
	commentsByKey := map[threadKey][]anchoredComment{}
	for _, review := range reviews {
		if review.State == forgejoapi.ReviewStatePending || review.CommentsCount == 0 {
			continue
		}
		comments, err := client.PullReviewComments(ctx, owner, repoName, mergeRequest.Number, review.ID)
		if err != nil {
			return nil, err
		}
		for _, comment := range comments {
			key, onLine := commentKey(comment)
			if !onLine {
				continue
			}
			if _, seen := commentsByKey[key]; !seen {
				keys = append(keys, key)
			}
			commentsByKey[key] = append(commentsByKey[key], anchoredComment{comment: comment, review: review})
		}
	}
	files := fileCache{client: client, owner: owner, repoName: repoName, contents: map[string][]string{}}
	threads := make([]domain.Thread, 0, len(keys))
	for _, key := range keys {
		anchored := commentsByKey[key]
		slices.SortStableFunc(anchored, func(left, right anchoredComment) int {
			return left.comment.CreatedAt.Compare(right.comment.CreatedAt)
		})
		outdated, err := isOutdated(ctx, &files, mergeRequest, key, anchored[0])
		if err != nil {
			return nil, err
		}
		threads = append(threads, toThread(key, anchored, outdated))
	}
	slices.SortStableFunc(threads, func(left, right domain.Thread) int {
		return left.Comments[0].CreatedAt.Compare(right.Comments[0].CreatedAt)
	})
	return threads, nil
}

// commentKey reads the line: Forgejo fills position for a new-file line
// and original_position for an old-file line; neither is a file comment.
func commentKey(comment forgejoapi.PullReviewComment) (threadKey, bool) {
	switch {
	case comment.Position > 0:
		return threadKey{path: comment.Path, side: domain.SideNew, line: comment.Position}, true
	case comment.OriginalPosition > 0:
		return threadKey{path: comment.Path, side: domain.SideOld, line: comment.OriginalPosition}, true
	}
	return threadKey{}, false
}

func toThread(key threadKey, anchored []anchoredComment, outdated bool) domain.Thread {
	first := anchored[0]
	thread := domain.Thread{
		ID:       strconv.FormatInt(first.comment.ID, 10),
		Path:     key.path,
		Side:     key.side,
		Line:     key.line,
		Commit:   first.review.CommitID,
		Outdated: outdated,
		// PostReview anchors a reply on the thread's line number, which
		// in the current diff is another line once the thread is outdated.
		NoReplies: outdated,
		Hunk:      first.comment.DiffHunk,
		// Resolving needs Forgejo after v17; SetResolved says so on older ones.
		Resolvable: true,
	}
	if thread.Commit == "" {
		thread.Commit = first.comment.CommitID
	}
	for _, entry := range anchored {
		if entry.comment.Resolver != nil {
			thread.Resolved = true
		}
		var author string
		if entry.comment.User != nil {
			author = entry.comment.User.Login
		}
		thread.Comments = append(thread.Comments, domain.ThreadComment{
			ID:        strconv.FormatInt(entry.comment.ID, 10),
			Author:    author,
			Body:      entry.comment.Body,
			CreatedAt: entry.comment.CreatedAt,
		})
	}
	return thread
}

// isOutdated compares the commented line, as the comment's diff hunk shows
// it, with that line at the merge request's head (new side) or merge base
// (old side). Forgejo tracks this itself but its API doesn't expose it, and
// a comment's commit_id is the line's blame commit, not the head it was made
// on. Without a usable hunk, a thread is outdated when the head moved on.
func isOutdated(ctx context.Context, files *fileCache, mergeRequest domain.MergeRequest, key threadKey, first anchoredComment) (bool, error) {
	anchoredText, found := hunkLine(first.comment.DiffHunk, key.side, key.line)
	ref := mergeRequest.HeadSHA
	if key.side == domain.SideOld {
		ref = mergeRequest.BaseSHA
	}
	if !found || ref == "" {
		return first.review.Stale || first.review.CommitID != mergeRequest.HeadSHA, nil
	}
	lines, err := files.lines(ctx, ref, key.path)
	if errors.Is(err, forgejoapi.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return key.line > len(lines) || lines[key.line-1] != anchoredText, nil
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

// hunkLine returns the text of the side's line in a unified diff hunk.
func hunkLine(hunk string, side domain.DiffSide, line int) (string, bool) {
	var oldLine, newLine int
	inHunk := false
	for hunkRow := range strings.SplitSeq(hunk, "\n") {
		if match := hunkHeader.FindStringSubmatch(hunkRow); match != nil {
			oldLine, _ = strconv.Atoi(match[1])
			newLine, _ = strconv.Atoi(match[2])
			inHunk = true
			continue
		}
		if !inHunk || hunkRow == "" {
			continue
		}
		marker, text := hunkRow[0], strings.TrimSuffix(hunkRow[1:], "\r")
		onOld := marker == ' ' || marker == '-'
		onNew := marker == ' ' || marker == '+'
		if side == domain.SideOld && onOld && oldLine == line || side == domain.SideNew && onNew && newLine == line {
			return text, true
		}
		if onOld {
			oldLine++
		}
		if onNew {
			newLine++
		}
	}
	return "", false
}

type fileCache struct {
	client   *forgejoapi.Client
	owner    string
	repoName string
	contents map[string][]string
}

func (cache *fileCache) lines(ctx context.Context, ref, path string) ([]string, error) {
	key := ref + "\x00" + path
	if lines, cached := cache.contents[key]; cached {
		return lines, nil
	}
	content, err := cache.client.RawFile(ctx, cache.owner, cache.repoName, ref, path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.ReplaceAll(string(content), "\r\n", "\n"), "\n")
	cache.contents[key] = lines
	return lines, nil
}
