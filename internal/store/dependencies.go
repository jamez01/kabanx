package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// AddTaskDependency adds a depends_on edge (taskID is blocked by dependsOnID),
// rejecting self-dependencies and cycles.
func (s *Store) AddTaskDependency(taskID, dependsOnID string) error {
	taskID = strings.TrimSpace(taskID)
	dependsOnID = strings.TrimSpace(dependsOnID)
	if taskID == "" || dependsOnID == "" {
		return errors.New("task_id and depends_on_id are required")
	}
	if taskID == dependsOnID {
		return errors.New("task cannot depend on itself")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	// Verify both tasks exist.
	for _, id := range []string{taskID, dependsOnID} {
		var cnt int
		if err = tx.QueryRow(`SELECT COUNT(1) FROM tasks WHERE id = ?`, id).Scan(&cnt); err != nil {
			return err
		}
		if cnt == 0 {
			err = fmt.Errorf("task %q not found", id)
			return err
		}
	}

	// Cycle check: ensure taskID is not reachable from dependsOnID.
	visited := map[string]bool{dependsOnID: true}
	queue := []string{dependsOnID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rows, qErr := tx.Query(`SELECT depends_on_id FROM task_dependencies WHERE task_id = ?`, cur)
		if qErr != nil {
			err = qErr
			return err
		}
		for rows.Next() {
			var next string
			if sErr := rows.Scan(&next); sErr != nil {
				_ = rows.Close()
				err = sErr
				return err
			}
			if next == taskID {
				_ = rows.Close()
				err = fmt.Errorf("adding dependency %s -> %s would create a cycle", taskID, dependsOnID)
				return err
			}
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
		_ = rows.Close()
	}

	if _, err = tx.Exec(
		`INSERT OR IGNORE INTO task_dependencies (task_id, depends_on_id) VALUES (?, ?)`,
		taskID, dependsOnID,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// ListTaskDependencies returns task summaries that taskID depends on.
func (s *Store) ListTaskDependencies(taskID string) ([]ChildSummary, error) {
	rows, err := s.db.Query(
		`SELECT t.id, t.title, t.status
		 FROM task_dependencies d
		 JOIN tasks t ON t.id = d.depends_on_id
		 WHERE d.task_id = ?
		 ORDER BY t.priority ASC, t.created_at ASC`,
		taskID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChildSummary, 0)
	for rows.Next() {
		var cs ChildSummary
		if err := rows.Scan(&cs.ID, &cs.Title, &cs.Status); err != nil {
			return nil, err
		}
		out = append(out, cs)
	}
	return out, rows.Err()
}

// RemoveTaskDependency removes a depends_on edge.
func (s *Store) RemoveTaskDependency(taskID, dependsOnID string) error {
	_, err := s.db.Exec(
		`DELETE FROM task_dependencies WHERE task_id = ? AND depends_on_id = ?`,
		taskID, dependsOnID,
	)
	return err
}

// promoteUnblockedDependentsTx finds todo tasks that depended on completedID and
// promotes those whose parent (if any) and all task_dependencies are now done.
func promoteUnblockedDependentsTx(tx *sql.Tx, completedID string, now int64) ([]string, error) {
	rows, err := tx.Query(
		`SELECT DISTINCT t.id
		 FROM task_dependencies d
		 JOIN tasks t ON t.id = d.task_id
		 WHERE d.depends_on_id = ? AND t.status = ?`,
		completedID, StatusTodo,
	)
	if err != nil {
		return nil, err
	}
	var candidates []string
	for rows.Next() {
		var id string
		if sErr := rows.Scan(&id); sErr != nil {
			_ = rows.Close()
			return nil, sErr
		}
		candidates = append(candidates, id)
	}
	_ = rows.Close()

	var promoted []string
	for _, cid := range candidates {
		// Check remaining non-done dependencies.
		var openDeps int
		if err := tx.QueryRow(
			`SELECT COUNT(1)
			 FROM task_dependencies d
			 JOIN tasks dep ON dep.id = d.depends_on_id
			 WHERE d.task_id = ? AND dep.status != ?`,
			cid, StatusDone,
		).Scan(&openDeps); err != nil {
			return nil, err
		}
		if openDeps > 0 {
			continue
		}
		// Check parent if set.
		var parentID sql.NullString
		if err := tx.QueryRow(`SELECT parent_id FROM tasks WHERE id = ?`, cid).Scan(&parentID); err != nil {
			return nil, err
		}
		if parentID.Valid && parentID.String != "" {
			var pStatus string
			if err := tx.QueryRow(`SELECT status FROM tasks WHERE id = ?`, parentID.String).Scan(&pStatus); err == nil && pStatus != StatusDone {
				continue
			}
		}
		if _, err := tx.Exec(`UPDATE tasks SET status = ?, updated_at = ? WHERE id = ?`, StatusReady, now, cid); err != nil {
			return nil, err
		}
		cidCopy := cid
		if err := insertEventTx(tx, &cidCopy, "promoted", map[string]any{
			"dependency_id": completedID,
		}, now); err != nil {
			return nil, err
		}
		promoted = append(promoted, cid)
	}
	return promoted, nil
}
