package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"text/tabwriter"

	"kabanx/internal/paths"
	"kabanx/internal/store"
)

func runCLIList(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	dbFlag := fs.String("db", "", "Path to SQLite database")
	projectFlag := fs.String("project", "", "Filter by project slug")
	statusFlag := fs.String("status", "", "Filter by task status")
	_ = fs.Parse(args)

	dbPath := paths.DBPath(*dbFlag)
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx list: open db %s: %v\n", dbPath, err)
		os.Exit(1)
	}
	defer st.Close()

	tasks, err := st.ListTasks(*projectFlag, *statusFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx list: %v\n", err)
		os.Exit(1)
	}
	if len(tasks) == 0 {
		fmt.Println("No matching tasks.")
		return
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPROJECT\tSTATUS\tPRIO\tTITLE")
	for _, t := range tasks {
		fmt.Fprintf(tw, "%s\t%s\t%s\tP%d\t%s\n", t.ID, t.ProjectSlug, t.Status, t.Priority, t.Title)
	}
	_ = tw.Flush()
}

func runCLIAdd(args []string) {
	fs := flag.NewFlagSet("add", flag.ExitOnError)
	dbFlag := fs.String("db", "", "Path to SQLite database")
	projectFlag := fs.String("project", "", "Target project slug (required)")
	titleFlag := fs.String("title", "", "Task title (required)")
	bodyFlag := fs.String("body", "", "Task description")
	statusFlag := fs.String("status", store.StatusReady, "Initial status (triage, todo, ready)")
	priorityFlag := fs.Int("priority", 2, "Priority 1 (critical) to 4 (low)")
	parentFlag := fs.String("parent", "", "Optional parent task ID")
	_ = fs.Parse(args)

	if *projectFlag == "" || *titleFlag == "" {
		fmt.Fprintln(os.Stderr, "usage: kabanx add --project <slug> --title <title> [--body <text>] [--status ready] [--priority 2]")
		os.Exit(2)
	}

	dbPath := paths.DBPath(*dbFlag)
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx add: open db %s: %v\n", dbPath, err)
		os.Exit(1)
	}
	defer st.Close()

	var parentID *string
	if *parentFlag != "" {
		parentID = parentFlag
	}
	t, err := st.CreateTask(store.CreateTaskInput{
		ProjectSlug: *projectFlag,
		Title:       *titleFlag,
		Body:        *bodyFlag,
		Status:      *statusFlag,
		Priority:    *priorityFlag,
		ParentID:    parentID,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx add: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Created %s (%s, %s, P%d): %s\n", t.ID, t.ProjectSlug, t.Status, t.Priority, t.Title)
}

func runCLIStatus(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dbFlag := fs.String("db", "", "Path to SQLite database")
	_ = fs.Parse(args)

	dbPath := paths.DBPath(*dbFlag)
	st, err := store.Open(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx status: open db %s: %v\n", dbPath, err)
		os.Exit(1)
	}
	defer st.Close()

	tasks, err := st.ListTasks("", "")
	if err != nil {
		fmt.Fprintf(os.Stderr, "kabanx status: %v\n", err)
		os.Exit(1)
	}
	counts := make(map[string]int)
	for _, t := range tasks {
		counts[t.Status]++
	}
	statuses := []string{
		store.StatusTriage,
		store.StatusTodo,
		store.StatusReady,
		store.StatusRunning,
		store.StatusBlocked,
		store.StatusWaiting,
		store.StatusReview,
		store.StatusFailed,
		store.StatusDone,
		store.StatusIgnored,
	}
	fmt.Printf("DB: %s (%d total tasks)\n", dbPath, len(tasks))
	for _, s := range statuses {
		if counts[s] > 0 || s == store.StatusReady || s == store.StatusRunning || s == store.StatusBlocked || s == store.StatusReview {
			fmt.Printf("  %-10s %d\n", s, counts[s])
		}
	}
	// Print any unexpected statuses deterministically if present.
	known := make(map[string]bool, len(statuses))
	for _, s := range statuses {
		known[s] = true
	}
	var extras []string
	for s := range counts {
		if !known[s] {
			extras = append(extras, s)
		}
	}
	sort.Strings(extras)
	for _, s := range extras {
		fmt.Printf("  %-10s %d\n", s, counts[s])
	}
}
