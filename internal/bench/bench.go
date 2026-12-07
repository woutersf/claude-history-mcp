// Package bench compares index scopes on a set of recall questions.
// Each question names the session (and optionally the uuid) that holds the answer.
package bench

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/woutersf/claude-history-mcp/internal/ingest"
	"github.com/woutersf/claude-history-mcp/internal/search"
	"github.com/woutersf/claude-history-mcp/internal/store"
)

type Question struct {
	Q       string `json:"q"`
	Session string `json:"session_id"`
	Kind    string `json:"kind,omitempty"` // where the answer lives: text, tools, subagents
}

var configs = []string{
	"text",
	"text,tools",
	"text,subagents",
	"text,tools,subagents",
	"text,tools,subagents,thinking",
}

// Run builds one DB per config, runs all questions and prints a markdown table.
func Run(questionsFile, projects string, sinceDays, k int) error {
	raw, err := os.ReadFile(questionsFile)
	if err != nil {
		return err
	}
	var qs []Question
	if err := json.Unmarshal(raw, &qs); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "claude-history-bench")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	fmt.Printf("| scope | rows | db MB | index s | recall@%d | recall@%d (text q) | recall@%d (tool q) | p50 ms |\n|---|---|---|---|---|---|---|---|\n", k, k, k)
	for _, c := range configs {
		dbp := filepath.Join(tmp, strings.ReplaceAll(c, ",", "_")+".db")
		db, err := store.Open(dbp)
		if err != nil {
			return err
		}
		t0 := time.Now()
		o := ingest.Options{Include: ingest.ParseInclude(c), SinceDays: sinceDays}
		if _, err := ingest.SyncAll(db, projects, o); err != nil {
			return err
		}
		idx := time.Since(t0)
		var rowsN int
		_ = db.QueryRow(`SELECT count(*) FROM turns`).Scan(&rowsN)
		db.Close()
		fi, _ := os.Stat(dbp)

		ro, err := store.OpenRO(dbp)
		if err != nil {
			return err
		}
		var hit, hitText, nText, hitTool, nTool int
		var lat []time.Duration
		for _, q := range qs {
			t := time.Now()
			hits, _ := search.Search(ro, q.Q, search.Filter{}, k, false)
			lat = append(lat, time.Since(t))
			ok := false
			for _, h := range hits {
				if h.Session == q.Session {
					ok = true
					break
				}
			}
			if ok {
				hit++
			}
			if q.Kind == "tools" {
				nTool++
				if ok {
					hitTool++
				}
			} else {
				nText++
				if ok {
					hitText++
				}
			}
		}
		ro.Close()
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		p50 := lat[len(lat)/2]
		fmt.Printf("| %s | %d | %.1f | %.1f | %s | %s | %s | %.1f |\n", c, rowsN, float64(fi.Size())/1e6, idx.Seconds(),
			pct(hit, len(qs)), pct(hitText, nText), pct(hitTool, nTool), float64(p50.Microseconds())/1000)
	}
	return nil
}

func pct(a, b int) string {
	if b == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d/%d (%.0f%%)", a, b, 100*float64(a)/float64(b))
}
