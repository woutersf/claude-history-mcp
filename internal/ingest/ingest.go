// Package ingest turns Claude Code JSONL transcripts into rows in the history DB.
// It is incremental: each file keeps a byte offset, so a sync only reads new lines.
package ingest

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Include selects which content goes into the index.
type Include struct {
	Text      bool // user and assistant text blocks
	Tools     bool // tool calls and (truncated) tool results
	Subagents bool // sidechain transcripts of Agent runs
	Thinking  bool // reasoning blocks
}

// ParseInclude parses "text,tools,subagents,thinking" or "all".
func ParseInclude(s string) Include {
	var inc Include
	for _, p := range strings.Split(strings.ToLower(s), ",") {
		switch strings.TrimSpace(p) {
		case "text":
			inc.Text = true
		case "tools":
			inc.Tools = true
		case "subagents":
			inc.Subagents = true
		case "thinking":
			inc.Thinking = true
		case "all":
			inc = Include{true, true, true, true}
		}
	}
	return inc
}

func (i Include) String() string {
	var p []string
	if i.Text {
		p = append(p, "text")
	}
	if i.Tools {
		p = append(p, "tools")
	}
	if i.Subagents {
		p = append(p, "subagents")
	}
	if i.Thinking {
		p = append(p, "thinking")
	}
	return strings.Join(p, ",")
}

// Options control a sync run.
type Options struct {
	Include   Include
	MaxResult int // max runes kept per tool result (default 2000)
	MaxUse    int // max runes kept per tool call (default 800)
	MaxText   int // max runes kept per text block (default 30000)
	SinceDays int // only files modified in the last N days (0 = all)
}

func (o *Options) defaults() {
	if o.MaxResult == 0 {
		o.MaxResult = 2000
	}
	if o.MaxUse == 0 {
		o.MaxUse = 800
	}
	if o.MaxText == 0 {
		o.MaxText = 30000
	}
}

// Stats summarises a sync run.
type Stats struct {
	Files, Rows int
}

type rec struct {
	Type   string `json:"type"`
	UUID   string `json:"uuid"`
	TS     string `json:"timestamp"`
	Cwd    string `json:"cwd"`
	Branch string `json:"gitBranch"`
	IsMeta bool   `json:"isMeta"`
	Origin *struct {
		Kind string `json:"kind"`
	} `json:"origin"`
	Message *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type block struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	Name     string          `json:"name"`
	Input    json.RawMessage `json:"input"`
	Content  json.RawMessage `json:"content"`
}

var (
	pUser = []byte(`"type":"user"`)
	pAsst = []byte(`"type":"assistant"`)
)

// SyncAll walks the projects dir and syncs every transcript that changed.
func SyncAll(db *sql.DB, root string, o Options) (Stats, error) {
	o.defaults()
	var st Stats
	var cutoff time.Time
	if o.SinceDays > 0 {
		cutoff = time.Now().AddDate(0, 0, -o.SinceDays)
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "tool-results", "memory":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		if filepath.Base(filepath.Dir(p)) == "subagents" && !o.Include.Subagents {
			return nil
		}
		info, err := d.Info()
		if err != nil || (!cutoff.IsZero() && info.ModTime().Before(cutoff)) {
			return nil
		}
		n, ferr := syncFile(db, p, info.Size(), o)
		if ferr != nil {
			fmt.Fprintf(os.Stderr, "claude-history: %s: %v\n", p, ferr)
			return nil
		}
		if n >= 0 {
			st.Files++
			st.Rows += n
		}
		return nil
	})
	return st, err
}

// SyncFile syncs one transcript (plus its subagent files when enabled).
func SyncFile(db *sql.DB, path string, o Options) (Stats, error) {
	o.defaults()
	var st Stats
	paths := []string{path}
	if o.Include.Subagents {
		sub, _ := filepath.Glob(filepath.Join(strings.TrimSuffix(path, ".jsonl"), "subagents", "*.jsonl"))
		paths = append(paths, sub...)
	}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		n, err := syncFile(db, p, info.Size(), o)
		if err != nil {
			return st, err
		}
		if n >= 0 {
			st.Files++
			st.Rows += n
		}
	}
	return st, nil
}

// sessionAndThread derives ids from the file layout.
func sessionAndThread(path string) (session, thread string) {
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	dir := filepath.Dir(path)
	if filepath.Base(dir) == "subagents" {
		return filepath.Base(filepath.Dir(dir)), strings.TrimPrefix(base, "agent-")
	}
	return base, "main"
}

// syncFile returns the number of rows added, or -1 when the file was unchanged.
func syncFile(db *sql.DB, path string, size int64, o Options) (int, error) {
	var off, seq int64
	err := db.QueryRow(`SELECT offset, seq FROM files WHERE path=?`, path).Scan(&off, &seq)
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	if off == size {
		return -1, nil
	}
	if off > size { // rewritten or truncated: re-read, uuid dedupe protects us
		off = 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return 0, err
	}
	session, thread := sessionAndThread(path)

	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	ins, err := tx.Prepare(`INSERT OR IGNORE INTO turns(session_id,thread,seq,uuid,blk,ts,role,kind,human,branch,text) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return 0, err
	}
	defer ins.Close()
	fts, err := tx.Prepare(`INSERT INTO turns_fts(rowid,text) VALUES(?,?)`)
	if err != nil {
		return 0, err
	}
	defer fts.Close()

	var project, branch, first, minTS, maxTS string
	added := 0
	rd := bufio.NewReaderSize(f, 1<<20)
	consumed := off
	for {
		line, rerr := rd.ReadBytes('\n')
		if rerr != nil && len(line) > 0 && line[len(line)-1] != '\n' {
			break // partial last line, pick it up on the next sync
		}
		if len(line) > 0 {
			consumed += int64(len(line))
			if bytes.Contains(line, pUser) || bytes.Contains(line, pAsst) {
				var r rec
				if json.Unmarshal(line, &r) == nil && (r.Type == "user" || r.Type == "assistant") && r.Message != nil {
					if project == "" {
						project = r.Cwd
					}
					if r.Branch != "" {
						branch = r.Branch
					}
					if r.TS != "" {
						if minTS == "" || r.TS < minTS {
							minTS = r.TS
						}
						if r.TS > maxTS {
							maxTS = r.TS
						}
					}
					for _, row := range rows(&r, o) {
						seq++
						res, e := ins.Exec(session, thread, seq, r.UUID, row.blk, r.TS, r.Type, row.kind, b2i(row.human), r.Branch, row.text)
						if e != nil {
							return 0, e
						}
						if n, _ := res.RowsAffected(); n == 1 {
							id, _ := res.LastInsertId()
							if _, e := fts.Exec(id, row.text); e != nil {
								return 0, e
							}
							added++
							if row.human && first == "" {
								first = clip(row.text, 200)
							}
						}
					}
				}
			}
		}
		if rerr != nil {
			break
		}
	}
	if thread == "main" && (project != "" || added > 0) {
		_, err = tx.Exec(`INSERT INTO sessions(id,project,branch,started,ended,turns,first_prompt) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET
			  project=COALESCE(NULLIF(sessions.project,''),excluded.project),
			  branch=COALESCE(NULLIF(excluded.branch,''),sessions.branch),
			  started=CASE WHEN sessions.started='' OR excluded.started<sessions.started THEN excluded.started ELSE sessions.started END,
			  ended=CASE WHEN excluded.ended>sessions.ended THEN excluded.ended ELSE sessions.ended END,
			  turns=sessions.turns+excluded.turns,
			  first_prompt=COALESCE(NULLIF(sessions.first_prompt,''),excluded.first_prompt)`,
			session, project, branch, minTS, maxTS, added, first)
		if err != nil {
			return 0, err
		}
	} else if thread != "main" && added > 0 {
		// subagent rows: make sure a session row exists so joins work
		_, err = tx.Exec(`INSERT OR IGNORE INTO sessions(id,project,branch,started,ended,turns,first_prompt) VALUES(?,?,?,?,?,0,'')`,
			session, project, branch, minTS, maxTS)
		if err != nil {
			return 0, err
		}
	}
	if _, err = tx.Exec(`INSERT INTO files(path,offset,seq) VALUES(?,?,?) ON CONFLICT(path) DO UPDATE SET offset=excluded.offset, seq=excluded.seq`, path, consumed, seq); err != nil {
		return 0, err
	}
	return added, tx.Commit()
}

type row struct {
	blk   int
	kind  string
	text  string
	human bool
}

func rows(r *rec, o Options) []row {
	var out []row
	raw := bytes.TrimSpace(r.Message.Content)
	if len(raw) == 0 {
		return nil
	}
	human := r.Type == "user" && !r.IsMeta && (r.Origin == nil || r.Origin.Kind == "human")
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil && o.Include.Text && strings.TrimSpace(s) != "" {
			out = append(out, row{0, "text", clip(s, o.MaxText), human})
		}
		return out
	}
	var bl []block
	if json.Unmarshal(raw, &bl) != nil {
		return nil
	}
	for i, b := range bl {
		switch b.Type {
		case "text":
			if o.Include.Text && strings.TrimSpace(b.Text) != "" {
				out = append(out, row{i, "text", clip(b.Text, o.MaxText), human})
			}
		case "thinking":
			if o.Include.Thinking && strings.TrimSpace(b.Thinking) != "" {
				out = append(out, row{i, "thinking", clip(b.Thinking, o.MaxText), false})
			}
		case "tool_use":
			if o.Include.Tools {
				out = append(out, row{i, "tool_use", clip(summariseUse(b), o.MaxUse), false})
			}
		case "tool_result":
			if o.Include.Tools {
				if t := resultText(b.Content); strings.TrimSpace(t) != "" {
					out = append(out, row{i, "tool_result", clip(t, o.MaxResult), false})
				}
			}
		}
	}
	return out
}

func summariseUse(b block) string {
	var in map[string]any
	_ = json.Unmarshal(b.Input, &in)
	pick := func(keys ...string) string {
		var parts []string
		for _, k := range keys {
			if v, ok := in[k].(string); ok && v != "" {
				parts = append(parts, v)
			}
		}
		return strings.Join(parts, " | ")
	}
	var detail string
	switch b.Name {
	case "Bash":
		detail = pick("description", "command")
	case "Read", "Write", "Edit", "NotebookEdit":
		detail = pick("file_path", "notebook_path")
	case "Grep", "Glob":
		detail = pick("pattern", "path")
	case "WebFetch", "WebSearch":
		detail = pick("url", "query")
	case "Agent", "Task":
		detail = pick("description", "prompt")
	default:
		detail = string(b.Input)
	}
	return b.Name + ": " + detail
}

func resultText(c json.RawMessage) string {
	c = bytes.TrimSpace(c)
	if len(c) == 0 {
		return ""
	}
	if c[0] == '"' {
		var s string
		_ = json.Unmarshal(c, &s)
		return s
	}
	var bl []block
	if json.Unmarshal(c, &bl) != nil {
		return ""
	}
	var sb strings.Builder
	for _, b := range bl {
		if b.Type == "text" {
			sb.WriteString(b.Text)
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func clip(s string, n int) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
