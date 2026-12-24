package engine

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"kabanx/internal/store"
)

func TestParseHTTPHeadersAndBody(t *testing.T) {
	raw := "HTTP/2.0 304 Not Modified\r\nETag: \"abc123\"\r\nX-Poll-Interval: 60\r\nLast-Modified: Wed, 23 Dec 2026 14:00:00 GMT\r\n\r\n"
	meta := parseHTTPHeadersAndBody(raw)
	if meta.StatusCode != 304 {
		t.Fatalf("expected 304, got %d", meta.StatusCode)
	}
	if meta.ETag != `"abc123"` {
		t.Fatalf("unexpected etag: %q", meta.ETag)
	}
	if meta.PollInterval != 60 {
		t.Fatalf("expected poll interval 60, got %d", meta.PollInterval)
	}
	if meta.LastModified == "" {
		t.Fatalf("expected Last-Modified parsed")
	}

	raw200 := "HTTP/2.0 200 OK\r\nETag: \"xyz\"\r\n\r\n[{\"id\":\"1\"}]"
	meta2 := parseHTTPHeadersAndBody(raw200)
	if meta2.StatusCode != 200 || meta2.Body != `[{"id":"1"}]` {
		t.Fatalf("unexpected 200 parse: %+v", meta2)
	}
}

func TestParseGitHubPRURL(t *testing.T) {
	repo, ok := parseGitHubPRURL("https://github.com/acme/widget/pull/42")
	if !ok || repo != "acme/widget" {
		t.Fatalf("expected acme/widget, got %q %v", repo, ok)
	}
	if _, ok := parseGitHubPRURL("https://github.com/acme/widget/issues/12"); ok {
		t.Fatalf("expected issue URL to return false")
	}
	if _, ok := parseGitHubPRURL("https://example.com/acme/widget/pull/42"); ok {
		t.Fatalf("expected non-github URL to return false")
	}
}

func TestParseGitHubItemURL(t *testing.T) {
	kind, repo, num, ok := parseGitHubItemURL("https://github.com/acme/widget/issues/12")
	if !ok || kind != "issues" || repo != "acme/widget" || num != "12" {
		t.Fatalf("unexpected issue parse: %q %q %q %v", kind, repo, num, ok)
	}
	kind, repo, num, ok = parseGitHubItemURL("https://github.com/acme/widget/pull/42/files")
	if !ok || kind != "pull" || repo != "acme/widget" || num != "42" {
		t.Fatalf("unexpected pr parse: %q %q %q %v", kind, repo, num, ok)
	}
	if _, _, _, ok := parseGitHubItemURL("https://github.com/acme/widget/issues/notanumber"); ok {
		t.Fatalf("expected non-numeric issue number to return false")
	}
}

func TestExtractLinkedGitHubItems(t *testing.T) {
	prURL := "https://github.com/acme/widget/pull/7"
	task := store.Task{
		Title: "Fix bug",
		Body:  "Tracks (https://github.com/acme/widget/issues/3).",
		PRURL: &prURL,
	}
	items := extractLinkedGitHubItems(task)
	if len(items) != 2 {
		t.Fatalf("expected 2 linked items, got %+v", items)
	}
	if items[0].Kind != "pull" || items[0].URL != prURL {
		t.Fatalf("unexpected first item: %+v", items[0])
	}
	if items[1].Kind != "issues" || items[1].URL != "https://github.com/acme/widget/issues/3" {
		t.Fatalf("unexpected second item: %+v", items[1])
	}
}

func TestSyncLinkedGitHubStatuses(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "gh-poller.db")
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer s.Close()

	if _, err := s.CreateProject(store.CreateProjectInput{Name: "demo", RepoPath: t.TempDir(), BaseBranch: "main"}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	eng := New(s, dbPath, 1, nil)

	create := func(title, body, status string, parentID *string, prURL *string) *store.Task {
		t.Helper()
		task, err := s.CreateTask(store.CreateTaskInput{
			ProjectSlug: "demo",
			ParentID:    parentID,
			Title:       title,
			Body:        body,
			Status:      status,
		})
		if err != nil {
			t.Fatalf("CreateTask(%s): %v", title, err)
		}
		if prURL != nil {
			if _, _, err := s.UpdateTask(task.ID, store.UpdateTaskInput{PRURL: prURL}); err != nil {
				t.Fatalf("UpdateTask PRURL: %v", err)
			}
			task.PRURL = prURL
		}
		return task
	}

	prMergedNoChildren := "https://github.com/acme/demo/pull/10"
	prClosedNoChildren := "https://github.com/acme/demo/pull/11"
	prMergedWithOpenChild := "https://github.com/acme/demo/pull/12"
	prClosedWithDoneIgnored := "https://github.com/acme/demo/pull/13"

	issueClosed := create("Closed issue", "See https://github.com/acme/demo/issues/1", store.StatusReady, nil, nil)
	issueOpen := create("Open issue", "See https://github.com/acme/demo/issues/2", store.StatusReady, nil, nil)
	issueIgnored := create("Ignored closed issue", "See https://github.com/acme/demo/issues/3", store.StatusIgnored, nil, nil)
	prMergedCard := create("Merged PR", "", store.StatusReview, nil, &prMergedNoChildren)
	prClosedCard := create("Closed PR", "PR: "+prClosedNoChildren, store.StatusWaiting, nil, nil)
	prWithFollowUp := create("PR with follow up", "", store.StatusReview, nil, &prMergedWithOpenChild)
	_ = create("Follow up subtask", "", store.StatusTodo, &prWithFollowUp.ID, nil)
	prWithDoneChildren := create("PR with completed children", "", store.StatusReview, nil, &prClosedWithDoneIgnored)
	doneChild := create("Done child", "", store.StatusTodo, &prWithDoneChildren.ID, nil)
	ignoredChild := create("Ignored child", "", store.StatusTodo, &prWithDoneChildren.ID, nil)
	doneStatus, ignoredStatus := store.StatusDone, store.StatusIgnored
	if _, _, err := s.UpdateTask(doneChild.ID, store.UpdateTaskInput{Status: &doneStatus}); err != nil {
		t.Fatalf("UpdateTask doneChild: %v", err)
	}
	if _, _, err := s.UpdateTask(ignoredChild.ID, store.UpdateTaskInput{Status: &ignoredStatus}); err != nil {
		t.Fatalf("UpdateTask ignoredChild: %v", err)
	}

	states := map[string]string{
		"https://github.com/acme/demo/issues/1": "CLOSED",
		"https://github.com/acme/demo/issues/2": "OPEN",
		"https://github.com/acme/demo/issues/3": "CLOSED",
		prMergedNoChildren:                      "MERGED",
		prClosedNoChildren:                      "CLOSED",
		prMergedWithOpenChild:                   "MERGED",
		prClosedWithDoneIgnored:                 "CLOSED",
	}
	fetch := func(_ context.Context, _ string, itemURL string) (string, error) {
		return states[itemURL], nil
	}

	closedCount := eng.syncLinkedGitHubStatuses(context.Background(), fetch)
	if closedCount != 4 {
		t.Fatalf("expected 4 cards closed, got %d", closedCount)
	}

	assertStatus := func(id, want string) {
		t.Helper()
		got, err := s.GetTask(id)
		if err != nil {
			t.Fatalf("GetTask(%s): %v", id, err)
		}
		if got.Status != want {
			t.Fatalf("task %s (%s) status = %q, want %q", id, got.Title, got.Status, want)
		}
	}

	assertStatus(issueClosed.ID, store.StatusDone)
	assertStatus(issueOpen.ID, store.StatusReady)
	assertStatus(issueIgnored.ID, store.StatusIgnored)
	assertStatus(prMergedCard.ID, store.StatusDone)
	assertStatus(prClosedCard.ID, store.StatusDone)
	assertStatus(prWithFollowUp.ID, store.StatusReview)
	assertStatus(prWithDoneChildren.ID, store.StatusDone)

	// Re-running sync should not duplicate the follow-up event note.
	_ = eng.syncLinkedGitHubStatuses(context.Background(), fetch)
	detail, err := s.GetTaskDetail(prWithFollowUp.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail: %v", err)
	}
	noteCount := 0
	for _, ev := range detail.Events {
		if strings.Contains(ev.PayloadJSON, "open follow-up task(s)") {
			noteCount++
		}
	}
	if noteCount != 1 {
		t.Fatalf("expected 1 follow-up note event, got %d", noteCount)
	}
}
