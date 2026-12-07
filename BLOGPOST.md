# Give Claude a search box for its own past

Claude Code forgets. Every session starts clean, and the notes it saves to memory are short summaries written at the moment something seemed important. Months later, the detail you actually need (the exact command, the error, why we picked option B) is not in them.

I read [The Bitter Lesson for agent memory](https://hatchery.build/blog/the-bitter-lesson-for-agent-memory) and the argument stuck. Do not summarise at write time, because nobody knows yet which question the future will ask. Keep the raw log and let the model search it when the question comes. Claude Code already keeps that log: every session is a JSONL file in `~/.claude/projects`. It only needed a search box on top, and a copy, because Claude Code deletes old transcripts after 30 days.

So I built one, in an afternoon, with Claude Code itself.

## What it is

Three small public repos:

- [claude-history-mcp](https://github.com/woutersf/claude-history-mcp): a single Go binary. It copies transcript lines into SQLite with FTS5 full text search and serves four read-only MCP tools: `sessions_search`, `sessions_read`, `sessions_list` and `sessions_query` (read-only SQL).
- [claude-skill-history-hooks](https://github.com/woutersf/claude-skill-history-hooks): hooks that queue every prompt and reply. A hook only appends one line to a file (about 6 ms) and starts a detached worker, so the session never waits for the database.
- [claude-skill-history](https://github.com/woutersf/claude-skill-history): the MCP wiring, a skill, and a one line nudge at session start: search the log before you guess about past work.

Install is three commands and a restart. No network calls, no LLM calls, no cloud. The database stays on your machine.

## Which content is worth indexing?

I did not want to guess, so the binary has a `bench` command. I wrote 32 recall questions from my own sessions of the last 90 days, each with a known answer location, and compared index scopes by recall@5:

| scope | recall | decisions and explanations | commands and errors | db size |
|---|---|---|---|---|
| text only | 75% | 100% | 43% | 23 MB |
| text + tool calls and results | 81% | 94% | 64% | 132 MB |
| + subagent transcripts | 81% | 94% | 64% | 140 MB |
| + thinking blocks | 81% | 94% | 64% | 140 MB |

Tool calls and results are worth the extra space, because "how did we fix that error" lives there. Thinking blocks add nothing, since Claude Code stores them redacted. Subagents did not move recall on my set, but they cost 8 MB, so they stay. 32 questions is a small sample, so treat this as a decent default, not a law.

A full index of about 1,500 sessions (2.3 GB of raw JSONL) took 10 seconds and produced a 140 MB database.

## What changed in practice

Asking "what did we decide about the repo names?" in the same session I built this in now makes Claude run `sessions_search`, find my answer from earlier that morning and quote it. No memory file involved.

## Caveats

- The database holds everything you typed or pasted, secrets included. There is no redaction. It is mode 600 and local; do not share it.
- Search is keyword based (FTS5 with bm25), not semantic. Distinctive words work best.
- Tool output is cut at 2000 characters per result.

Code is MIT licensed. Pull requests welcome.

## Links

- Original article: [The Bitter Lesson for agent memory](https://hatchery.build/blog/the-bitter-lesson-for-agent-memory)
- Server and indexer: https://github.com/woutersf/claude-history-mcp
- Hooks plugin: https://github.com/woutersf/claude-skill-history-hooks
- MCP wiring and skill plugin: https://github.com/woutersf/claude-skill-history
- Plugin marketplace: https://github.com/woutersf/woutersf-marketplace (`/plugin marketplace add woutersf/woutersf-marketplace`)
