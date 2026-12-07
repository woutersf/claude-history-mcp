// Package spool is the hook side: a hook appends one line to a queue file and
// starts a detached worker. The worker drains the queue and syncs the DB.
// The hook never touches SQLite, so it cannot slow a prompt down.
package spool

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/woutersf/claude-history-mcp/internal/ingest"
	"github.com/woutersf/claude-history-mcp/internal/store"
)

type entry struct {
	Session string `json:"session_id"`
	Path    string `json:"transcript_path"`
	Event   string `json:"hook_event_name"`
	At      int64  `json:"at"`
}

func queuePath() string { return filepath.Join(store.DefaultDir(), "spool", "queue.jsonl") }

// Enqueue reads the hook payload from r, appends it to the queue and spawns a
// detached drain worker. It returns quickly and never fails the hook.
func Enqueue(r io.Reader, self string) {
	var e entry
	_ = json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&e)
	if e.Path == "" {
		return
	}
	e.At = time.Now().Unix()
	if err := os.MkdirAll(filepath.Dir(queuePath()), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(queuePath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	b, _ := json.Marshal(e)
	_, _ = f.Write(append(b, '\n')) // one small O_APPEND write is atomic
	f.Close()

	cmd := exec.Command(self, "drain")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	_ = cmd.Start()
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
}

// Drain processes the queue until it is empty. Only one worker runs at a time.
func Drain(dbPath string, o ingest.Options) error {
	if err := os.MkdirAll(filepath.Dir(queuePath()), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(queuePath()), "drain.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil // another worker is running and will see our entry
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)

	time.Sleep(800 * time.Millisecond) // let Claude Code flush the transcript line
	db, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()

	for round := 0; round < 20; round++ {
		work := queuePath() + ".work"
		if err := os.Rename(queuePath(), work); err != nil {
			return nil // queue empty
		}
		f, err := os.Open(work)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var e entry
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.Path == "" || seen[e.Path] {
				continue
			}
			seen[e.Path] = true
			if _, err := ingest.SyncFile(db, e.Path, o); err != nil {
				fmt.Fprintln(os.Stderr, "claude-history drain:", err)
			}
		}
		f.Close()
		os.Remove(work)
		time.Sleep(300 * time.Millisecond)
	}
	return nil
}
