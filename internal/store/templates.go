package store

import "encoding/json"

const keyTaskTemplates = "task_templates"

// TaskTemplate defines a reusable pre-fill template for the New Task modal.
type TaskTemplate struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	TitlePrefix       string `json:"title_prefix,omitempty"`
	Body              string `json:"body"`
	Priority          int    `json:"priority"`
	AgentProvider     string `json:"agent_provider,omitempty"`
	AgentEffort       string `json:"agent_effort,omitempty"`
	ExtraAllowedTools string `json:"extra_allowed_tools,omitempty"`
}

func DefaultTaskTemplates() []TaskTemplate {
	return []TaskTemplate{
		{
			ID:          "bug-fix",
			Name:        "Bug Fix",
			TitlePrefix: "fix: ",
			Body:        "## Problem\nDescribe the bug and reproduction steps.\n\n## Expected Behavior\nWhat should happen instead.\n\n## Acceptance Criteria\n- [ ] Root cause fixed\n- [ ] Regression test added",
			Priority:    2,
		},
		{
			ID:          "feature",
			Name:        "Feature",
			TitlePrefix: "feat: ",
			Body:        "## Goal\nDescribe the user-facing behavior.\n\n## Scope\n- Keep changes minimal and focused\n- Update tests and docs where applicable",
			Priority:    2,
		},
		{
			ID:          "pr-review",
			Name:        "PR Review",
			TitlePrefix: "review: ",
			Body:        "## Review Focus\nCheck correctness, edge cases, error handling, and test coverage.\n\n## Output\nLeave a concise summary of findings and suggested changes.",
			Priority:    3,
		},
	}
}

func (s *Store) GetTaskTemplates() ([]TaskTemplate, error) {
	raw, ok, err := s.GetSetting(keyTaskTemplates)
	if err != nil || !ok {
		return DefaultTaskTemplates(), err
	}
	var out []TaskTemplate
	if err := json.Unmarshal([]byte(raw), &out); err != nil || len(out) == 0 {
		return DefaultTaskTemplates(), nil
	}
	return out, nil
}

func (s *Store) SaveTaskTemplates(items []TaskTemplate) error {
	if items == nil {
		items = []TaskTemplate{}
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.SetSetting(keyTaskTemplates, string(raw))
}
