package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	StatusTriage  = "triage"
	StatusTodo    = "todo"
	StatusReady   = "ready"
	StatusRunning = "running"
	StatusBlocked = "blocked"
	StatusWaiting = "waiting"
	StatusReview  = "review"
	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusIgnored = "ignored"
)

var validStatuses = map[string]bool{
	StatusTriage:  true,
	StatusTodo:    true,
	StatusReady:   true,
	StatusRunning: true,
	StatusBlocked: true,
	StatusWaiting: true,
	StatusReview:  true,
	StatusDone:    true,
	StatusFailed:  true,
	StatusIgnored: true,
}

func IsValidStatus(s string) bool {
	return validStatuses[s]
}

type Task struct {
	ID            string  `json:"id"`
	ProjectSlug   string  `json:"project_slug"`
	ParentID      *string `json:"parent_id,omitempty"`
	Title         string  `json:"title"`
	Body          string  `json:"body"`
	Assignee      string  `json:"assignee"`
	Status        string  `json:"status"`
	Priority      int     `json:"priority"`
	Starred       bool    `json:"starred"`
	WorktreePath      *string `json:"worktree_path,omitempty"`
	Branch            *string `json:"branch,omitempty"`
	PRURL             *string `json:"pr_url,omitempty"`
	ExtraAllowedTools *string `json:"extra_allowed_tools,omitempty"`
	RequestedTools    *string `json:"requested_tools,omitempty"`
	AgentProvider     *string `json:"agent_provider,omitempty"`
	AgentEffort       *string `json:"agent_effort,omitempty"`
	Summary           *string  `json:"summary,omitempty"`
	BlockedReason     *string  `json:"blocked_reason,omitempty"`
	TotalTokens       *int     `json:"total_tokens,omitempty"`
	CostUSD           *float64 `json:"cost_usd,omitempty"`
	DurationSec       *int     `json:"duration_sec,omitempty"`
	Attempts      int     `json:"attempts"`
	MaxAttempts   int     `json:"max_attempts"`
	CreatedAt     int64   `json:"created_at"`
	UpdatedAt     int64   `json:"updated_at"`
}

type TaskMessage struct {
	ID        int64  `json:"id"`
	TaskID    string `json:"task_id"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt int64  `json:"created_at"`
}

type Event struct {
	ID          int64   `json:"id"`
	TaskID      *string `json:"task_id,omitempty"`
	Kind        string  `json:"kind"`
	PayloadJSON string  `json:"payload_json"`
	CreatedAt   int64   `json:"created_at"`
}

type ChildSummary struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type ParentSummary struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	Status  string  `json:"status"`
	Summary *string `json:"summary,omitempty"`
}

type TaskDetail struct {
	Task      Task           `json:"task"`
	Project   Project        `json:"project"`
	Parent    *ParentSummary `json:"parent,omitempty"`
	Children  []ChildSummary `json:"children"`
	DependsOn []ChildSummary `json:"depends_on,omitempty"`
	Messages  []TaskMessage  `json:"messages"`
	Events    []Event        `json:"events"`
}

type CreateTaskInput struct {
	ProjectSlug   string  `json:"project_slug"`
	ParentID      *string `json:"parent_id,omitempty"`
	Title         string  `json:"title"`
	Body          string  `json:"body"`
	Assignee      string  `json:"assignee"`
	Status        string  `json:"status"`
	Priority      int     `json:"priority"`
	MaxAttempts   int     `json:"max_attempts"`
	AgentProvider *string `json:"agent_provider,omitempty"`
	AgentEffort   *string `json:"agent_effort,omitempty"`
}

type UpdateTaskInput struct {
	Status        *string `json:"status,omitempty"`
	Title         *string `json:"title,omitempty"`
	Body          *string `json:"body,omitempty"`
	Assignee      *string `json:"assignee,omitempty"`
	Priority      *int    `json:"priority,omitempty"`
	Starred       *bool   `json:"starred,omitempty"`
	Summary       *string `json:"summary,omitempty"`
	WorktreePath      *string `json:"worktree_path,omitempty"`
	Branch            *string `json:"branch,omitempty"`
	PRURL             *string `json:"pr_url,omitempty"`
	ExtraAllowedTools *string `json:"extra_allowed_tools,omitempty"`
	RequestedTools    *string `json:"requested_tools,omitempty"`
	AgentProvider     *string `json:"agent_provider,omitempty"`
	AgentEffort       *string `json:"agent_effort,omitempty"`
	BlockedReason     *string `json:"blocked_reason,omitempty"`
}

func generateTaskID() (string, error) {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "t_" + hex.EncodeToString(b), nil
}

func insertEventTx(tx *sql.Tx, taskID *string, kind string, payload any, ts int64) error {
	raw := "{}"
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := tx.Exec(
		`INSERT INTO events (task_id, kind, payload_json, created_at) VALUES (?, ?, ?, ?)`,
		taskID, kind, raw, ts,
	)
	return err
}

func scanTask(row interface{ Scan(...any) error }) (*Task, error) {
	var t Task
	var starred int
	var parentID, worktreePath, branch, prURL, extraTools, reqTools, agentProv, agentEffort, summary, blockedReason sql.NullString
	var totalTokens, durationSec sql.NullInt64
	var costUSD sql.NullFloat64
	err := row.Scan(
		&t.ID, &t.ProjectSlug, &parentID, &t.Title, &t.Body, &t.Assignee, &t.Status,
		&t.Priority, &starred, &worktreePath, &branch, &prURL, &extraTools, &reqTools, &agentProv, &agentEffort, &summary, &blockedReason,
		&totalTokens, &costUSD, &durationSec,
		&t.Attempts, &t.MaxAttempts, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	t.Starred = starred != 0
	if parentID.Valid {
		t.ParentID = &parentID.String
	}
	if worktreePath.Valid {
		t.WorktreePath = &worktreePath.String
	}
	if branch.Valid {
		t.Branch = &branch.String
	}
	if prURL.Valid {
		t.PRURL = &prURL.String
	}
	if extraTools.Valid {
		t.ExtraAllowedTools = &extraTools.String
	}
	if reqTools.Valid {
		t.RequestedTools = &reqTools.String
	}
	if agentProv.Valid {
		t.AgentProvider = &agentProv.String
	}
	if agentEffort.Valid {
		t.AgentEffort = &agentEffort.String
	}
	if summary.Valid {
		t.Summary = &summary.String
	}
	if blockedReason.Valid {
		t.BlockedReason = &blockedReason.String
	}
	if totalTokens.Valid {
		v := int(totalTokens.Int64)
		t.TotalTokens = &v
	}
	if costUSD.Valid {
		v := costUSD.Float64
		t.CostUSD = &v
	}
	if durationSec.Valid {
		v := int(durationSec.Int64)
		t.DurationSec = &v
	}
	return &t, nil
}

const taskCols = `id, project_slug, parent_id, title, body, assignee, status, priority, starred, worktree_path, branch, pr_url, extra_allowed_tools, requested_tools, agent_provider, agent_effort, summary, blocked_reason, total_tokens, cost_usd, duration_sec, attempts, max_attempts, created_at, updated_at`

func (s *Store) CreateTask(in CreateTaskInput) (*Task, error) {
	projectSlug := strings.TrimSpace(in.ProjectSlug)
	if projectSlug == "" {
		return nil, errors.New("project_slug is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, errors.New("title is required")
	}
	assignee := strings.TrimSpace(in.Assignee)
	if assignee == "" {
		assignee = "coder"
	}
	priority := in.Priority
	if priority < 1 || priority > 4 {
		priority = 2
	}
	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}

	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = StatusTriage
	}
	if !IsValidStatus(status) {
		return nil, fmt.Errorf("invalid status %q", status)
	}

	var parentID *string
	if in.ParentID != nil && strings.TrimSpace(*in.ParentID) != "" {
		pid := strings.TrimSpace(*in.ParentID)
		parentID = &pid
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	// Verify project exists
	var exists int
	if err = tx.QueryRow(`SELECT COUNT(1) FROM projects WHERE slug = ?`, projectSlug).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		err = fmt.Errorf("project %q not found", projectSlug)
		return nil, err
	}

	// Rule 2: if status is explicitly ready or triage, keep it.
	// If parent_id is set and parent is not done, set status = 'todo'.
	if parentID != nil && status != StatusReady && status != StatusTriage {
		var parentStatus string
		err = tx.QueryRow(`SELECT status FROM tasks WHERE id = ?`, *parentID).Scan(&parentStatus)
		if err != nil {
			err = fmt.Errorf("parent task %q not found", *parentID)
			return nil, err
		}
		if parentStatus != StatusDone {
			status = StatusTodo
		}
	} else if parentID != nil {
		// Verify parent exists even when status is explicitly ready/triage,
		// and enforce rule 2 for non-ready/triage (Wait: spec says
		// "On task creation: if status is explicitly ready (or triage), keep it.
		//  If parent_id is set and the parent is not done, set status = 'todo'.")
		var parentStatus string
		err = tx.QueryRow(`SELECT status FROM tasks WHERE id = ?`, *parentID).Scan(&parentStatus)
		if err != nil {
			err = fmt.Errorf("parent task %q not found", *parentID)
			return nil, err
		}
	}

	var id string
	for i := 0; i < 10; i++ {
		cand, genErr := generateTaskID()
		if genErr != nil {
			err = genErr
			return nil, err
		}
		var cnt int
		if err = tx.QueryRow(`SELECT COUNT(1) FROM tasks WHERE id = ?`, cand).Scan(&cnt); err != nil {
			return nil, err
		}
		if cnt == 0 {
			id = cand
			break
		}
	}
	if id == "" {
		err = errors.New("failed to generate unique task id")
		return nil, err
	}

	var agentProv, agentEffort *string
	if in.AgentProvider != nil {
		if v := strings.ToLower(strings.TrimSpace(*in.AgentProvider)); v != "" {
			agentProv = &v
		}
	}
	if in.AgentEffort != nil {
		if v := strings.ToLower(strings.TrimSpace(*in.AgentEffort)); v != "" {
			agentEffort = &v
		}
	}

	now := nowUnix()
	_, err = tx.Exec(
		`INSERT INTO tasks (id, project_slug, parent_id, title, body, assignee, status, priority, agent_provider, agent_effort, attempts, max_attempts, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		id, projectSlug, parentID, title, in.Body, assignee, status, priority, agentProv, agentEffort, maxAttempts, now, now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert task: %w", err)
	}

	if err = insertEventTx(tx, &id, "created", map[string]any{
		"project_slug": projectSlug,
		"title":        title,
		"status":       status,
		"priority":     priority,
		"parent_id":    parentID,
	}, now); err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(id)
}

func (s *Store) GetTask(id string) (*Task, error) {
	return scanTask(s.db.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, id))
}

func (s *Store) ListTasks(projectSlug, status string) ([]Task, error) {
	var where []string
	var args []any
	if strings.TrimSpace(projectSlug) != "" {
		where = append(where, "project_slug = ?")
		args = append(args, strings.TrimSpace(projectSlug))
	}
	if strings.TrimSpace(status) != "" {
		where = append(where, "status = ?")
		args = append(args, strings.TrimSpace(status))
	}
	q := `SELECT ` + taskCols + ` FROM tasks`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += ` ORDER BY starred DESC, priority ASC, created_at ASC`

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Store) GetTaskDetail(taskID string) (*TaskDetail, error) {
	t, err := s.GetTask(taskID)
	if err != nil {
		return nil, err
	}
	p, err := s.GetProject(t.ProjectSlug)
	if err != nil {
		return nil, err
	}

	detail := &TaskDetail{
		Task:     *t,
		Project:  *p,
		Children: make([]ChildSummary, 0),
		Messages: make([]TaskMessage, 0),
		Events:   make([]Event, 0),
	}

	if t.ParentID != nil {
		var ps ParentSummary
		var sum sql.NullString
		err := s.db.QueryRow(`SELECT id, title, status, summary FROM tasks WHERE id = ?`, *t.ParentID).
			Scan(&ps.ID, &ps.Title, &ps.Status, &sum)
		if err == nil {
			if sum.Valid {
				ps.Summary = &sum.String
			}
			detail.Parent = &ps
		}
	}

	// Children
	cRows, err := s.db.Query(`SELECT id, title, status FROM tasks WHERE parent_id = ? ORDER BY priority ASC, created_at ASC`, taskID)
	if err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var cs ChildSummary
			if err := cRows.Scan(&cs.ID, &cs.Title, &cs.Status); err == nil {
				detail.Children = append(detail.Children, cs)
			}
		}
	}

	// Messages
	mRows, err := s.db.Query(`SELECT id, task_id, author, body, created_at FROM task_messages WHERE task_id = ? ORDER BY created_at ASC, id ASC`, taskID)
	if err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var m TaskMessage
			if err := mRows.Scan(&m.ID, &m.TaskID, &m.Author, &m.Body, &m.CreatedAt); err == nil {
				detail.Messages = append(detail.Messages, m)
			}
		}
	}

	// Recent events
	eRows, err := s.db.Query(`SELECT id, task_id, kind, payload_json, created_at FROM events WHERE task_id = ? ORDER BY created_at DESC, id DESC LIMIT 30`, taskID)
	if err == nil {
		defer eRows.Close()
		for eRows.Next() {
			var e Event
			var tid sql.NullString
			if err := eRows.Scan(&e.ID, &tid, &e.Kind, &e.PayloadJSON, &e.CreatedAt); err == nil {
				if tid.Valid {
					e.TaskID = &tid.String
				}
				detail.Events = append(detail.Events, e)
			}
		}
	}

	if deps, dErr := s.ListTaskDependencies(taskID); dErr == nil {
		detail.DependsOn = deps
	}

	return detail, nil
}

// UpdateTask updates fields on a task and enforces transactional state rules:
// - Moving to blocked requires non-empty blocked_reason.
// - Moving to done promotes child tasks (parent_id = ? AND status = 'todo') to ready
//   in the same transaction and emits promoted events.
func (s *Store) UpdateTask(taskID string, in UpdateTaskInput) (*Task, []string, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	cur, err := scanTask(tx.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, taskID))
	if err != nil {
		return nil, nil, err
	}

	oldStatus := cur.Status
	if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
		cur.Title = strings.TrimSpace(*in.Title)
	}
	if in.Body != nil {
		cur.Body = *in.Body
	}
	if in.Assignee != nil && strings.TrimSpace(*in.Assignee) != "" {
		cur.Assignee = strings.TrimSpace(*in.Assignee)
	}
	if in.Priority != nil && *in.Priority >= 1 && *in.Priority <= 4 {
		cur.Priority = *in.Priority
	}
	if in.Starred != nil {
		cur.Starred = *in.Starred
	}
	if in.Summary != nil {
		cur.Summary = in.Summary
	}
	if in.WorktreePath != nil {
		w := strings.TrimSpace(*in.WorktreePath)
		if w == "" {
			cur.WorktreePath = nil
		} else {
			cur.WorktreePath = &w
		}
	}
	if in.Branch != nil {
		cur.Branch = in.Branch
	}
	if in.PRURL != nil {
		u := strings.TrimSpace(*in.PRURL)
		if u == "" {
			cur.PRURL = nil
		} else {
			cur.PRURL = &u
		}
	}
	if in.ExtraAllowedTools != nil {
		et := strings.TrimSpace(*in.ExtraAllowedTools)
		if et == "" {
			cur.ExtraAllowedTools = nil
		} else {
			cur.ExtraAllowedTools = &et
		}
	}
	if in.RequestedTools != nil {
		rt := strings.TrimSpace(*in.RequestedTools)
		if rt == "" {
			cur.RequestedTools = nil
		} else {
			cur.RequestedTools = &rt
		}
	}
	if in.AgentProvider != nil {
		ap := strings.ToLower(strings.TrimSpace(*in.AgentProvider))
		if ap == "" {
			cur.AgentProvider = nil
		} else {
			cur.AgentProvider = &ap
		}
	}
	if in.AgentEffort != nil {
		ae := strings.ToLower(strings.TrimSpace(*in.AgentEffort))
		if ae == "" {
			cur.AgentEffort = nil
		} else {
			cur.AgentEffort = &ae
		}
	}
	if in.BlockedReason != nil {
		r := strings.TrimSpace(*in.BlockedReason)
		if r == "" {
			cur.BlockedReason = nil
		} else {
			cur.BlockedReason = &r
		}
	}
	if in.Status != nil {
		st := strings.TrimSpace(*in.Status)
		if !IsValidStatus(st) {
			err = fmt.Errorf("invalid status %q", st)
			return nil, nil, err
		}
		if st == StatusBlocked && (cur.BlockedReason == nil || strings.TrimSpace(*cur.BlockedReason) == "") {
			err = errors.New("moving a task to blocked requires a non-empty blocked_reason")
			return nil, nil, err
		}
		if st != StatusBlocked && oldStatus == StatusBlocked && in.BlockedReason == nil {
			cur.BlockedReason = nil
			if in.RequestedTools == nil {
				cur.RequestedTools = nil
			}
		}
		cur.Status = st
	}

	now := nowUnix()
	cur.UpdatedAt = now

	starredInt := 0
	if cur.Starred {
		starredInt = 1
	}
	_, err = tx.Exec(
		`UPDATE tasks SET title = ?, body = ?, assignee = ?, status = ?, priority = ?, starred = ?,
		 worktree_path = ?, branch = ?, pr_url = ?, extra_allowed_tools = ?, requested_tools = ?, agent_provider = ?, agent_effort = ?, summary = ?, blocked_reason = ?, updated_at = ?
		 WHERE id = ?`,
		cur.Title, cur.Body, cur.Assignee, cur.Status, cur.Priority, starredInt,
		cur.WorktreePath, cur.Branch, cur.PRURL, cur.ExtraAllowedTools, cur.RequestedTools, cur.AgentProvider, cur.AgentEffort, cur.Summary, cur.BlockedReason, cur.UpdatedAt,
		taskID,
	)
	if err != nil {
		return nil, nil, err
	}

	var promotedIDs []string
	eventKind := "updated"
	payload := map[string]any{
		"from_status": oldStatus,
		"to_status":   cur.Status,
	}
	if cur.Summary != nil {
		payload["summary"] = *cur.Summary
	}

	if oldStatus != cur.Status {
		switch cur.Status {
		case StatusBlocked:
			eventKind = "blocked"
			if cur.BlockedReason != nil {
				payload["reason"] = *cur.BlockedReason
			}
		case StatusDone:
			eventKind = "completed"
			// Rule 3: promote all child tasks in todo -> ready atomically
			rows, qErr := tx.Query(`SELECT id FROM tasks WHERE parent_id = ? AND status = ?`, taskID, StatusTodo)
			if qErr != nil {
				err = qErr
				return nil, nil, err
			}
			for rows.Next() {
				var cid string
				if sErr := rows.Scan(&cid); sErr != nil {
					_ = rows.Close()
					err = sErr
					return nil, nil, err
				}
				promotedIDs = append(promotedIDs, cid)
			}
			_ = rows.Close()

			for _, cid := range promotedIDs {
				if _, err = tx.Exec(`UPDATE tasks SET status = ?, updated_at = ? WHERE id = ?`, StatusReady, now, cid); err != nil {
					return nil, nil, err
				}
				cidCopy := cid
				if err = insertEventTx(tx, &cidCopy, "promoted", map[string]any{
					"parent_id": taskID,
				}, now); err != nil {
					return nil, nil, err
				}
			}
			depPromoted, dErr := promoteUnblockedDependentsTx(tx, taskID, now)
			if dErr != nil {
				err = dErr
				return nil, nil, err
			}
			promotedIDs = append(promotedIDs, depPromoted...)
		}
	}

	if err = insertEventTx(tx, &taskID, eventKind, payload, now); err != nil {
		return nil, nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, nil, err
	}
	return cur, promotedIDs, nil
}

// BlockTask transitions a task to blocked with a required reason and appends a worker message.
func (s *Store) BlockTask(taskID, reason, author string) (*Task, error) {
	return s.BlockForPermissions(taskID, reason, "", author)
}

// BlockForPermissions transitions a task to blocked with a reason and optional
// comma-separated requested_tools list so the user can approve permissions in one click.
func (s *Store) BlockForPermissions(taskID, reason, requestedTools, author string) (*Task, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, errors.New("blocked reason must be non-empty")
	}
	if strings.TrimSpace(author) == "" {
		author = "worker"
	}
	var reqPtr *string
	if rt := strings.TrimSpace(requestedTools); rt != "" {
		reqPtr = &rt
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	var exists int
	if err = tx.QueryRow(`SELECT COUNT(1) FROM tasks WHERE id = ?`, taskID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		err = sql.ErrNoRows
		return nil, err
	}

	now := nowUnix()
	_, err = tx.Exec(
		`UPDATE tasks SET status = ?, blocked_reason = ?, requested_tools = ?, updated_at = ? WHERE id = ?`,
		StatusBlocked, reason, reqPtr, now, taskID,
	)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(
		`INSERT INTO task_messages (task_id, author, body, created_at) VALUES (?, ?, ?, ?)`,
		taskID, author, reason, now,
	)
	if err != nil {
		return nil, err
	}
	kind := "blocked"
	payload := map[string]any{
		"reason": reason,
		"author": author,
	}
	if reqPtr != nil {
		kind = "permission_requested"
		payload["requested_tools"] = *reqPtr
	}
	if err = insertEventTx(tx, &taskID, kind, payload, now); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(taskID)
}

// MergeToolLists deduplicates and merges comma-separated tool pattern lists.
func MergeToolLists(lists ...string) string {
	seen := make(map[string]bool)
	var out []string
	for _, list := range lists {
		for _, part := range strings.Split(list, ",") {
			p := strings.TrimSpace(part)
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return strings.Join(out, ",")
}

// GrantPermissions merges the approved tools into either the task's extra_allowed_tools
// (scope="task", default) or the project's allowed_tools (scope="project"), clears
// blocked_reason/requested_tools, moves the task back to ready, and records a message & event.
func (s *Store) GrantPermissions(taskID, tools, scope string) (*Task, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope != "project" {
		scope = "task"
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	cur, err := scanTask(tx.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, taskID))
	if err != nil {
		return nil, err
	}

	grant := strings.TrimSpace(tools)
	if grant == "" && cur.RequestedTools != nil {
		grant = strings.TrimSpace(*cur.RequestedTools)
	}
	grant = MergeToolLists(grant)
	if grant == "" {
		err = errors.New("no tool permissions specified to grant")
		return nil, err
	}

	if scope == "project" {
		var projTools string
		if err = tx.QueryRow(`SELECT allowed_tools FROM projects WHERE slug = ?`, cur.ProjectSlug).Scan(&projTools); err != nil {
			return nil, err
		}
		merged := MergeToolLists(projTools, grant)
		if _, err = tx.Exec(`UPDATE projects SET allowed_tools = ? WHERE slug = ?`, merged, cur.ProjectSlug); err != nil {
			return nil, err
		}
	} else {
		curExtra := ""
		if cur.ExtraAllowedTools != nil {
			curExtra = *cur.ExtraAllowedTools
		}
		merged := MergeToolLists(curExtra, grant)
		if _, err = tx.Exec(`UPDATE tasks SET extra_allowed_tools = ? WHERE id = ?`, merged, taskID); err != nil {
			return nil, err
		}
	}

	now := nowUnix()
	msg := fmt.Sprintf("Granted permission (%s): %s", scope, grant)
	if _, err = tx.Exec(
		`INSERT INTO task_messages (task_id, author, body, created_at) VALUES (?, 'user', ?, ?)`,
		taskID, msg, now,
	); err != nil {
		return nil, err
	}

	_, err = tx.Exec(
		`UPDATE tasks SET status = ?, blocked_reason = NULL, requested_tools = NULL, updated_at = ? WHERE id = ?`,
		StatusReady, now, taskID,
	)
	if err != nil {
		return nil, err
	}

	if err = insertEventTx(tx, &taskID, "permission_granted", map[string]any{
		"scope":   scope,
		"tools":   grant,
		"project": cur.ProjectSlug,
	}, now); err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(taskID)
}

// ReplyAndUnblock appends a user message to task_messages, clears blocked_reason,
// moves the task back to ready, and emits an unblocked event.
func (s *Store) ReplyAndUnblock(taskID, replyBody string) (*Task, error) {
	replyBody = strings.TrimSpace(replyBody)
	if replyBody == "" {
		return nil, errors.New("reply cannot be empty")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	cur, err := scanTask(tx.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, taskID))
	if err != nil {
		return nil, err
	}

	now := nowUnix()
	_, err = tx.Exec(
		`INSERT INTO task_messages (task_id, author, body, created_at) VALUES (?, 'user', ?, ?)`,
		taskID, replyBody, now,
	)
	if err != nil {
		return nil, err
	}

	newStatus := cur.Status
	eventKind := "updated"
	if cur.Status == StatusBlocked || cur.Status == StatusReview || cur.Status == StatusFailed {
		newStatus = StatusReady
		eventKind = "unblocked"
	}
	_, err = tx.Exec(
		`UPDATE tasks SET status = ?, blocked_reason = NULL, requested_tools = NULL, updated_at = ? WHERE id = ?`,
		newStatus, now, taskID,
	)
	if err != nil {
		return nil, err
	}

	if err = insertEventTx(tx, &taskID, eventKind, map[string]any{
		"from_status": cur.Status,
		"to_status":   newStatus,
		"reply":       replyBody,
	}, now); err != nil {
		return nil, err
	}

	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetTask(taskID)
}

// AddMessage appends a message to task_messages without changing task status.
func (s *Store) AddMessage(taskID, author, body string) error {
	body = strings.TrimSpace(body)
	if body == "" {
		return errors.New("message body cannot be empty")
	}
	if author == "" {
		author = "user"
	}
	_, err := s.db.Exec(
		`INSERT INTO task_messages (task_id, author, body, created_at) VALUES (?, ?, ?, ?)`,
		taskID, author, body, nowUnix(),
	)
	return err
}

// ClaimTask atomically moves a ready task to running and increments attempts.
// Returns (nil, nil) if the task is no longer ready.
func (s *Store) ClaimTask(taskID string) (*Task, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	now := nowUnix()
	res, err := tx.Exec(
		`UPDATE tasks SET status = ?, attempts = attempts + 1, updated_at = ? WHERE id = ? AND status = ?`,
		StatusRunning, now, taskID, StatusReady,
	)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		_ = tx.Rollback()
		return nil, nil
	}

	t, err := scanTask(tx.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, taskID))
	if err != nil {
		return nil, err
	}
	if err = insertEventTx(tx, &taskID, "claimed", map[string]any{
		"attempt": t.Attempts,
		"project": t.ProjectSlug,
	}, now); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return t, nil
}

// HandleWorkerExit enforces the post-exit guard:
// If the task is still running after the worker exits, requeue to ready while attempts < max_attempts;
// otherwise move to blocked with lastErr as blocked_reason and emit gave_up.
func (s *Store) HandleWorkerExit(taskID, lastErr string) (finalStatus string, task *Task, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	cur, err := scanTask(tx.QueryRow(`SELECT `+taskCols+` FROM tasks WHERE id = ?`, taskID))
	if err != nil {
		return "", nil, err
	}
	if cur.Status != StatusRunning {
		_ = tx.Rollback()
		return cur.Status, cur, nil
	}

	now := nowUnix()
	if cur.Attempts < cur.MaxAttempts {
		_, err = tx.Exec(`UPDATE tasks SET status = ?, updated_at = ? WHERE id = ?`, StatusReady, now, taskID)
		if err != nil {
			return "", nil, err
		}
		if err = insertEventTx(tx, &taskID, "updated", map[string]any{
			"from_status": StatusRunning,
			"to_status":   StatusReady,
			"note":        "worker exited without updating status; requeued",
			"last_error":  lastErr,
		}, now); err != nil {
			return "", nil, err
		}
		cur.Status = StatusReady
		cur.UpdatedAt = now
		if err = tx.Commit(); err != nil {
			return "", nil, err
		}
		return StatusReady, cur, nil
	}

	reason := strings.TrimSpace(lastErr)
	if reason == "" {
		reason = fmt.Sprintf("worker exited after %d attempts without completing the task", cur.Attempts)
	}
	_, err = tx.Exec(`UPDATE tasks SET status = ?, blocked_reason = ?, updated_at = ? WHERE id = ?`, StatusBlocked, reason, now, taskID)
	if err != nil {
		return "", nil, err
	}
	_, err = tx.Exec(`INSERT INTO task_messages (task_id, author, body, created_at) VALUES (?, 'worker', ?, ?)`, taskID, reason, now)
	if err != nil {
		return "", nil, err
	}
	if err = insertEventTx(tx, &taskID, "gave_up", map[string]any{
		"attempts": cur.Attempts,
		"reason":   reason,
	}, now); err != nil {
		return "", nil, err
	}
	cur.Status = StatusBlocked
	cur.BlockedReason = &reason
	cur.UpdatedAt = now
	if err = tx.Commit(); err != nil {
		return "", nil, err
	}
	return StatusBlocked, cur, nil
}

func (s *Store) LogEvent(taskID *string, kind string, payload any) error {
	raw := "{}"
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	_, err := s.db.Exec(
		`INSERT INTO events (task_id, kind, payload_json, created_at) VALUES (?, ?, ?, ?)`,
		taskID, kind, raw, nowUnix(),
	)
	return err
}

func (s *Store) ListEvents(limit int) ([]Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, task_id, kind, payload_json, created_at FROM events ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Event, 0)
	for rows.Next() {
		var e Event
		var tid sql.NullString
		if err := rows.Scan(&e.ID, &tid, &e.Kind, &e.PayloadJSON, &e.CreatedAt); err != nil {
			return nil, err
		}
		if tid.Valid {
			e.TaskID = &tid.String
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// RecordTaskUsage accumulates tokens, cost, and runtime duration onto a task.
func (s *Store) RecordTaskUsage(taskID string, tokens int, costUSD float64, durationSec int) error {
	_, err := s.db.Exec(
		`UPDATE tasks SET
			total_tokens = COALESCE(total_tokens, 0) + ?,
			cost_usd = COALESCE(cost_usd, 0) + ?,
			duration_sec = COALESCE(duration_sec, 0) + ?,
			updated_at = ?
		 WHERE id = ?`,
		tokens, costUSD, durationSec, nowUnix(), taskID,
	)
	return err
}

// ResetTaskAttempts resets a task's attempt counter to 0 and records an event.
func (s *Store) ResetTaskAttempts(taskID string) (*Task, error) {
	now := nowUnix()
	res, err := s.db.Exec(`UPDATE tasks SET attempts = 0, updated_at = ? WHERE id = ?`, now, taskID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, sql.ErrNoRows
	}
	_ = s.LogEvent(&taskID, "updated", map[string]any{
		"note": "attempts counter reset to 0",
	})
	return s.GetTask(taskID)
}

func (s *Store) DeleteTask(taskID string) error {
	res, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, taskID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RecoverOrphanedRunning finds tasks left in 'running' status from a previous
// process crash/restart and moves them back to 'ready' (if attempts < max_attempts)
// or 'blocked' (if exhausted), emitting a recovery event for each.
func (s *Store) RecoverOrphanedRunning() ([]string, error) {
	running, err := s.ListTasks("", StatusRunning)
	if err != nil {
		return nil, err
	}
	var recovered []string
	for _, t := range running {
		if _, _, hErr := s.HandleWorkerExit(t.ID, "recovered orphaned running task after app restart"); hErr != nil {
			continue
		}
		recovered = append(recovered, t.ID)
	}
	return recovered, nil
}
