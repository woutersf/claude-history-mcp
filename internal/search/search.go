// Package search holds the read side: FTS search, session list, turn reader, read-only SQL.
package search

import (
	"database/sql"
	"fmt"
	"regexp"
	"strings"
)

type Hit struct {
	Session string
	Thread  string
	Seq     int
	TS      string
	Role    string
	Kind    string
	Project string
	Branch  string
	Snippet string
}

type Filter struct {
	Project string // substring of the working directory
	Since   string // ISO date or timestamp, inclusive
	Until   string
	Kind    string // text | tool_use | tool_result | thinking
	Role    string // user | assistant
}

var tokenRe = regexp.MustCompile(`[\p{L}\p{N}_]+`)

// ftsQuery turns free text into a safe FTS5 query. joiner is " " (AND) or " OR ".
func ftsQuery(q string, joiner string) string {
	toks := tokenRe.FindAllString(q, -1)
	var parts []string
	seen := map[string]bool{}
	for _, t := range toks {
		lt := strings.ToLower(t)
		if seen[lt] || len(lt) < 2 || stop[lt] {
			continue
		}
		seen[lt] = true
		parts = append(parts, `"`+lt+`"`)
	}
	return strings.Join(parts, joiner)
}

var stop = map[string]bool{
	"the": true, "and": true, "for": true, "was": true, "how": true, "did": true, "what": true,
	"why": true, "when": true, "with": true, "that": true, "this": true, "from": true, "have": true,
	"are": true, "you": true, "can": true, "has": true, "had": true, "which": true, "where": true,
}

// Search runs an AND query first and falls back to OR when that finds too little.
// raw=true passes q to FTS5 untouched (advanced syntax: NEAR, prefix*, column filters).
func Search(db *sql.DB, q string, f Filter, limit int, raw bool) ([]Hit, error) {
	if limit <= 0 {
		limit = 10
	}
	if raw {
		return run(db, q, f, limit)
	}
	and := ftsQuery(q, " ")
	if and == "" {
		return nil, fmt.Errorf("query has no searchable words")
	}
	hits, err := run(db, and, f, limit)
	if err != nil || len(hits) >= limit/2 || !strings.Contains(and, " ") {
		return hits, err
	}
	more, err := run(db, ftsQuery(q, " OR "), f, limit)
	if err != nil {
		return hits, nil
	}
	seen := map[string]bool{}
	for _, h := range hits {
		seen[key(h)] = true
	}
	for _, h := range more {
		if len(hits) >= limit {
			break
		}
		if !seen[key(h)] {
			hits = append(hits, h)
		}
	}
	return hits, nil
}

func key(h Hit) string { return fmt.Sprintf("%s/%s/%d", h.Session, h.Thread, h.Seq) }

const perSession = 3

func run(db *sql.DB, match string, f Filter, limit int) ([]Hit, error) {
	where := []string{"turns_fts MATCH ?"}
	args := []any{match}
	if f.Project != "" {
		where = append(where, "s.project LIKE ?")
		args = append(args, "%"+f.Project+"%")
	}
	if f.Since != "" {
		where = append(where, "t.ts >= ?")
		args = append(args, f.Since)
	}
	if f.Until != "" {
		where = append(where, "t.ts <= ?")
		args = append(args, f.Until)
	}
	if f.Kind != "" {
		where = append(where, "t.kind = ?")
		args = append(args, f.Kind)
	}
	if f.Role != "" {
		where = append(where, "t.role = ?")
		args = append(args, f.Role)
	}
	args = append(args, limit*4)
	rows, err := db.Query(`
		SELECT t.session_id, t.thread, t.seq, COALESCE(t.ts,''), t.role, t.kind,
		       COALESCE(s.project,''), COALESCE(t.branch,''),
		       snippet(turns_fts, 0, '[', ']', ' ... ', 28)
		FROM turns_fts
		JOIN turns t ON t.id = turns_fts.rowid
		LEFT JOIN sessions s ON s.id = t.session_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY bm25(turns_fts) LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	per := map[string]int{}
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Session, &h.Thread, &h.Seq, &h.TS, &h.Role, &h.Kind, &h.Project, &h.Branch, &h.Snippet); err != nil {
			return nil, err
		}
		if per[h.Session] >= perSession {
			continue
		}
		per[h.Session]++
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

type SessionRow struct {
	ID, Project, Branch, Started, Ended, FirstPrompt string
	Turns                                            int
}

// List returns sessions, newest first.
func List(db *sql.DB, project, since, until string, limit int) ([]SessionRow, error) {
	if limit <= 0 {
		limit = 20
	}
	where := []string{"1=1"}
	var args []any
	if project != "" {
		where = append(where, "project LIKE ?")
		args = append(args, "%"+project+"%")
	}
	if since != "" {
		where = append(where, "ended >= ?")
		args = append(args, since)
	}
	if until != "" {
		where = append(where, "started <= ?")
		args = append(args, until)
	}
	args = append(args, limit)
	rows, err := db.Query(`SELECT id, COALESCE(project,''), COALESCE(branch,''), COALESCE(started,''), COALESCE(ended,''), turns, COALESCE(first_prompt,'')
		FROM sessions WHERE `+strings.Join(where, " AND ")+` ORDER BY ended DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRow
	for rows.Next() {
		var s SessionRow
		if err := rows.Scan(&s.ID, &s.Project, &s.Branch, &s.Started, &s.Ended, &s.Turns, &s.FirstPrompt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

type Turn struct {
	Seq        int
	TS, Role   string
	Kind, Text string
}

// Read returns turns around seq in one thread of one session.
func Read(db *sql.DB, session, thread string, seq, before, after, maxChars int) ([]Turn, error) {
	if thread == "" {
		thread = "main"
	}
	rows, err := db.Query(`SELECT seq, COALESCE(ts,''), role, kind, text FROM turns
		WHERE session_id=? AND thread=? AND seq BETWEEN ? AND ? ORDER BY seq`,
		session, thread, seq-before, seq+after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Turn
	for rows.Next() {
		var t Turn
		if err := rows.Scan(&t.Seq, &t.TS, &t.Role, &t.Kind, &t.Text); err != nil {
			return nil, err
		}
		if maxChars > 0 && len(t.Text) > maxChars {
			t.Text = t.Text[:maxChars] + " ...[cut]"
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Query runs a read-only SQL statement. The connection must come from store.OpenRO.
func Query(db *sql.DB, q string, maxRows, maxCell int) ([]string, [][]string, error) {
	first := strings.ToLower(strings.TrimSpace(q))
	if !strings.HasPrefix(first, "select") && !strings.HasPrefix(first, "with") && !strings.HasPrefix(first, "pragma table_info") {
		return nil, nil, fmt.Errorf("only SELECT statements are allowed")
	}
	rows, err := db.Query(q)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out [][]string
	for rows.Next() && len(out) < maxRows {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, err
		}
		r := make([]string, len(cols))
		for i, v := range vals {
			s := fmt.Sprint(v)
			if b, ok := v.([]byte); ok {
				s = string(b)
			}
			if v == nil {
				s = ""
			}
			if len(s) > maxCell {
				s = s[:maxCell] + "..."
			}
			r[i] = s
		}
		out = append(out, r)
	}
	return cols, out, rows.Err()
}
