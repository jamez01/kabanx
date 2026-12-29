package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"kabanx/internal/gitutil"
	"kabanx/internal/notify"
	"kabanx/internal/provider"
	"kabanx/internal/store"
)

type DiscoveryStatus struct {
	Running    bool   `json:"running"`
	Mode       string `json:"mode"` // "full" | "github" | "local" | "custom"
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	Message    string `json:"message"`
	Error      string `json:"error"`
	LogPath    string `json:"log_path"`
	ReposFound int    `json:"repos_found"`
}

// DiscoveredRepo represents a git repository found inside a configured workspace folder.
type DiscoveredRepo struct {
	Path          string  `json:"path"`
	Name          string  `json:"name"`
	BaseBranch    string  `json:"base_branch"`
	Registered    bool    `json:"registered"`
	RemoteURL     string  `json:"remote_url,omitempty"`
	TopAuthor     string  `json:"top_author,omitempty"`
	UserCommits   int     `json:"user_commits"`
	TotalCommits  int     `json:"total_commits"`
	UserShare     float64 `json:"user_share"`
	IsPrimaryOwner bool   `json:"is_primary_owner"`
}

func currentGitIdentity() (name, email string) {
	if out, err := exec.Command("git", "config", "--global", "user.name").Output(); err == nil {
		name = strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("git", "config", "--global", "user.email").Output(); err == nil {
		email = strings.TrimSpace(string(out))
	}
	return name, email
}

func detectRepoOwnership(repoPath, userName, userEmail string) (remoteURL, topAuthor string, userCommits, totalCommits int, userShare float64, isPrimary bool) {
	if out, err := exec.Command("git", "-C", repoPath, "remote", "get-url", "origin").Output(); err == nil {
		remoteURL = strings.TrimSpace(string(out))
	}
	out, err := exec.Command("git", "-C", repoPath, "shortlog", "-sne", "--no-merges", "HEAD").Output()
	if err != nil {
		return
	}
	uNameLower := strings.ToLower(strings.TrimSpace(userName))
	uEmailLower := strings.ToLower(strings.TrimSpace(userEmail))
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for idx, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		var count int
		_, _ = fmt.Sscanf(strings.TrimSpace(parts[0]), "%d", &count)
		author := strings.TrimSpace(parts[1])
		totalCommits += count
		if idx == 0 {
			topAuthor = author
		}
		authorLower := strings.ToLower(author)
		matched := false
		if uEmailLower != "" && strings.Contains(authorLower, "<"+uEmailLower+">") {
			matched = true
		} else if uNameLower != "" && strings.Contains(authorLower, uNameLower) {
			matched = true
		}
		if matched {
			userCommits += count
		}
	}
	if totalCommits > 0 {
		userShare = float64(userCommits) / float64(totalCommits)
	}
	topLower := strings.ToLower(topAuthor)
	isTop := (uEmailLower != "" && strings.Contains(topLower, "<"+uEmailLower+">")) ||
		(uNameLower != "" && strings.Contains(topLower, uNameLower))
	isPrimary = isTop || userShare >= 0.4
	return
}

// ScanWorkspaceRepos walks each configured workspace directory up to maxDepth (default 2)
// looking for git repositories (.git directory or file).
func ScanWorkspaceRepos(workspaceDirs []string, registeredPaths map[string]bool) []DiscoveredRepo {
	userName, userEmail := currentGitIdentity()
	seen := make(map[string]bool)
	var out []DiscoveredRepo

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 2 {
			return
		}
		abs, err := filepath.Abs(dir)
		if err != nil || seen[abs] {
			return
		}
		if info, err := os.Stat(filepath.Join(abs, ".git")); err == nil && (info.IsDir() || !info.IsDir()) {
			seen[abs] = true
			remoteURL, topAuthor, uCommits, tCommits, uShare, isPrimary := detectRepoOwnership(abs, userName, userEmail)
			out = append(out, DiscoveredRepo{
				Path:           abs,
				Name:           filepath.Base(abs),
				BaseBranch:     gitutil.DetectBaseBranch(abs),
				Registered:     registeredPaths[abs],
				RemoteURL:      remoteURL,
				TopAuthor:      topAuthor,
				UserCommits:    uCommits,
				TotalCommits:   tCommits,
				UserShare:      uShare,
				IsPrimaryOwner: isPrimary,
			})
			return
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "target" || name == "vendor" || name == "_build" || name == "deps" {
				continue
			}
			walk(filepath.Join(abs, name), depth+1)
		}
	}

	for _, d := range workspaceDirs {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		walk(d, 0)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// FindGlobalClaudeMDs returns existing global CLAUDE.md instruction files for the current user.
func FindGlobalClaudeMDs() []string {
	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".claude", "CLAUDE.md"),
			filepath.Join(home, "CLAUDE.md"),
		)
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		candidates = append(candidates, filepath.Join(cfgDir, "claude", "CLAUDE.md"))
	}
	seen := make(map[string]bool)
	var found []string
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil || seen[abs] {
			continue
		}
		if info, err := os.Stat(abs); err == nil && !info.IsDir() {
			seen[abs] = true
			found = append(found, abs)
		}
	}
	return found
}

func (e *Engine) GetDiscoveryStatus() DiscoveryStatus {
	e.discMu.Lock()
	defer e.discMu.Unlock()
	return e.discStatus
}

func (e *Engine) GetDiscoveryLog() (string, error) {
	e.discMu.Lock()
	logPath := e.discLogPath
	e.discMu.Unlock()
	if logPath == "" {
		return "", nil
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (e *Engine) CancelDiscovery() {
	e.discMu.Lock()
	cancel := e.discCancel
	e.discMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) StartDiscovery(parentCtx context.Context, cfg store.DiscoveryConfig) error {
	return e.startDiscoveryWithMode(parentCtx, cfg, "full", nil)
}

// StartQuickGitHubSync runs a fast GitHub-only discovery sync against registered repos.
func (e *Engine) StartQuickGitHubSync(parentCtx context.Context) error {
	cfg, err := e.store.GetDiscoveryConfig()
	if err != nil {
		cfg = store.DefaultDiscoveryConfig()
	}
	cfg.IncludeGitHub = true
	return e.startDiscoveryWithMode(parentCtx, cfg, "github", nil)
}

// StartLocalSync runs a local-only discovery sync checking docs/notes, global CLAUDE.md, and workspace repos.
func (e *Engine) StartLocalSync(parentCtx context.Context) error {
	cfg, err := e.store.GetDiscoveryConfig()
	if err != nil {
		cfg = store.DefaultDiscoveryConfig()
	}
	cfg.IncludeGitHub = false
	return e.startDiscoveryWithMode(parentCtx, cfg, "local", nil)
}

// StartCustomSync runs an optional user-defined LLM prompt sync (e.g. for MCP integrations).
func (e *Engine) StartCustomSync(parentCtx context.Context, syncID string) error {
	schedCfg, err := e.store.GetSyncScheduleConfig()
	if err != nil {
		return err
	}
	var target *store.CustomSyncItem
	for i := range schedCfg.CustomSyncs {
		if schedCfg.CustomSyncs[i].ID == syncID {
			cp := schedCfg.CustomSyncs[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return fmt.Errorf("custom sync %q not found", syncID)
	}
	if strings.TrimSpace(target.Prompt) == "" {
		return fmt.Errorf("custom sync %q has an empty prompt", target.Name)
	}
	discCfg, err := e.store.GetDiscoveryConfig()
	if err != nil {
		discCfg = store.DefaultDiscoveryConfig()
	}
	return e.startDiscoveryWithMode(parentCtx, discCfg, "custom", target)
}

func (e *Engine) startDiscoveryWithMode(parentCtx context.Context, cfg store.DiscoveryConfig, mode string, customSync *store.CustomSyncItem) error {
	e.discMu.Lock()
	if e.discStatus.Running {
		e.discMu.Unlock()
		return errors.New("discovery is already running")
	}

	aiCfg, _ := e.store.GetAIConfig()
	provInfo, pErr := provider.ResolveWithPolicy(aiCfg.DiscoverProvider, aiCfg.WorkerProvider, aiCfg.DisabledProviderMap())
	if pErr != nil {
		e.discMu.Unlock()
		return pErr
	}
	claudePath := provInfo.Path

	ctx, cancel := context.WithTimeout(parentCtx, 8*time.Minute)
	logPath := filepath.Join(e.logsDir, fmt.Sprintf("discover-%s-%d.log", mode, time.Now().Unix()))
	e.discCancel = cancel
	e.discLogPath = logPath
	startMsg := "Scanning workspace folders and sources..."
	switch mode {
	case "github":
		startMsg = "Running quick GitHub sync..."
	case "local":
		startMsg = "Running local docs/notes & repo sync..."
	case "custom":
		if customSync != nil && customSync.Name != "" {
			startMsg = fmt.Sprintf("Running custom sync: %s...", customSync.Name)
		} else {
			startMsg = "Running custom LLM sync..."
		}
	}
	e.discStatus = DiscoveryStatus{
		Running:   true,
		Mode:      mode,
		StartedAt: time.Now().Unix(),
		Message:   startMsg,
		LogPath:   logPath,
	}
	e.discMu.Unlock()

	e.emit("discover:status")

	e.wg.Add(1)
	go e.runDiscovery(ctx, cancel, claudePath, cfg, mode, customSync, logPath)
	return nil
}

func (e *Engine) runDiscovery(ctx context.Context, cancel context.CancelFunc, claudePath string, cfg store.DiscoveryConfig, mode string, customSync *store.CustomSyncItem, logPath string) {
	defer e.wg.Done()
	defer cancel()

	cooldownKey := mode
	customID := ""
	if mode == "custom" && customSync != nil {
		customID = customSync.ID
		cooldownKey = "custom:" + customID
	}

	finish := func(msg, errStr string) {
		now := time.Now()
		e.discMu.Lock()
		e.discStatus.Running = false
		e.discStatus.FinishedAt = now.Unix()
		e.discStatus.Message = msg
		e.discStatus.Error = errStr
		e.discCancel = nil
		if errStr == "" {
			delete(e.syncCooldown, cooldownKey)
		} else {
			e.syncCooldown[cooldownKey] = now.Add(syncFailureBackoff)
		}
		e.discMu.Unlock()
		if errStr == "" {
			if latestCfg, cErr := e.store.GetDiscoveryConfig(); cErr == nil {
				latestCfg.LastRunAt = now.Unix()
				_ = e.store.SaveDiscoveryConfig(latestCfg)
			}
			_ = e.store.MarkSyncCompleted(mode, customID, now.Unix())
		}
		e.emit("discover:status")
		e.emit("board:updated")
		if errStr == "" {
			e.triggerSyncCheck()
		}
	}

	logFile, err := os.Create(logPath)
	if err == nil {
		defer logFile.Close()
	}
	writeLog := func(format string, args ...any) {
		line := fmt.Sprintf("[%s] "+format+"\n", append([]any{time.Now().Format(time.RFC3339)}, args...)...)
		if logFile != nil {
			_, _ = logFile.WriteString(line)
		}
	}

	// Persist config for full runs.
	if mode == "full" {
		_ = e.store.SaveDiscoveryConfig(cfg)
	}

	existingProjects, _ := e.store.ListProjects(false)
	registeredPaths := make(map[string]bool, len(existingProjects))
	for _, p := range existingProjects {
		if abs, err := filepath.Abs(p.RepoPath); err == nil {
			registeredPaths[abs] = true
		}
		registeredPaths[p.RepoPath] = true
	}

	var discoveredRepos []DiscoveredRepo
	if mode == "full" || mode == "local" {
		discoveredRepos = ScanWorkspaceRepos(cfg.WorkspaceDirs, registeredPaths)
	}
	e.discMu.Lock()
	e.discStatus.ReposFound = len(discoveredRepos)
	switch mode {
	case "github":
		e.discStatus.Message = "Checking GitHub issues & PRs..."
	case "local":
		e.discStatus.Message = fmt.Sprintf("Found %d local repo(s); checking docs/notes...", len(discoveredRepos))
	case "custom":
		if customSync != nil {
			e.discStatus.Message = fmt.Sprintf("Running custom sync: %s...", customSync.Name)
		} else {
			e.discStatus.Message = "Running custom LLM sync..."
		}
	default:
		e.discStatus.Message = fmt.Sprintf("Found %d repos; invoking discovery agent...", len(discoveredRepos))
	}
	e.discMu.Unlock()
	e.emit("discover:status")

	writeLog("Starting discovery (mode=%s): workspace_dirs=%v docs_dirs=%v github=%v claude_md=%v default_status=%s",
		mode, cfg.WorkspaceDirs, cfg.DocsDirs, cfg.IncludeGitHub, cfg.IncludeClaude, cfg.DefaultStatus)
	writeLog("Pre-scanned %d git repos", len(discoveredRepos))

	globalClaudeFiles := []string{}
	if (mode == "full" || mode == "local") && cfg.IncludeClaude {
		globalClaudeFiles = FindGlobalClaudeMDs()
	}

	// Fast zero-LLM exit for Local Sync when no local sources are configured.
	if mode == "local" && len(cfg.WorkspaceDirs) == 0 && len(cfg.DocsDirs) == 0 && len(globalClaudeFiles) == 0 {
		msg := "Local Sync: no workspace, docs, or CLAUDE.md sources configured"
		writeLog("%s", msg)
		finish(msg, "")
		return
	}

	ghPath, ghErr := exec.LookPath("gh")
	hasGH := mode != "local" && mode != "custom" && cfg.IncludeGitHub && ghErr == nil && ghPath != ""
	ghUser := ""
	if hasGH {
		if out, err := exec.CommandContext(ctx, ghPath, "api", "user", "--jq", ".login").Output(); err == nil {
			ghUser = strings.TrimSpace(string(out))
		}
	}

	existingTasks, _ := e.store.ListTasks("", "")

	// Extract already-tracked GitHub URLs so we never re-create existing items.
	// Keep direct URLs (title, body, pr_url) separate from indirect mentions
	// (summary, blocked_reason) so passing mentions don't suppress PR cards.
	directTrackedURLs, allTrackedURLs := extractTrackedURLs(existingTasks)

	var ownedGH []ghSearchItem
	var ghErrs []string
	if hasGH && ghUser != "" {
		ownedGH, ghErrs = fetchOwnedGitHubItems(ctx, ghPath, ghUser, directTrackedURLs, allTrackedURLs)
		for _, ge := range ghErrs {
			writeLog("ERROR: GitHub query failed: %s", ge)
		}
		writeLog("Pre-filtered owned GitHub items for @%s: %d new untracked item(s) (%d query error(s))", ghUser, len(ownedGH), len(ghErrs))
	}

	// If Quick GitHub Sync failed and found nothing, report failure instead of
	// claiming "no new items" or marking the sync complete.
	if mode == "github" && len(ghErrs) > 0 && len(ownedGH) == 0 {
		errMsg := strings.Join(ghErrs, "; ")
		msg := fmt.Sprintf("Quick GitHub Sync failed (%d query error(s))", len(ghErrs))
		writeLog("ERROR: %s: %s", msg, errMsg)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "github_sync_error",
			"reason":   errMsg,
		})
		finish(msg, errMsg)
		return
	}

	// Fast zero-LLM exit for Quick GitHub Sync when nothing new belongs to the user.
	if mode == "github" && len(ownedGH) == 0 {
		msg := "Quick GitHub Sync: no new assigned/review-requested/authored items"
		writeLog("%s", msg)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "github_sync",
			"reason":   msg,
		})
		finish(msg, "")
		return
	}

	cfgPath, cleanup, err := e.writeMCPConfigForRole(store.RoleDiscovery)
	if err != nil {
		writeLog("ERROR: mcp config failed: %v", err)
		finish("Discovery failed", err.Error())
		return
	}
	defer cleanup()

	var prompt string
	if mode == "custom" && customSync != nil {
		prompt = buildCustomSyncPrompt(cfg, *customSync, existingProjects, existingTasks)
	} else {
		promptCfg := cfg
		if mode == "github" {
			promptCfg.DocsDirs = nil
			promptCfg.WorkspaceDirs = nil
		}
		if mode == "local" {
			promptCfg.IncludeGitHub = false
		}
		prompt = buildDiscoveryPrompt(promptCfg, existingProjects, discoveredRepos, existingTasks, globalClaudeFiles, hasGH, ghUser)
		if hasGH && ghUser != "" {
			prompt += "\n" + formatOwnedGitHubSection(ownedGH)
		}
		if mode == "github" {
			prompt += "\nIMPORTANT: This is a Quick GitHub Sync. Do NOT read local files, Obsidian notes, or workspace repos. ONLY create cards from the Pre-Filtered GitHub Issues & PRs list above using mcp__kabanx__kanban_create.\n"
			if syncState, sErr := e.store.GetGitHubSyncState(); sErr == nil && syncState.LastWatermarkAt > 0 {
				prompt += fmt.Sprintf("\n## Incremental Watermark\nLast seen GitHub update watermark: `%s`.\n",
					time.Unix(syncState.LastWatermarkAt, 0).UTC().Format(time.RFC3339))
			}
		} else if mode == "local" {
			prompt += "\nIMPORTANT: This is a Local Sync. Do NOT query GitHub or run `gh` commands. Focus strictly on documentation/notes directories, global CLAUDE.md files, and local workspace repositories.\n"
		}
	}
	prompt = e.AppendRolePrompt(prompt, store.RoleDiscovery)
	writeLog("--- PROMPT ---\n%s\n--- END PROMPT ---", prompt)

	allowedTools := e.EffectiveAllowedTools(store.RoleDiscovery, "", nil)
	maxTurns := 40
	if mode == "github" {
		mcpCfg, _ := e.store.GetMCPConfig()
		allowedTools = store.MergeToolLists("mcp__kabanx__*", strings.Join(mcpCfg.EnabledToolWildcards(store.RoleDiscovery), ","))
		maxTurns = 12
	} else if mode == "custom" {
		maxTurns = 24
	}
	var addDirs []string
	if mode == "full" || mode == "local" {
		added := make(map[string]bool)
		for _, d := range append(append([]string{}, cfg.WorkspaceDirs...), cfg.DocsDirs...) {
			d = strings.TrimSpace(d)
			if d == "" {
				continue
			}
			if info, err := os.Stat(d); err == nil && info.IsDir() {
				abs, _ := filepath.Abs(d)
				if !added[abs] {
					addDirs = append(addDirs, abs)
					added[abs] = true
				}
			}
		}
	}

	aiCfg, _ := e.store.GetAIConfig()
	discProvID := aiCfg.DiscoverProvider
	if info, rErr := provider.ResolveWithPolicy(aiCfg.DiscoverProvider, aiCfg.WorkerProvider, aiCfg.DisabledProviderMap()); rErr == nil {
		discProvID = info.ID
	} else if discProvID == "" {
		discProvID = aiCfg.WorkerProvider
	}
	discModel := strings.TrimSpace(aiCfg.DiscoverModel)
	if discModel == "" && discProvID == strings.ToLower(strings.TrimSpace(aiCfg.WorkerProvider)) {
		discModel = aiCfg.WorkerModel
	}
	args := provider.BuildArgs(discProvID, provider.RunSpec{
		Prompt:       prompt,
		Model:        discModel,
		AllowedTools: allowedTools,
		MCPConfig:    cfgPath,
		MaxTurns:     maxTurns,
		AddDirs:      addDirs,
	})
	writeLog("Using AI provider=%s bin=%s", discProvID, claudePath)

	cmd := exec.CommandContext(ctx, claudePath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	if stdout.Len() > 0 {
		writeLog("--- STDOUT ---\n%s", stdout.String())
	}
	if stderr.Len() > 0 {
		writeLog("--- STDERR ---\n%s", stderr.String())
	}

	if runErr != nil {
		errMsg := lastNonEmptyLine(stderr.String())
		if errMsg == "" {
			errMsg = runErr.Error()
		}
		writeLog("Discovery exited with error: %s", errMsg)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "discover_error",
			"reason":   errMsg,
		})
		finish("Discovery failed", errMsg)
		return
	}

	summary := "Discovery completed"
	if res := provider.ExtractResultText(discProvID, stdout.String()); res != "" {
		if len(res) > 300 {
			res = res[:300] + "..."
		}
		summary = res
	}

	writeLog("Discovery finished: %s", summary)
	if len(ghErrs) > 0 {
		errMsg := strings.Join(ghErrs, "; ")
		writeLog("WARNING: discovery completed with %d GitHub query error(s): %s", len(ghErrs), errMsg)
		_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
			"decision": "github_sync_error",
			"reason":   errMsg,
		})
		finish(summary, errMsg)
		return
	}
	_ = e.store.LogEvent(nil, "triage_decision", map[string]any{
		"decision": "discover",
		"reason":   summary,
	})
	notify.Send("kabanx: Discovery Complete", "Finished scanning sources and populating the board.")
	finish("Discovery completed", "")
}

func extractTrackedURLs(tasks []store.Task) (direct, all map[string]bool) {
	direct = make(map[string]bool)
	all = make(map[string]bool)
	extract := func(dst map[string]bool, parts ...string) {
		for _, field := range strings.Fields(strings.Join(parts, " ")) {
			cleaned := strings.TrimRight(strings.TrimLeft(field, "(<["), ").,;:]>'\"")
			if strings.HasPrefix(cleaned, "https://github.com/") {
				dst[cleaned] = true
			}
		}
	}
	for _, t := range tasks {
		directParts := []string{t.Title, t.Body}
		if t.PRURL != nil {
			directParts = append(directParts, *t.PRURL)
		}
		extract(direct, directParts...)
		extract(all, directParts...)
		if t.Summary != nil {
			extract(all, *t.Summary)
		}
		if t.BlockedReason != nil {
			extract(all, *t.BlockedReason)
		}
	}
	return direct, all
}

func buildDiscoveryPrompt(
	cfg store.DiscoveryConfig,
	existingProjects []store.Project,
	discoveredRepos []DiscoveredRepo,
	existingTasks []store.Task,
	globalClaudeFiles []string,
	hasGH bool,
	ghUser ...string,
) string {
	login := ""
	if len(ghUser) > 0 {
		login = strings.TrimSpace(ghUser[0])
	}
	var b strings.Builder
	b.WriteString("You are the kabanx work discovery and prioritization agent.\n")
	b.WriteString("Your job is to discover ONLY actionable, incomplete work that actually belongs to the current user, deduplicate rigorously across ALL sources, and populate/prioritize the Kanban board using the mcp__kabanx__* tools.\n\n")

	if strings.TrimSpace(cfg.Prompt) != "" {
		b.WriteString("## User Instructions & Prioritization Rules\n")
		b.WriteString(strings.TrimSpace(cfg.Prompt))
		b.WriteString("\n\n")
	}

	b.WriteString("## Strict Ownership & Relevance Rules (DO NOT IGNORE)\n")
	b.WriteString("Be conservative: it is MUCH better to skip an ambiguous item than to flood the board with other people's work.\n")
	if login != "" {
		b.WriteString(fmt.Sprintf("- Authenticated GitHub user: `@%s`\n", login))
	}
	b.WriteString("- **GitHub PRs & Issues:** ONLY include an issue or PR if:\n")
	b.WriteString("  1. It is explicitly **assigned to the current user** (`--assignee @me`), OR\n")
	b.WriteString("  2. It was **authored by the current user** (`--author @me`) and is still unassigned/needs action, OR\n")
	b.WriteString("  3. The user has a **pending review request** (`--review-requested @me`) on a PR, OR\n")
	b.WriteString("  4. It belongs to a repo where the user is the **repo owner or primary maintainer** (see `is_primary_owner: true` in the repo list below, computed from git commit share, OR the GitHub repo owner matches the current user).\n")
	b.WriteString("  DO NOT pull general `--involves @me` items where someone else is assigned or owns the work.\n")
	b.WriteString("- **Local repos & notes:** Skip TODOs explicitly assigned to other people, historical notes, or brainstorms unless the user's prompt asks for them.\n\n")

	b.WriteString("## Completion Verification (CRITICAL)\n")
	b.WriteString("Before creating ANY card, verify the work is NOT already complete:\n")
	b.WriteString("- For GitHub issues/PRs: confirm it is still `open` and not already fixed/closed by a merged PR.\n")
	b.WriteString("- For local repo items / notes: check `git log -n 20 --oneline` or the relevant files in the local repo to make sure the change, parameter, fix, or PR hasn't already been committed, merged, or checked off (`[x]`, `done`, `resolved`, `completed`).\n")
	b.WriteString("- If a task appears already complete, skip it (or if it already exists on the board, note it in your summary).\n\n")

	b.WriteString("## Cross-Source Deduplication (CRITICAL)\n")
	b.WriteString("- The SAME task often appears in multiple places (e.g., an Obsidian note + a GitHub issue + a repo TODO + an existing board card).\n")
	b.WriteString("- Before calling `mcp__kabanx__kanban_create`, check BOTH the existing board tasks list below AND every task you have already created earlier in this run (call `mcp__kabanx__kanban_list` if unsure).\n")
	b.WriteString("- Combine duplicate references from different sources into a **single card** whose body cites all source links/paths (GitHub URL, note path, repo path).\n")
	b.WriteString("- Never create two cards with the same or near-identical title/topic across sources.\n\n")

	defaultStatus := cfg.DefaultStatus
	if defaultStatus != store.StatusReady && defaultStatus != store.StatusTriage {
		defaultStatus = store.StatusTriage
	}
	b.WriteString(fmt.Sprintf("## Default Status for Newly Created Cards\nUse status=%q unless a task clearly depends on another task (in which case set parent_id and status=\"todo\"), OR it is strictly waiting on another person/external team/PR review (in which case use status=\"waiting\").\nPriority scale: 1 = Urgent/Critical, 2 = High, 3 = Normal, 4 = Low.\n\n", defaultStatus))

	if len(globalClaudeFiles) > 0 {
		b.WriteString("## Global CLAUDE.md Files\nRead these first if you need context about the user's repos, notes, or workflow:\n")
		for _, f := range globalClaudeFiles {
			b.WriteString("- " + f + "\n")
		}
		b.WriteString("\n")
	}

	if len(cfg.DocsDirs) > 0 {
		b.WriteString("## Documentation / Notes Directories (e.g., Obsidian vaults, markdown docs)\nSearch these directories for open, unchecked, incomplete action items involving the user:\n")
		for _, d := range cfg.DocsDirs {
			b.WriteString("- " + d + "\n")
		}
		b.WriteString("\n")
	}

	if len(discoveredRepos) > 0 {
		raw, _ := json.MarshalIndent(discoveredRepos, "", "  ")
		b.WriteString("## Git Repositories Found in Configured Workspace Folders\n")
		b.WriteString("Note: `is_primary_owner` is computed by comparing the user's git commits (`user_commits`/`total_commits`, `user_share`) against all authors in the repo.\n")
		b.WriteString(string(raw))
		b.WriteString("\nOnly register an unregistered repo (`\"registered\": false`) if you actually find owned/assigned open work for it.\n\n")
	} else if len(cfg.WorkspaceDirs) > 0 {
		b.WriteString("## Configured Workspace Folders\n")
		for _, d := range cfg.WorkspaceDirs {
			b.WriteString("- " + d + "\n")
		}
		b.WriteString("\n")
	}

	if hasGH {
		b.WriteString("## GitHub Issues & PRs\n")
		b.WriteString("Use targeted `gh search` queries (do NOT use broad `--involves @me` or list all open PRs):\n")
		b.WriteString("- `gh search issues --assignee @me --state open --limit 50 --json repository,number,title,url,author,assignees,labels,updatedAt`\n")
		b.WriteString("- `gh search prs --review-requested @me --state open --limit 30 --json repository,number,title,url,author,assignees,updatedAt`\n")
		b.WriteString("- For each team from `gh api user/teams --jq '.[] | \"\\(.organization.login)/\\(.slug)\"'`: `gh search prs team-review-requested:<org>/<slug> --state open --limit 30 --json repository,number,title,url,author,assignees,updatedAt`\n")
		b.WriteString("- `gh search prs --author @me --state open --limit 100 --json repository,number,title,url,author,assignees,updatedAt` (skip `[Snyk]` PRs)\n")
		b.WriteString("For repos where `is_primary_owner: true` (or owned by the user on GitHub), you may also check unassigned open issues in that specific repo (`gh issue list -R owner/repo --state open --assignee ''`).\n")
		b.WriteString("Map each relevant issue/PR to its matching registered repo (register the local clone if found in the workspace list above).\n\n")
	} else if cfg.IncludeGitHub {
		b.WriteString("## GitHub Issues & PRs\nNote: `gh` CLI was not found on PATH. Skip GitHub scanning and note this in your final summary.\n\n")
	}

	if len(existingProjects) > 0 {
		raw, _ := json.Marshal(existingProjects)
		b.WriteString("## Currently Registered Projects\n" + string(raw) + "\n\n")
	}

	if len(existingTasks) > 0 {
		type compactTask struct {
			ID          string `json:"id"`
			ProjectSlug string `json:"project_slug"`
			Title       string `json:"title"`
			Status      string `json:"status"`
			Priority    int    `json:"priority"`
		}
		compact := make([]compactTask, 0, len(existingTasks))
		for _, t := range existingTasks {
			compact = append(compact, compactTask{
				ID: t.ID, ProjectSlug: t.ProjectSlug, Title: t.Title, Status: t.Status, Priority: t.Priority,
			})
		}
		raw, _ := json.Marshal(compact)
		b.WriteString("## Existing Board Tasks (DO NOT DUPLICATE; update priority if warranted)\n" + string(raw) + "\n\n")
	}

	b.WriteString("## Output\n")
	b.WriteString("1. Register any needed repos via `mcp__kabanx__kanban_project_create`.\n")
	b.WriteString("2. Deduplicate everything across GitHub, notes, repos, and existing cards before creating anything.\n")
	b.WriteString("3. Create non-duplicate, verified-incomplete, user-owned tasks via `mcp__kabanx__kanban_create` with clear titles, concise bodies citing ALL source links (GitHub URL / note file path / author), and appropriate priorities.\n")
	b.WriteString("4. Update priority/status of existing tasks via `mcp__kabanx__kanban_update` if the user's instructions call for it.\n")
	b.WriteString("5. Finish with a concise plain-text summary of: repos added, tasks created (with priority), existing tasks reprioritized, duplicates merged, and completed/non-owned items skipped.\n")
	return b.String()
}

func buildCustomSyncPrompt(
	cfg store.DiscoveryConfig,
	item store.CustomSyncItem,
	existingProjects []store.Project,
	existingTasks []store.Task,
) string {
	defaultStatus := cfg.DefaultStatus
	if defaultStatus != store.StatusReady && defaultStatus != store.StatusTriage {
		defaultStatus = store.StatusTriage
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("You are the kabanx custom sync agent running scheduled sync: %q.\n", item.Name))
	b.WriteString("Follow the user's sync instructions below using your available MCP tools and `mcp__kabanx__*` tools.\n")
	b.WriteString(fmt.Sprintf("Default status for newly created cards: %q (priority scale: 1 = Urgent/Critical, 2 = High, 3 = Normal, 4 = Low).\n", defaultStatus))
	b.WriteString("Always check existing board tasks before calling `mcp__kabanx__kanban_create` so you never create duplicates.\n\n")

	b.WriteString("## Custom Sync Instructions\n")
	b.WriteString(strings.TrimSpace(item.Prompt))
	b.WriteString("\n\n")

	if len(existingProjects) > 0 {
		raw, _ := json.Marshal(existingProjects)
		b.WriteString("## Currently Registered Projects\n" + string(raw) + "\n\n")
	}

	if len(existingTasks) > 0 {
		type compactTask struct {
			ID          string `json:"id"`
			ProjectSlug string `json:"project_slug"`
			Title       string `json:"title"`
			Status      string `json:"status"`
			Priority    int    `json:"priority"`
		}
		compact := make([]compactTask, 0, len(existingTasks))
		for _, t := range existingTasks {
			compact = append(compact, compactTask{
				ID: t.ID, ProjectSlug: t.ProjectSlug, Title: t.Title, Status: t.Status, Priority: t.Priority,
			})
		}
		raw, _ := json.Marshal(compact)
		b.WriteString("## Existing Board Tasks (DO NOT DUPLICATE)\n" + string(raw) + "\n\n")
	}

	b.WriteString("## Output\n")
	b.WriteString("Finish with a concise plain-text summary of what was checked, tasks created or updated, and any items skipped.\n")
	return b.String()
}
