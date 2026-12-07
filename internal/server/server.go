// Package server exposes the history DB as four read-only MCP tools.
package server

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/woutersf/claude-history-mcp/internal/search"
)

type searchIn struct {
	Query   string `json:"query" jsonschema:"words to look for, e.g. 'drupal gitlab credit token'. Plain words, matched with AND then OR fallback."`
	Project string `json:"project,omitempty" jsonschema:"optional substring of the project working directory, e.g. 'drupal-maintainer'. Omit to search all projects."`
	Since   string `json:"since,omitempty" jsonschema:"optional ISO date, only hits on or after it, e.g. 2026-11-01"`
	Until   string `json:"until,omitempty" jsonschema:"optional ISO date, only hits on or before it"`
	Kind    string `json:"kind,omitempty" jsonschema:"optional: text, tool_use, tool_result or thinking"`
	Role    string `json:"role,omitempty" jsonschema:"optional: user or assistant"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max hits, default 10"`
	Raw     bool   `json:"raw,omitempty" jsonschema:"pass query to FTS5 as is (NEAR, prefix*, quotes). Default false."`
}

type listIn struct {
	Project string `json:"project,omitempty" jsonschema:"optional substring of the project working directory"`
	Since   string `json:"since,omitempty" jsonschema:"optional ISO date: sessions that ended on or after it"`
	Until   string `json:"until,omitempty" jsonschema:"optional ISO date: sessions that started on or before it"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max sessions, default 20"`
}

type readIn struct {
	Session  string `json:"session_id" jsonschema:"session id from a search hit or sessions_list"`
	Turn     int    `json:"turn" jsonschema:"turn number from a search hit"`
	Thread   string `json:"thread,omitempty" jsonschema:"thread from a search hit, 'main' unless the hit was in a subagent"`
	Before   int    `json:"before,omitempty" jsonschema:"turns before the hit, default 3"`
	After    int    `json:"after,omitempty" jsonschema:"turns after the hit, default 3"`
	MaxChars int    `json:"max_chars,omitempty" jsonschema:"cut each turn at this many characters, default 3000"`
}

type queryIn struct {
	SQL string `json:"sql" jsonschema:"a single read-only SELECT. Tables: sessions(id,project,branch,started,ended,turns,first_prompt), turns(id,session_id,thread,seq,uuid,blk,ts,role,kind,human,branch,text), turns_fts(text) FTS5 on turns.id."`
}

// New builds the MCP server. ro must be a read-only connection.
func New(ro *sql.DB, version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "claude-history", Version: version}, nil)

	mcp.AddTool(s, &mcp.Tool{
		Name: "sessions_search",
		Description: "Full text search over the raw, word for word log of all past Claude Code sessions (every project). " +
			"Use this BEFORE guessing about past work, decisions, errors, commands, names or earlier instructions. " +
			"Returns snippets with session id and turn number; follow up with sessions_read for full context.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in searchIn) (*mcp.CallToolResult, any, error) {
		hits, err := search.Search(ro, in.Query, search.Filter{Project: in.Project, Since: in.Since, Until: in.Until, Kind: in.Kind, Role: in.Role}, in.Limit, in.Raw)
		if err != nil {
			return nil, nil, err
		}
		if len(hits) == 0 {
			return text("no hits. Try fewer or different words, drop filters, or search kind=tool_result for commands and errors."), nil, nil
		}
		var b strings.Builder
		for i, h := range hits {
			fmt.Fprintf(&b, "%d. %s  %s/%s  session=%s turn=%d thread=%s  branch=%s\n   %s\n",
				i+1, short(h.TS), h.Role, h.Kind, h.Session, h.Seq, h.Thread, h.Branch, oneLine(h.Snippet))
			fmt.Fprintf(&b, "   project=%s\n", h.Project)
		}
		return text(b.String()), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "sessions_list",
		Description: "List past Claude Code sessions, newest first, with project, branch, dates, turn count and the first prompt. Good for 'what did I do yesterday / last week in project X'.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, any, error) {
		rows, err := search.List(ro, in.Project, in.Since, in.Until, in.Limit)
		if err != nil {
			return nil, nil, err
		}
		if len(rows) == 0 {
			return text("no sessions"), nil, nil
		}
		var b strings.Builder
		for _, r := range rows {
			fmt.Fprintf(&b, "%s  %s .. %s  turns=%d  branch=%s\n   project=%s\n   first prompt: %s\n",
				r.ID, short(r.Started), short(r.Ended), r.Turns, r.Branch, r.Project, oneLine(r.FirstPrompt))
		}
		return text(b.String()), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "sessions_read",
		Description: "Read the exact turns around a turn number in one session. Use after sessions_search to get the full context of a hit.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in readIn) (*mcp.CallToolResult, any, error) {
		before, after, max := def(in.Before, 3), def(in.After, 3), def(in.MaxChars, 3000)
		turns, err := search.Read(ro, in.Session, in.Thread, in.Turn, before, after, max)
		if err != nil {
			return nil, nil, err
		}
		if len(turns) == 0 {
			return text("no such turns"), nil, nil
		}
		var b strings.Builder
		for _, t := range turns {
			mark := " "
			if t.Seq == in.Turn {
				mark = ">"
			}
			fmt.Fprintf(&b, "%s turn %d  %s  %s/%s\n%s\n\n", mark, t.Seq, short(t.TS), t.Role, t.Kind, t.Text)
		}
		return text(b.String()), nil, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "sessions_query",
		Description: "Run one read-only SQL SELECT on the history database for counts, date ranges, per project stats or custom filters. Max 200 rows.",
	}, func(_ context.Context, _ *mcp.CallToolRequest, in queryIn) (*mcp.CallToolResult, any, error) {
		cols, rows, err := search.Query(ro, in.SQL, 200, 400)
		if err != nil {
			return nil, nil, err
		}
		var b strings.Builder
		b.WriteString(strings.Join(cols, " | ") + "\n")
		for _, r := range rows {
			b.WriteString(strings.ReplaceAll(strings.Join(r, " | "), "\n", " ") + "\n")
		}
		return text(b.String()), nil, nil
	})
	return s
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

func def(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}

func short(ts string) string {
	if len(ts) >= 16 {
		return ts[:16]
	}
	return ts
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
