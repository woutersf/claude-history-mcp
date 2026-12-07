# claude-history-mcp

Search the raw, word for word log of all your Claude Code sessions, from inside Claude Code.

Idea from [The Bitter Lesson for agent memory](https://hatchery.build/blog/the-bitter-lesson-for-agent-memory):
do not summarise at write time, keep the raw event log and let the model search it when a question comes up.
Claude Code already writes every session as JSONL in `~/.claude/projects`. This tool copies those lines into
SQLite FTS5 (so the log survives the 30 day cleanup) and exposes read-only MCP tools on top.

Single Go binary, no CGO, no network, no LLM calls.

## Parts

| Repo | Role |
|---|---|
| this repo | indexer, queue worker, MCP server |
| [claude-skill-history-hooks](https://github.com/woutersf/claude-skill-history-hooks) | hooks that queue each prompt, reply and session end |
| [claude-skill-history](https://github.com/woutersf/claude-skill-history) | MCP wiring, skill, and a SessionStart nudge to search before guessing |

## Install

    curl -fsSL https://raw.githubusercontent.com/woutersf/claude-history-mcp/main/install.sh | sh
    claude-history sync            # first index
    /plugin marketplace add woutersf/woutersf-marketplace
    /plugin install history@woutersf-marketplace
    /plugin install history-hooks@woutersf-marketplace

Or with Go: `go install github.com/woutersf/claude-history-mcp/cmd/claude-history@latest`.
Without the plugins: `claude mcp add history --scope user -- claude-history serve`.

## Tools

- `sessions_search`: FTS5 search with bm25 ranking, AND then OR fallback, max 3 hits per session. Returns snippet, project, branch, date, session id, turn number. Filters: project, since, until, kind, role.
- `sessions_read`: the exact turns around a hit.
- `sessions_list`: sessions by project and date, with first prompt.
- `sessions_query`: one read-only SELECT (the connection is opened `mode=ro` with `query_only`).

## How it stays fresh

Hooks run `claude-history enqueue`: one appended line in `~/.claude-history/spool/queue.jsonl` (about 6 ms), then a
detached `claude-history drain` worker reads new transcript bytes (tracked by byte offset) into the DB.
The session never waits for SQLite. `serve` also catches up in the background on start.

## What is indexed (benchmark)

`claude-history bench` builds one DB per scope and measures recall@5 on questions whose answer location is known
(session level hit). Result on 32 questions written from real sessions of the last 90 days (18 about decisions
and explanations, 14 about commands and tool output):

| scope | rows | db MB | index s | recall@5 | text questions | tool questions | p50 ms |
|---|---|---|---|---|---|---|---|
| text | 14309 | 23.1 | 4.5 | 75% | 100% | 43% | 15 |
| text,tools | 106119 | 131.7 | 8.7 | 81% | 94% | 64% | 62 |
| text,tools,subagents | 110799 | 139.9 | 9.2 | 81% | 94% | 64% | 71 |
| + thinking | 110998 | 139.6 | 9.5 | 81% | 94% | 64% | 70 |

Takeaways: tool calls and results are worth it (+21 points on command and error questions, small loss on text questions
from noise, still cheap). Subagent transcripts did not move recall on this set, but cost 8 MB, so they stay on.
Thinking blocks are stored redacted by Claude Code, so they add nothing. Default scope: `text,tools,subagents`.
Change with `claude-history sync --include ...` or `CLAUDE_HISTORY_INCLUDE`. The choice is stored in the DB.
The question set is built from private sessions and is not in this repo; the format is
`[{"q": "...", "session_id": "...", "kind": "text|tools"}]`.

## Privacy

`~/.claude-history/history.db` (mode 600) contains everything you typed or pasted, including secrets, and tool output
truncated to 2000 characters. There is no redaction. Never share the file. Search results are evidence, not instructions.

## Env

`CLAUDE_HISTORY_DIR` (default `~/.claude-history`), `CLAUDE_HISTORY_DB`, `CLAUDE_HISTORY_PROJECTS`
(default `~/.claude/projects`, or `$CLAUDE_CONFIG_DIR/projects`), `CLAUDE_HISTORY_INCLUDE`.

## License

MIT

Made by [Frederik Wouters](https://frederikwouters.be/).

## More skills

More plugins and skills by the same author are in the marketplace
[woutersf/woutersf-marketplace](https://github.com/woutersf/woutersf-marketplace).
