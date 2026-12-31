package store

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

type Project struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	RepoPath     string `json:"repo_path"`
	BaseBranch   string `json:"base_branch"`
	AllowedTools string `json:"allowed_tools"`
	VerifyCmd    string `json:"verify_cmd,omitempty"`
	Active       bool   `json:"active"`
	CreatedAt    int64  `json:"created_at"`
}

type CreateProjectInput struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	RepoPath     string `json:"repo_path"`
	BaseBranch   string `json:"base_branch"`
	AllowedTools string `json:"allowed_tools"`
	VerifyCmd    string `json:"verify_cmd"`
	Active       *bool  `json:"active"`
}

type UpdateProjectInput struct {
	Name         *string `json:"name"`
	RepoPath     *string `json:"repo_path"`
	BaseBranch   *string `json:"base_branch"`
	AllowedTools *string `json:"allowed_tools"`
	VerifyCmd    *string `json:"verify_cmd"`
	Active       *bool   `json:"active"`
}

var nonSlugRe = regexp.MustCompile(`[^a-z0-9]+`)

func Slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		s = "repo"
	}
	return s
}

func (s *Store) CreateProject(in CreateProjectInput) (*Project, error) {
	repoPath := strings.TrimSpace(in.RepoPath)
	if repoPath == "" {
		return nil, errors.New("repo_path is required")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		parts := strings.FieldsFunc(repoPath, func(r rune) bool { return r == '/' || r == '\\' })
		if len(parts) > 0 {
			name = parts[len(parts)-1]
		} else {
			name = "repo"
		}
	}
	slug := strings.TrimSpace(in.Slug)
	if slug == "" {
		slug = Slugify(name)
	} else {
		slug = Slugify(slug)
	}
	baseBranch := strings.TrimSpace(in.BaseBranch)
	if baseBranch == "" {
		baseBranch = "main"
	}
	allowedTools := strings.TrimSpace(in.AllowedTools)
	if allowedTools == "" {
		allowedTools = DefaultAllowedTools
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	activeInt := 0
	if active {
		activeInt = 1
	}
	now := nowUnix()

	_, err := s.db.Exec(
		`INSERT INTO projects (slug, name, repo_path, base_branch, allowed_tools, verify_cmd, active, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		slug, name, repoPath, baseBranch, allowedTools, strings.TrimSpace(in.VerifyCmd), activeInt, now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert project: %w", err)
	}
	return s.GetProject(slug)
}

func (s *Store) GetProject(slug string) (*Project, error) {
	var p Project
	var activeInt int
	err := s.db.QueryRow(
		`SELECT slug, name, repo_path, base_branch, allowed_tools, verify_cmd, active, created_at
		 FROM projects WHERE slug = ?`, slug,
	).Scan(&p.Slug, &p.Name, &p.RepoPath, &p.BaseBranch, &p.AllowedTools, &p.VerifyCmd, &activeInt, &p.CreatedAt)
	if err != nil {
		return nil, err
	}
	p.Active = activeInt != 0
	return &p, nil
}

func (s *Store) ListProjects(onlyActive bool) ([]Project, error) {
	query := `SELECT slug, name, repo_path, base_branch, allowed_tools, verify_cmd, active, created_at FROM projects`
	if onlyActive {
		query += ` WHERE active = 1`
	}
	query += ` ORDER BY name ASC, slug ASC`

	rows, err := s.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Project, 0)
	for rows.Next() {
		var p Project
		var activeInt int
		if err := rows.Scan(&p.Slug, &p.Name, &p.RepoPath, &p.BaseBranch, &p.AllowedTools, &p.VerifyCmd, &activeInt, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.Active = activeInt != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) UpdateProject(slug string, in UpdateProjectInput) (*Project, error) {
	p, err := s.GetProject(slug)
	if err != nil {
		return nil, err
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if in.RepoPath != nil && strings.TrimSpace(*in.RepoPath) != "" {
		p.RepoPath = strings.TrimSpace(*in.RepoPath)
	}
	if in.BaseBranch != nil && strings.TrimSpace(*in.BaseBranch) != "" {
		p.BaseBranch = strings.TrimSpace(*in.BaseBranch)
	}
	if in.AllowedTools != nil {
		tools := strings.TrimSpace(*in.AllowedTools)
		if tools == "" {
			tools = DefaultAllowedTools
		}
		p.AllowedTools = tools
	}
	if in.VerifyCmd != nil {
		p.VerifyCmd = strings.TrimSpace(*in.VerifyCmd)
	}
	if in.Active != nil {
		p.Active = *in.Active
	}
	activeInt := 0
	if p.Active {
		activeInt = 1
	}
	_, err = s.db.Exec(
		`UPDATE projects SET name = ?, repo_path = ?, base_branch = ?, allowed_tools = ?, verify_cmd = ?, active = ? WHERE slug = ?`,
		p.Name, p.RepoPath, p.BaseBranch, p.AllowedTools, p.VerifyCmd, activeInt, slug,
	)
	if err != nil {
		return nil, fmt.Errorf("update project: %w", err)
	}
	return p, nil
}

func (s *Store) DeleteProject(slug string) error {
	res, err := s.db.Exec(`DELETE FROM projects WHERE slug = ?`, slug)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
