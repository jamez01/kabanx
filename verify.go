package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"kabanx/internal/store"
)

// VerifyResult contains the result of running a project's configured verify_cmd.
type VerifyResult struct {
	Command string `json:"command"`
	Passed  bool   `json:"passed"`
	Output  string `json:"output"`
}

// RunProjectVerify runs the project's verify_cmd inside the task's worktree (or repo path).
func (a *App) RunProjectVerify(taskID string) (VerifyResult, error) {
	detail, err := a.store.GetTaskDetail(taskID)
	if err != nil {
		return VerifyResult{}, err
	}
	cmdStr := strings.TrimSpace(detail.Project.VerifyCmd)
	if cmdStr == "" {
		return VerifyResult{}, fmt.Errorf("no verify command configured for project %q", detail.Project.Slug)
	}
	target := detail.Project.RepoPath
	if detail.Task.WorktreePath != nil && *detail.Task.WorktreePath != "" {
		target = *detail.Task.WorktreePath
	}
	if info, statErr := os.Stat(target); statErr != nil || !info.IsDir() {
		return VerifyResult{}, fmt.Errorf("project %q is not checked out locally at %s", detail.Project.Slug, target)
	}

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	vctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(vctx, "cmd", "/C", cmdStr)
	} else {
		cmd = exec.CommandContext(vctx, "sh", "-c", cmdStr)
	}
	cmd.Dir = target
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	runErr := cmd.Run()
	return VerifyResult{
		Command: cmdStr,
		Passed:  runErr == nil,
		Output:  strings.TrimSpace(buf.String()),
	}, nil
}

// --- Task Templates ---

func (a *App) GetTaskTemplates() ([]store.TaskTemplate, error) {
	return a.store.GetTaskTemplates()
}

func (a *App) SaveTaskTemplates(items []store.TaskTemplate) error {
	return a.store.SaveTaskTemplates(items)
}

// --- Task Dependencies ---

func (a *App) AddTaskDependency(taskID, dependsOnID string) error {
	if err := a.store.AddTaskDependency(taskID, dependsOnID); err != nil {
		return err
	}
	a.emitBoard()
	return nil
}

func (a *App) RemoveTaskDependency(taskID, dependsOnID string) error {
	if err := a.store.RemoveTaskDependency(taskID, dependsOnID); err != nil {
		return err
	}
	a.emitBoard()
	return nil
}
