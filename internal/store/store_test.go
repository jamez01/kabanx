package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStoreStateRules(t *testing.T) {
	s := openTestStore(t)

	p, err := s.CreateProject(CreateProjectInput{
		Name:     "Demo App",
		RepoPath: "/tmp/demo-app",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	if p.Slug != "demo-app" {
		t.Fatalf("expected slug demo-app, got %s", p.Slug)
	}

	// Create parent task in ready
	parent, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		Title:       "Parent feature",
		Status:      StatusReady,
		Priority:    1,
	})
	if err != nil {
		t.Fatalf("CreateTask parent: %v", err)
	}
	if !strings.HasPrefix(parent.ID, "t_") || len(parent.ID) != 8 {
		t.Fatalf("unexpected task ID format: %s", parent.ID)
	}
	if parent.Status != StatusReady {
		t.Fatalf("expected parent ready, got %s", parent.Status)
	}

	// Child with unspecified status -> should become todo because parent is not done
	child, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		ParentID:    &parent.ID,
		Title:       "Child task",
	})
	if err == nil {
		// Wait: empty status defaults to triage which rule 2 keeps!
		if child.Status != StatusTriage {
			t.Fatalf("expected triage kept when default, got %s", child.Status)
		}
	} else {
		t.Fatalf("CreateTask child triage: %v", err)
	}

	// Child with explicit todo -> stays todo
	childTodo, err := s.CreateTask(CreateTaskInput{
		ProjectSlug: p.Slug,
		ParentID:    &parent.ID,
		Title:       "Child dependent task",
		Status:      StatusTodo,
	})
	if err != nil {
		t.Fatalf("CreateTask childTodo: %v", err)
	}
	if childTodo.Status != StatusTodo {
		t.Fatalf("expected todo, got %s", childTodo.Status)
	}

	// Rule 4: Moving to blocked without reason must fail
	blockedStatus := StatusBlocked
	if _, _, err := s.UpdateTask(parent.ID, UpdateTaskInput{Status: &blockedStatus}); err == nil {
		t.Fatalf("expected error moving to blocked without reason")
	}

	// Block with reason succeeds
	bTask, err := s.BlockTask(parent.ID, "Which auth provider?", "worker")
	if err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	if bTask.Status != StatusBlocked || bTask.BlockedReason == nil || *bTask.BlockedReason != "Which auth provider?" {
		t.Fatalf("unexpected blocked task: %+v", bTask)
	}

	// Rule 5: Reply & unblock appends message, clears reason, moves to ready
	uTask, err := s.ReplyAndUnblock(parent.ID, "Use OAuth2 PKCE")
	if err != nil {
		t.Fatalf("ReplyAndUnblock: %v", err)
	}
	if uTask.Status != StatusReady || uTask.BlockedReason != nil {
		t.Fatalf("expected unblocked ready task with cleared reason, got %+v", uTask)
	}

	detail, err := s.GetTaskDetail(parent.ID)
	if err != nil {
		t.Fatalf("GetTaskDetail: %v", err)
	}
	if len(detail.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(detail.Messages))
	}

	// Atomic claim
	claimed, err := s.ClaimTask(parent.ID)
	if err != nil || claimed == nil {
		t.Fatalf("ClaimTask: %v %v", claimed, err)
	}
	if claimed.Status != StatusRunning || claimed.Attempts != 1 {
		t.Fatalf("unexpected claimed task: %+v", claimed)
	}
	// Double claim returns nil
	claimed2, err := s.ClaimTask(parent.ID)
	if err != nil || claimed2 != nil {
		t.Fatalf("expected second claim to return nil, got %+v %v", claimed2, err)
	}

	// Post-exit guard requeues while attempts < max_attempts
	st, _, err := s.HandleWorkerExit(parent.ID, "temporary error")
	if err != nil || st != StatusReady {
		t.Fatalf("expected requeue to ready, got %s %v", st, err)
	}

	// Rule 3: Moving parent to done promotes child todo -> ready
	doneStatus := StatusDone
	_, promoted, err := s.UpdateTask(parent.ID, UpdateTaskInput{Status: &doneStatus})
	if err != nil {
		t.Fatalf("UpdateTask done: %v", err)
	}
	if len(promoted) != 1 || promoted[0] != childTodo.ID {
		t.Fatalf("expected child %s promoted, got %v", childTodo.ID, promoted)
	}
	refreshedChild, _ := s.GetTask(childTodo.ID)
	if refreshedChild.Status != StatusReady {
		t.Fatalf("expected child status ready after promotion, got %s", refreshedChild.Status)
	}
}
