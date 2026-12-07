// claude-history indexes Claude Code transcripts into SQLite FTS5 and serves them over MCP.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/woutersf/claude-history-mcp/internal/bench"
	"github.com/woutersf/claude-history-mcp/internal/ingest"
	"github.com/woutersf/claude-history-mcp/internal/server"
	"github.com/woutersf/claude-history-mcp/internal/spool"
	"github.com/woutersf/claude-history-mcp/internal/store"
)

var version = "dev"

// defaultInclude is the scope chosen by the benchmark, see README.
const defaultInclude = "text,tools,subagents"

const usage = `claude-history <command>

  serve      run the MCP server on stdio (add with: claude mcp add history --scope user -- claude-history serve)
  sync       index new transcript lines now   [--include text,tools,subagents,thinking] [--since-days N]
  enqueue    hook entry point: reads hook JSON on stdin, queues it, starts a detached worker
  drain      worker: processes the queue
  bench      compare index scopes             --questions file.json [--since-days 90] [--k 5]
  stats      row counts and DB size
  version
`

func opts(fs *flag.FlagSet, args []string) (ingest.Options, string) {
	inc := fs.String("include", "", "content to index (default: stored scope, else "+defaultInclude+")")
	since := fs.Int("since-days", 0, "only files modified in the last N days")
	db := fs.String("db", store.DefaultDB(), "database path")
	_ = fs.Parse(args)
	return ingest.Options{Include: ingest.ParseInclude(*inc), SinceDays: *since}, *db
}

// resolveInclude picks flag > env > stored meta > default, and stores the choice.
func resolveInclude(o ingest.Options, explicit string, dbPath string) ingest.Options {
	db, err := store.Open(dbPath)
	if err != nil {
		return o
	}
	defer db.Close()
	s := explicit
	if s == "" {
		s = os.Getenv("CLAUDE_HISTORY_INCLUDE")
	}
	if s == "" {
		s = store.GetMeta(db, "include")
	}
	if s == "" {
		s = defaultInclude
	}
	o.Include = ingest.ParseInclude(s)
	_ = store.SetMeta(db, "include", o.Include.String())
	return o
}

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "version":
		fmt.Println(version)

	case "enqueue":
		self, err := exec.LookPath(os.Args[0])
		if err != nil {
			self, _ = os.Executable()
		}
		spool.Enqueue(os.Stdin, self)

	case "drain":
		fs := flag.NewFlagSet("drain", flag.ExitOnError)
		o, dbp := opts(fs, args)
		o = resolveInclude(o, fs.Lookup("include").Value.String(), dbp)
		if err := spool.Drain(dbp, o); err != nil {
			fatal(err)
		}

	case "sync":
		fs := flag.NewFlagSet("sync", flag.ExitOnError)
		o, dbp := opts(fs, args)
		o = resolveInclude(o, fs.Lookup("include").Value.String(), dbp)
		db, err := store.Open(dbp)
		if err != nil {
			fatal(err)
		}
		defer db.Close()
		st, err := ingest.SyncAll(db, store.ProjectsDir(), o)
		if err != nil {
			fatal(err)
		}
		fmt.Printf("synced %d files, %d new rows (scope: %s)\n", st.Files, st.Rows, o.Include)

	case "stats":
		fs := flag.NewFlagSet("stats", flag.ExitOnError)
		_, dbp := opts(fs, args)
		db, err := store.OpenRO(dbp)
		if err != nil {
			fatal(err)
		}
		var sessions, turns int
		_ = db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&sessions)
		_ = db.QueryRow(`SELECT count(*) FROM turns`).Scan(&turns)
		fi, _ := os.Stat(dbp)
		fmt.Printf("db: %s (%.1f MB)\nscope: %s\nsessions: %d\nrows: %d\n", dbp, float64(fi.Size())/1e6, store.GetMeta(db, "include"), sessions, turns)

	case "bench":
		fs := flag.NewFlagSet("bench", flag.ExitOnError)
		qf := fs.String("questions", "", "questions JSON file")
		since := fs.Int("since-days", 90, "only files modified in the last N days")
		k := fs.Int("k", 5, "hits considered")
		projects := fs.String("projects", store.ProjectsDir(), "transcripts dir")
		_ = fs.Parse(args)
		if *qf == "" {
			fatal(fmt.Errorf("--questions is required"))
		}
		if err := bench.Run(*qf, *projects, *since, *k); err != nil {
			fatal(err)
		}

	case "serve":
		serve()

	default:
		fmt.Print(usage)
		os.Exit(2)
	}
}

func serve() {
	dbp := store.DefaultDB()
	o := resolveInclude(ingest.Options{}, "", dbp)

	// Safety net: catch up in the background so a fresh machine or a missed hook still works.
	go func() {
		db, err := store.Open(dbp)
		if err != nil {
			return
		}
		defer db.Close()
		_, _ = ingest.SyncAll(db, store.ProjectsDir(), o)
	}()

	ro, err := store.OpenRO(dbp)
	if err != nil {
		fatal(err)
	}
	defer ro.Close()
	srv := server.New(ro, version)
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "claude-history:", err)
	os.Exit(1)
}
