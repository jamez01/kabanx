package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const DefaultAllowedTools = "Read,Edit,Write,Grep,Glob,mcp__kabanx__*,Bash(git diff *),Bash(git status *)"

type Store struct {
	db     *sql.DB
	dbPath string
}

// Open opens (or creates) the SQLite database at dbPath, applies required PRAGMAs,
// and runs schema migrations.
func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}

	// modernc.org/sqlite supports _pragma query params so every pooled connection gets them.
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Keep connections modest and apply PRAGMAs explicitly on initial conn too.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

	s := &Store{db: db, dbPath: dbPath}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) DBPath() string {
	return s.dbPath
}

// DataVersion returns SQLite's PRAGMA data_version, which increments whenever
// another connection (such as an external `kabanx mcp` session) commits a write.
func (s *Store) DataVersion() (int64, error) {
	var v int64
	if err := s.db.QueryRow(`PRAGMA data_version;`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS projects (
			slug TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			repo_path TEXT NOT NULL UNIQUE,
			base_branch TEXT NOT NULL DEFAULT 'main',
			allowed_tools TEXT NOT NULL DEFAULT 'Read,Edit,Write,Grep,Glob,mcp__kabanx__*,Bash(git diff *),Bash(git status *)',
			verify_cmd TEXT NOT NULL DEFAULT '',
			active INTEGER NOT NULL DEFAULT 1,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS tasks (
			id TEXT PRIMARY KEY,
			project_slug TEXT NOT NULL REFERENCES projects(slug) ON DELETE CASCADE,
			parent_id TEXT REFERENCES tasks(id) ON DELETE SET NULL,
			title TEXT NOT NULL,
			body TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL CHECK (status IN ('triage', 'todo', 'ready', 'running', 'blocked', 'waiting', 'review', 'done', 'failed', 'ignored')),
			priority INTEGER NOT NULL DEFAULT 2,
			starred INTEGER NOT NULL DEFAULT 0,
			worktree_path TEXT,
			branch TEXT,
			pr_url TEXT,
			extra_allowed_tools TEXT,
			requested_tools TEXT,
			agent_provider TEXT,
			agent_effort TEXT,
			summary TEXT,
			blocked_reason TEXT,
			total_tokens INTEGER,
			cost_usd REAL,
			duration_sec INTEGER,
			attempts INTEGER NOT NULL DEFAULT 0,
			max_attempts INTEGER NOT NULL DEFAULT 3,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS task_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
			author TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id TEXT REFERENCES tasks(id) ON DELETE CASCADE,
			kind TEXT NOT NULL,
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_project_status ON tasks(project_slug, status);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_parent ON tasks(parent_id);`,
		`CREATE INDEX IF NOT EXISTS idx_task_messages_task ON task_messages(task_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_events_task ON events(task_id, created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_events_created ON events(created_at DESC);`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS task_dependencies (
			task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
			depends_on_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
			PRIMARY KEY (task_id, depends_on_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_task_deps_dep ON task_dependencies(depends_on_id);`,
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

	for _, stmt := range stmts {
		if _, err = tx.Exec(stmt); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.ensureColumns()
}

func (s *Store) ensureColumns() error {
	if err := s.ensureProjectColumns(); err != nil {
		return err
	}
	return s.ensureTaskColumns()
}

func (s *Store) ensureProjectColumns() error {
	existing := make(map[string]bool)
	rows, err := s.db.Query(`PRAGMA table_info(projects);`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			existing[name] = true
		}
	}
	if !existing["verify_cmd"] {
		if _, err := s.db.Exec(`ALTER TABLE projects ADD COLUMN verify_cmd TEXT NOT NULL DEFAULT '';`); err != nil {
			return fmt.Errorf("add column verify_cmd: %w", err)
		}
	}
	return nil
}

// ensureTaskColumns adds newer columns safely on existing databases.
func (s *Store) ensureTaskColumns() error {
	cols := []struct {
		name string
		ddl  string
	}{
		{"pr_url", `ALTER TABLE tasks ADD COLUMN pr_url TEXT;`},
		{"extra_allowed_tools", `ALTER TABLE tasks ADD COLUMN extra_allowed_tools TEXT;`},
		{"requested_tools", `ALTER TABLE tasks ADD COLUMN requested_tools TEXT;`},
		{"agent_provider", `ALTER TABLE tasks ADD COLUMN agent_provider TEXT;`},
		{"agent_effort", `ALTER TABLE tasks ADD COLUMN agent_effort TEXT;`},
		{"total_tokens", `ALTER TABLE tasks ADD COLUMN total_tokens INTEGER;`},
		{"cost_usd", `ALTER TABLE tasks ADD COLUMN cost_usd REAL;`},
		{"duration_sec", `ALTER TABLE tasks ADD COLUMN duration_sec INTEGER;`},
		{"starred", `ALTER TABLE tasks ADD COLUMN starred INTEGER NOT NULL DEFAULT 0;`},
	}
	existing := make(map[string]bool)
	rows, err := s.db.Query(`PRAGMA table_info(tasks);`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			existing[name] = true
		}
	}
	for _, c := range cols {
		if !existing[c.name] {
			if _, err := s.db.Exec(c.ddl); err != nil {
				return fmt.Errorf("add column %s: %w", c.name, err)
			}
		}
	}
	if existing["assignee"] {
		if _, err := s.db.Exec(`ALTER TABLE tasks DROP COLUMN assignee;`); err != nil {
			return fmt.Errorf("drop column assignee: %w", err)
		}
	}
	return s.ensureStatusCheck()
}

// ensureStatusCheck rebuilds tasks table once on older DBs whose CHECK
// constraint does not yet allow 'ignored' and 'waiting'.
func (s *Store) ensureStatusCheck() error {
	var createSQL string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='tasks'`).Scan(&createSQL); err != nil {
		return err
	}
	if len(createSQL) == 0 || (strings.Contains(createSQL, "'ignored'") && strings.Contains(createSQL, "'waiting'")) {
		return nil
	}

	if _, err := s.db.Exec(`PRAGMA foreign_keys = OFF;`); err != nil {
		return err
	}
	defer func() { _, _ = s.db.Exec(`PRAGMA foreign_keys = ON;`) }()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	stmts := []string{
		`CREATE TABLE tasks_new (
			id TEXT PRIMARY KEY,
			project_slug TEXT NOT NULL REFERENCES projects(slug) ON DELETE CASCADE,
			parent_id TEXT REFERENCES tasks(id) ON DELETE SET NULL,
			title TEXT NOT NULL,
			body TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL CHECK (status IN ('triage', 'todo', 'ready', 'running', 'blocked', 'waiting', 'review', 'done', 'failed', 'ignored')),
			priority INTEGER NOT NULL DEFAULT 2,
			starred INTEGER NOT NULL DEFAULT 0,
			worktree_path TEXT,
			branch TEXT,
			pr_url TEXT,
			extra_allowed_tools TEXT,
			requested_tools TEXT,
			agent_provider TEXT,
			agent_effort TEXT,
			summary TEXT,
			blocked_reason TEXT,
			total_tokens INTEGER,
			cost_usd REAL,
			duration_sec INTEGER,
			attempts INTEGER NOT NULL DEFAULT 0,
			max_attempts INTEGER NOT NULL DEFAULT 3,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`INSERT INTO tasks_new (id, project_slug, parent_id, title, body, status, priority, starred, worktree_path, branch, pr_url, extra_allowed_tools, requested_tools, agent_provider, agent_effort, summary, blocked_reason, attempts, max_attempts, created_at, updated_at)
		 SELECT id, project_slug, parent_id, title, body, status, priority, starred, worktree_path, branch, pr_url, extra_allowed_tools, requested_tools, agent_provider, agent_effort, summary, blocked_reason, attempts, max_attempts, created_at, updated_at FROM tasks;`,
		`DROP TABLE tasks;`,
		`ALTER TABLE tasks_new RENAME TO tasks;`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_status ON tasks(status);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_project_status ON tasks(project_slug, status);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_parent ON tasks(parent_id);`,
	}
	for _, stmt := range stmts {
		if _, err = tx.Exec(stmt); err != nil {
			return fmt.Errorf("migrate ignored status: %w", err)
		}
	}
	return tx.Commit()
}

func nowUnix() int64 {
	return time.Now().Unix()
}
